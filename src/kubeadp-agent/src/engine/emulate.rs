//! The E4 emulation layer (design section 2.5): [`EmulatingEngine`].
//!
//! [`EmulatingEngine`] wraps a registered [`Engine`] and fronts the shared
//! control surface (`interrupt`, `pause`, `fork`, `compact`, `revert`,
//! `todo`) so a partial engine -- or one whose harness has no native
//! mechanism -- still answers every endpoint honestly: either by delegating
//! to the inner engine's own (native) implementation, or by synthesising the
//! behaviour from the run's own state (emulated), or by reporting it
//! unsupported (501). The wrapper is deliberately transparent until a key is
//! enabled: dispatching is decided from the *inner* engine's capability
//! report, and [`EmulatingEngine::enable`] only flips the reported table so
//! `/capabilities` and the endpoint guard agree.
//!
//! The emulated semantics per endpoint (design 2.5):
//!
//! - `interrupt` -- a run that the inner engine cannot interrupt natively is
//!   interrupted through the wrapped engine's own stop surface where it has
//!   one (a session-mode run), otherwise the endpoint stays unsupported. The
//!   run's per-turn git checkpoint ([`emulate::revert`]) survives, so the
//!   conversation can be resumed later.
//! - `pause`/`resume` -- an emulated pause flag per run plus a per-run message
//!   queue ([`emulate::queue`]) that holds messages written while paused or
//!   mid-turn and flushes them into the next turn. [`EmulatingEngine::send_message`]
//!   queues for engines without a native mid-run channel; [`Engine::resume_job`]
//!   drains the queue into the continuation prompt.
//! - `fork` -- a new run seeded from the source run's context (fresh id, the
//!   source's conversation id, a copied worktree) when the engine exposes a
//!   conversation id.
//! - `compact` -- summarise-then-restart ([`emulate::compact`]): the run's
//!   worktree history is summarised into a continuation prompt, a compact
//!   record is written next to the worktree, and the job is restarted through
//!   the wrapped engine with that prompt, recording the new context id.
//! - `revert`/`unrevert` -- per-turn git checkpoints taken on the run's own
//!   clone ([`emulate::revert`]); engine-independent.
//! - `todo` -- a structured list of [`TodoItem`]s collected from the run's
//!   [`EngineEvent`] stream (the `TodoWrite` tool calls of claude / plan-step
//!   events of antigravity both surface as [`EngineEvent::Todo`]).
//! - `permissions` -- no emulation surface: the [`Engine`] trait has no
//!   permissions method (E4 routes only the six endpoints above), so an
//!   engine without a native permission surface reports it `Unsupported`.
//!
//! Capability reporting mirrors the implementation: the wrapper reports
//! `Emulated` for the endpoints it fronts once enabled, `Native` for the ones
//! the inner engine implements itself, and keeps `Unsupported` otherwise, via
//! [`CapabilityTable::with_emulated`].
//!
//! The endpoint layer talks to `Arc<dyn Engine>` only; the registry wraps
//! every registered engine in an `Arc<EmulatingEngine>` (see
//! [`crate::engine::EngineRegistry::register`]). The wrapper is `Send + Sync`
//! and never blocks: per-run state lives on disk (queue files, checkpoints,
//! compact records) and in process-shared lock-protected maps.
//!
//! [`EngineRunRegistry`] provides in-memory run tracking for tests and emulation
//! wrappers. Real runs are resolved through [`crate::state::RunRegistry`].

pub mod compact;
pub mod queue;
pub mod revert;

use std::collections::{BTreeMap, HashMap};
use std::path::{Path, PathBuf};
use std::sync::{Arc, Mutex, RwLock};

use async_trait::async_trait;

use crate::core::job::JobStatus;
use crate::engine::capability::{CapEndpointKey, Capability, CapabilityTable};
use crate::engine::errors::EngineError;
use crate::engine::run::{Compaction, EngineEvent, Run, RunId, RunKind, RunStatus, TodoItem};
use crate::engine::{Engine, EngineCtx, JobSpec, SessionSpec};

/// The endpoint keys the emulation layer can front (the shared control
/// surface for the six E4 run-control routes; `permissions` is *not* in the
/// list because the [`Engine`] trait has no permissions method yet, so the
/// emulation layer cannot honestly claim to front it -- an engine without a
/// native permission surface reports it `Unsupported` rather than be told it
/// is emulated).
pub const EMULATED_KEYS: &[CapEndpointKey] =
    &["interrupt", "pause", "fork", "compact", "revert", "todo"];

/// Per-run volatile bookkeeping kept in process memory (everything durable
/// lives on disk in the run's worktree).
#[derive(Clone, Debug, Default)]
struct RunTopic {
    /// Emulated pause flag.
    paused: bool,
    /// The todo items collected from the run's events.
    todos: Vec<TodoItem>,
}

/// The in-process per-run bookkeeping shared by all [`EmulatingEngine`]
/// wrappers of one process (each wrapper holds a handle to the same state, so
/// one run is seen consistently across engines).
#[derive(Default)]
struct EmulationState {
    runs: Mutex<HashMap<RunId, RunTopic>>,
}

/// A per-run event cursor for the emulated [`Engine::events`] stream.
#[derive(Default)]
struct EventCursor {
    after: HashMap<RunId, u64>,
}

/// A [`crate::engine::Run`] lookup for the E4 control endpoints: maps a
/// job/session id (the `{run_id}` of the new routes) to the [`Run`] the
/// emulation talks through. Minimal by design -- see the module docs.
#[derive(Clone, Default)]
pub struct EngineRunRegistry {
    runs: Arc<RwLock<BTreeMap<RunId, Run>>>,
}

impl EngineRunRegistry {
    /// Creates a new in-memory run registry.
    pub fn new() -> Arc<EngineRunRegistry> {
        Arc::new(EngineRunRegistry::default())
    }

    /// Registers (or replaces) the mapping of `run.id` to `run`.
    pub fn register(&self, run: Run) {
        self.runs
            .write()
            .expect("run registry lock poisoned")
            .insert(run.id.clone(), run);
    }

    /// Removes a run mapping. Returns whether it was present.
    pub fn unregister(&self, run_id: &str) -> bool {
        self.runs
            .write()
            .expect("run registry lock poisoned")
            .remove(run_id)
            .is_some()
    }

    /// Looks up a run by id.
    pub fn lookup(&self, run_id: &str) -> Option<Run> {
        self.runs
            .read()
            .expect("run registry lock poisoned")
            .get(run_id)
            .cloned()
    }

    /// All registered runs (deterministic ordering by id).
    pub fn all(&self) -> Vec<Run> {
        self.runs
            .read()
            .expect("run registry lock poisoned")
            .values()
            .cloned()
            .collect()
    }
}

/// The E4 emulation wrapper engine (design 2.5): implements [`Engine`] for an
/// inner engine, fronting the shared control surface.
pub struct EmulatingEngine {
    inner: Arc<dyn Engine>,
    table: Arc<RwLock<CapabilityTable>>,
    state: Arc<EmulationState>,
    cursor: Arc<Mutex<EventCursor>>,
    runs: Arc<EngineRunRegistry>,
    /// The host `Config` for the job-mode emulated interrupt (process-group
    /// termination of the job's real child). Unset for standalone
    /// engines/tests; a job-mode interrupt then stays unsupported.
    config: Arc<Mutex<Option<Arc<crate::core::config::Config>>>>,
}

impl EmulatingEngine {
    /// Wraps `inner` with the emulation layer, using the process-wide
    /// the run registry for fork registrations. The initial
    /// capability table is the inner engine's own report.
    pub fn new_over(inner: Arc<dyn Engine>) -> Self {
        Self::new_over_with(inner, EngineRunRegistry::new())
    }

    /// Wraps `inner` with the emulation layer, registering forked runs into
    /// `runs` (used by tests and by role entry points that carry their own
    /// registry).
    pub fn new_over_with(inner: Arc<dyn Engine>, runs: Arc<EngineRunRegistry>) -> Self {
        let table = inner.capabilities();
        Self {
            inner,
            table: Arc::new(RwLock::new(table)),
            state: Arc::new(EmulationState::default()),
            cursor: Arc::new(Mutex::new(EventCursor::default())),
            runs,
            config: Arc::new(Mutex::new(None)),
        }
    }

    /// Attaches the host `Config` so the emulation layer can drive job-mode
    /// control that needs real process state (the emulated interrupt of the
    /// job's child process group). Called by the role entry points that
    /// construct the registry from config.
    pub fn set_config(&self, config: Arc<crate::core::config::Config>) {
        *self.config.lock().expect("config lock poisoned") = Some(config);
    }

    /// The host config, when attached.
    pub fn config(&self) -> Option<Arc<crate::core::config::Config>> {
        self.config.lock().expect("config lock poisoned").clone()
    }

    /// The engine behind the wrapper.
    pub fn inner(&self) -> &Arc<dyn Engine> {
        &self.inner
    }

    /// The run registry this wrapper registers forked runs into.
    pub fn runs(&self) -> &Arc<EngineRunRegistry> {
        &self.runs
    }

    /// Arms the emulation for `key`: flips the reported capability to
    /// [`Capability::Emulated`] so `/capabilities` and the endpoint guard
    /// agree (the implementation itself is always engaged).
    pub fn enable(&self, key: CapEndpointKey) {
        *self.table.write().expect("table lock poisoned") = self.table().with_emulated(&[key]);
    }

    /// Arms the emulation for every endpoint [`EMULATED_KEYS`] this engine
    /// does not already implement natively.
    pub fn enable_all(&self) {
        let keys: Vec<CapEndpointKey> = EMULATED_KEYS
            .iter()
            .copied()
            .filter(|key| {
                self.table()
                    .capability(key)
                    .map(|c| c != Capability::Native)
                    .unwrap_or(true)
            })
            .collect();
        if !keys.is_empty() {
            *self.table.write().expect("table lock poisoned") = self.table().with_emulated(&keys);
        }
    }

    /// Arms the emulation for `key` only when the inner engine has no native
    /// implementation. Returns whether the emulation fronts the endpoint.
    pub fn enable_if_needed(&self, key: CapEndpointKey) -> bool {
        if self.table().capability(key) == Some(Capability::Native) {
            return false;
        }
        self.enable(key);
        true
    }

    /// The current reported capability table.
    pub fn table(&self) -> CapabilityTable {
        let table = self.table.read().expect("table lock poisoned").clone();
        // The emulation layer always fronts the structured `todo` surface: the
        // [`Engine`] trait has no todo method, so it can never be native --
        // todos are collected from the run's event stream and served from the
        // wrapper itself, unconditionally.
        table.with_emulated(&["todo"])
    }

    /// The reported capability for one endpoint key.
    pub fn capability(&self, key: CapEndpointKey) -> Capability {
        self.table()
            .capability(key)
            .unwrap_or(Capability::Unsupported)
    }

    fn topic(&self, run: &Run) -> RunTopic {
        self.state
            .runs
            .lock()
            .expect("emulation state lock poisoned")
            .get(&run.id)
            .cloned()
            .unwrap_or_default()
    }

    fn topic_mut<F>(&self, run: &Run, f: F)
    where
        F: FnOnce(&mut RunTopic),
    {
        f(self
            .state
            .runs
            .lock()
            .expect("emulation state lock poisoned")
            .entry(run.id.clone())
            .or_default());
    }

    /// Records a [`TodoItem`] for `run` (from a [`EngineEvent::Todo`]). Public
    /// so the event pump (E3/E5 drivers) can feed a run's event stream into
    /// the emulated todo list.
    pub fn record_todo(&self, run: &Run, item: TodoItem) {
        self.topic_mut(run, |t| t.todos.push(item));
    }

    /// The structured todo list for `run` (from its event stream, or extracted from its log).
    pub fn todo_for(&self, run: &Run) -> Vec<TodoItem> {
        let in_mem = self.topic(run).todos;
        if !in_mem.is_empty() {
            return in_mem;
        }
        if let Some(log) = self.inner_log(run) {
            return self.inner.extract_todos(&log);
        }
        Vec::new()
    }

    fn inner_log(&self, run: &Run) -> Option<String> {
        let path = run.meta.get("log_path").and_then(|v| v.as_str())?;
        std::fs::read_to_string(path).ok()
    }

    /// Removes the per-run bookkeeping (called when a run is removed).
    pub fn forget_run(&self, run_id: &str) {
        self.state
            .runs
            .lock()
            .expect("emulation state lock poisoned")
            .remove(run_id);
        self.cursor
            .lock()
            .expect("cursor lock poisoned")
            .after
            .remove(run_id);
    }
}

impl std::fmt::Debug for EmulatingEngine {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("EmulatingEngine")
            .field("inner", &self.inner.id())
            .finish()
    }
}

/// Emulated implementations of the run-control endpoints, dispatched from the
/// [`Engine`] impl below.
impl EmulatingEngine {
    /// The compaction body behind [`EmulatingEngine::compact`]: routes to the
    /// engine's native compact surface when it has one, else falls back to the
    /// emulated git-summary compaction.
    async fn compact_inner(
        &self,
        run: &Run,
        instructions: Option<&str>,
    ) -> Result<Compaction, EngineError> {
        if self.inner.capabilities().capability("compact") == Some(Capability::Native) {
            // Native compact is the engine's own surface (e.g. OpenCode's
            // server-backed `/compact`). We never fall back to a git summary
            // here: when the run has no surface to compact (a headless job
            // with no serving session) the engine answers a clear, documented
            // error that the endpoint maps to a usable body.
            return self.inner.compact(run, instructions).await;
        }
        // The emulated continuation prompt carries the instructions, so a
        // kubeadp-started compaction always reaches them.
        self.emulated_compact(run, instructions).await?;
        Ok(Compaction::Done {
            tokens_before: None,
            tokens_after: None,
        })
    }

    /// Best-effort per-turn checkpoint taken before the emulated endpoints
    /// hand the worktree to the engine, so `revert` has something to undo.
    /// Failures degrade to `Ok` -- the checkpoint is an emulation affordance,
    /// not an endpoint contract (a worktree that is not a usable git repo
    /// simply has no revert; the run itself must still proceed).
    fn checkpoint_turn(&self, run: &Run) -> Result<(), EngineError> {
        // Best-effort: a missing policy (retention) or any git failure simply
        // skips the checkpoint -- it never fails the turn, and it never runs
        // git at worker privilege on a run-writable tree (a gone policy means
        // the checkpoint is skipped, not run plain).
        let policy = self
            .config()
            .and_then(|config| run_worktree_policy(&config, run).ok())
            .flatten();
        let Some(policy) = policy else {
            return Ok(());
        };
        let _ = revert::take_checkpoint(run, Some(&policy), "turn");
        Ok(())
    }

    /// Emulated interrupt: best-effort stop of the inner engine's run, using
    /// the engine's own stop surface where it has one.
    async fn emulated_interrupt(&self, run: &Run) -> Result<(), EngineError> {
        match run.kind {
            RunKind::Session => self.inner.stop_session(run, false).await,
            RunKind::Job => {
                // A job's real child must be stopped at the process level: the
                // job control surface (`commands::kill`) is the only thing
                // that reaches the sandboxed child, so a claude/antigravity job
                // without a native interrupt is interrupted the same way an
                // operator kill does -- clean SIGTERM to the process group,
                // grace, then SIGKILL -- but WITHOUT the kill bookkeeping:
                // this is an interrupt, not a user kill, and the job is meant
                // to be resumed afterwards. The stoppage mirrors
                // `worker::a2a.rs::resume_with` (the "[a2a interrupt]"
                // pattern) except the log lines carry the engine `interrupt`
                // prefix so status classification and A2A parsing agree.
                let config = self
                    .config
                    .lock()
                    .expect("config lock poisoned")
                    .clone()
                    .ok_or_else(|| EngineError::unsupported(self.inner.id(), "interrupt"))?;
                let job_id = run.id.clone();
                let Some(meta) =
                    crate::core::job::JobMetadata::resolve(&config.state_root, &job_id).ok()
                else {
                    return Err(EngineError::NotFound { run: job_id });
                };
                let is_running = crate::core::job::compute_status(&meta, &config.state_root)
                    == crate::core::job::JobStatus::Running;
                use std::io::Write;
                let log_path =
                    crate::core::job::JobMetadata::log_path(&config.state_root, &meta.job_id);
                let append = |line: String| {
                    if let Ok(mut f) = std::fs::OpenOptions::new()
                        .create(true)
                        .append(true)
                        .open(&log_path)
                    {
                        let _ = f.write_all(format!("[engine interrupt] {line}\n").as_bytes());
                    }
                };
                if let (true, Some(pid)) = (is_running, meta.pid) {
                    crate::core::commands::kill::terminate_process_to(
                        &config,
                        &meta.job_id,
                        pid,
                        meta.pid_start_time,
                        Some(meta.retry_count),
                        &mut |_stderr, line| append(line),
                    )
                    .map_err(|e| {
                        EngineError::Internal(format!(
                            "failed to interrupt job '{}': {e}",
                            meta.job_id
                        ))
                    })?;
                    append(format!(
                        "job '{}' (PID {}) interrupted (engine emulation).",
                        meta.job_id, pid
                    ));
                } else {
                    append(format!(
                        "job '{}' interrupt requested but the job is not running (status: {}).",
                        meta.job_id,
                        crate::core::job::compute_status(&meta, &config.state_root).as_str()
                    ));
                }
                Ok(())
            }
        }
    }

    /// Emulated pause/resume:
    /// - For a session, keep the existing flag-only behavior (orchestrator
    ///   sessions pause via supervisor stop/start).
    /// - For a job:
    ///   - `paused == true`: idempotent on an already paused job; refused on a
    ///     finished job; takes a turn checkpoint, persists `run_meta.paused = 1`
    ///     (plus `paused_at`), and ends the running turn using `emulated_interrupt`.
    ///   - `paused == false`: idempotent on an already running job; refused on a
    ///     finished job; resumes the same conversation in the same worktree via
    ///     `commands::retry::resume_paused_job` (which checks slots, drains held
    ///     messages, and excludes the paused duration from `max_runtime`).
    async fn emulated_pause(&self, run: &Run, paused: bool) -> Result<(), EngineError> {
        if run.kind == RunKind::Job {
            let maybe_config = self.config.lock().expect("config lock poisoned").clone();
            if let Some(config) = maybe_config {
                if let Ok(meta) =
                    crate::core::job::JobMetadata::resolve(&config.state_root, &run.id)
                {
                    let status = crate::core::job::compute_status(&meta, &config.state_root);

                    if paused {
                        if status == JobStatus::Paused {
                            self.topic_mut(run, |t| t.paused = true);
                            return Ok(());
                        }
                        if status.is_terminal() {
                            return Err(EngineError::Conflict(format!(
                                "cannot pause job '{}': job has already finished (status: {})",
                                meta.job_id, status
                            )));
                        }
                        let _ = self.checkpoint_turn(run);
                        // Persist paused BEFORE interrupting so the runner monitor
                        // sees `is_job_paused` and does not mark the job terminal.
                        crate::core::job::set_job_paused(&config.state_root, &meta.job_id, true)
                            .map_err(|e| {
                                EngineError::Internal(format!(
                                    "failed to persist paused state for job '{}': {e}",
                                    meta.job_id
                                ))
                            })?;
                        self.topic_mut(run, |t| t.paused = true);
                        if let Err(err) = self.emulated_interrupt(run).await {
                            let _ = crate::core::job::set_job_paused(
                                &config.state_root,
                                &meta.job_id,
                                false,
                            );
                            self.topic_mut(run, |t| t.paused = false);
                            return Err(err);
                        }
                        return Ok(());
                    } else {
                        if status == JobStatus::Running {
                            self.topic_mut(run, |t| t.paused = false);
                            return Ok(());
                        }
                        if status.is_terminal() {
                            return Err(EngineError::Conflict(format!(
                                "cannot resume job '{}': job has already finished (status: {})",
                                meta.job_id, status
                            )));
                        }
                        crate::core::commands::retry::resume_paused_job(&config, &meta.job_id)
                            .map_err(|e| EngineError::Conflict(e.to_string()))?;
                        self.topic_mut(run, |t| t.paused = false);
                        return Ok(());
                    }
                }
            }
        }
        self.topic_mut(run, |t| t.paused = paused);
        match self.inner.pause(run, paused).await {
            Ok(()) | Err(EngineError::Unsupported { .. }) => Ok(()),
            Err(other) => Err(other),
        }
    }

    /// Emulated fork: a new run seeded from the source run's context (fresh
    /// id, the source's conversation id, a copied worktree), registered in the
    /// run registry. When the source is a real job (its id resolves to a job
    /// row), the fork also gets its own finished, idle job record so the
    /// operator's controller can create a child Job and the fork is readable
    /// like any job (SPEC 3.6). Returns the new run/job id.
    async fn emulated_fork(&self, from: &Run) -> Result<RunId, EngineError> {
        // Random, not counted: a counter starts again with the process, and the
        // cleanup after a name that exists would remove the earlier fork.
        let suffix = uuid::Uuid::new_v4().simple().to_string();
        let new_id = format!("{}-fork-{}", from.id, &suffix[..8]);
        let new_workdir = fork_workdir(&from.workdir, &new_id)?;

        // The state root is needed before the new run exists (to read the
        // source job row): derive it from the source run, falling back to the
        // attached worker config.
        let state_root =
            find_state_root(from).or_else(|| self.config().map(|c| c.state_root.clone()));
        // Read the source job row up front (if any): a fork of a real job is a
        // real job again, and the fork's worktree is built as a linked git
        // worktree of the project repository at the source HEAD, carrying the
        // source's uncommitted state over (SPEC 3.6).
        let src_meta = state_root
            .as_deref()
            .and_then(|r| crate::core::job::JobMetadata::load(r, &from.id).ok());
        let src = src_meta.as_ref();

        let (new_workdir, base_ref) = match src {
            // A JOB fork needs a real git worktree: the source must be a git
            // worktree with a HEAD, and the project repository must hold that
            // commit. A source that is not a git worktree is a hard error --
            // there is no faithful way to fork it as a job.
            Some(src) => {
                // The source is the forked job's own worktree: reading its
                // uncommitted state runs `git diff HEAD` / `git status`, which
                // execute the clean filter for files whose stat data changed.
                // A finished job may have planted one in its worktree's gitdir,
                // so the read must run in the SOURCE job's sandbox. Its policy
                // file must still exist (retention removes it long after the
                // job ended); when it is gone the source's uncommitted state
                // cannot be read safely and the fork is refused.
                let state_root = state_root
                    .as_deref()
                    .expect("a source job row was loaded from a state root");
                let src_policy = crate::core::git::job_policy_path(state_root, &from.id);
                if !src_policy.is_file() {
                    return Err(EngineError::AgentRun(
                        crate::core::error::AgentRunError::invalid(
                            "fork_source_policy_gone",
                            format!(
                                "cannot fork job '{}': its sandbox policy file {} is gone (the job ended long ago), so its uncommitted changes cannot be read safely; re-run the job and fork it while it is recent",
                                from.id,
                                src_policy.display()
                            ),
                        ),
                    ));
                }
                let head = crate::core::git::worktree_head_sha(&from.workdir, Some(&src_policy))
                    .ok_or_else(|| {
                    EngineError::AgentRun(crate::core::error::AgentRunError::invalid(
                        "fork_source_not_git",
                        format!(
                            "cannot fork job '{}': its worktree at {} is not a git worktree (no HEAD). Forks require a git source.",
                            from.id,
                            from.workdir.display()
                        ),
                    ))
                })?;
                let carried =
                    crate::core::git::worktree_carried_changes(&from.workdir, Some(&src_policy))
                        .map_err(|e| {
                            EngineError::Internal(format!(
                        "failed to read the uncommitted changes of job '{}' for its fork: {e:#}",
                        from.id
                    ))
                        })?;
                let config = self.config().ok_or_else(|| {
                    EngineError::Internal(format!(
                        "cannot fork job '{}': no worker configuration available to resolve its repository",
                        from.id
                    ))
                })?;
                let repo_dir = crate::core::repos::project_git_repo(&config, &src.project);
                // create_worktree validates `head` against `repo_dir`, resolves
                // it to a SHA and runs `git worktree add -b agent-run/<new_id>`;
                // on any failure it tears the partial state down here so the
                // branch / destination do not leak.
                let resolved = (|| -> anyhow::Result<()> {
                    let _resolved_sha = crate::core::git::create_worktree(
                        &repo_dir,
                        &new_workdir,
                        &format!("agent-run/{new_id}"),
                        &head,
                    )?;
                    // The worktree is checked out at the same commit as the
                    // source HEAD, so the source's uncommitted diff applies
                    // cleanly and the fork keeps the exact staged/unstaged/
                    // deleted state, plus every untracked file.
                    crate::core::git::worktree_apply_carried(&new_workdir, &carried)?;
                    crate::core::git::worktree_copy_untracked(
                        &from.workdir,
                        &new_workdir,
                        Some(&src_policy),
                    )?;
                    Ok(())
                })();
                if let Err(e) = resolved {
                    let _ =
                        crate::core::git::delete_branch(&repo_dir, &format!("agent-run/{new_id}"));
                    let _ = std::fs::remove_dir_all(&new_workdir);
                    return Err(EngineError::Internal(format!(
                        "failed to build fork worktree for '{}': {e:#}",
                        new_id
                    )));
                }
                // The fork's base is the concrete commit it sits on (the source
                // HEAD): storing the literal ref would re-resolve to the fork's
                // own moving HEAD and hide the carried work on diff/review.
                (new_workdir.clone(), head)
            }
            // A bare run (no source job row) is forked as before: a plain
            // directory copy, registered as a run only (no job record).
            None => {
                copy_worktree(&from.workdir, &new_workdir).map_err(|e| {
                    EngineError::Internal(format!(
                        "failed to copy worktree for fork '{}': {e}",
                        new_id
                    ))
                })?;
                (new_workdir.clone(), String::new())
            }
        };

        let mut new_run = from.clone();
        new_run.id = new_id.clone();
        new_run.status = RunStatus::Pending;

        if let Some(sr) = state_root.as_deref() {
            if let Err(e) = crate::core::job_data::seed_fork_job_data(sr, &from.id, &new_id) {
                return Err(EngineError::Internal(format!(
                    "failed to seed fork job data for '{}': {e:#}",
                    new_id
                )));
            }
        }
        new_run.workdir = new_workdir.clone();
        new_run.started_at = None;
        new_run.ended_at = None;
        new_run.exit = None;
        new_run.events_seq = 0;
        new_run.meta = serde_json::json!({
            "forked_from": from.id,
            "forked_from_context": from.context_id,
        });
        self.runs.register(new_run.clone());
        if let Some(state_root) = &state_root {
            if let Ok(db) = crate::state::StateDb::open(state_root) {
                let _ = db.runs().register(new_run);
            }
            // A fork of a real job is itself a real, finished, idle job: write
            // its own job record (own worktree + branch, `forked_from` the
            // source, no conversation) so it is readable via the job API and
            // the operator can create a child Job for it.
            if let Some(src) = src_meta {
                let fork = crate::core::job::JobMetadata {
                    job_id: new_id.clone(),
                    project: src.project,
                    prompt: src.prompt,
                    resolved_prompt: src.resolved_prompt,
                    model: src.model,
                    effort: src.effort,
                    sandbox: src.sandbox,
                    mode: src.mode,
                    add_dirs: src.add_dirs,
                    print_timeout: src.print_timeout,
                    created_at: chrono::Utc::now(),
                    worktree_path: new_workdir,
                    branch: format!("agent-run/{new_id}"),
                    base_ref,
                    conversation_id: None,
                    retry_count: 0,
                    pid: None,
                    exit_code: Some(0),
                    status: Some(crate::core::job::JobStatus::Done),
                    hindsight: src.hindsight,
                    auto_recall: src.auto_recall,
                    auto_retain: src.auto_retain,
                    retry_prompt: None,
                    read_only: src.read_only,
                    external_worktree: false,
                    pid_start_time: None,
                    hindsight_bank: src.hindsight_bank,
                    proxy: src.proxy,
                    max_runtime: src.max_runtime,
                    started_at: None,
                    hindsight_query: src.hindsight_query,
                    hindsight_turn_sync: src.hindsight_turn_sync,
                    compact_before_retry: src.compact_before_retry,
                    sandbox_info: None,
                    engine: src.engine,
                    finished_at: Some(chrono::Utc::now()),
                    forked_from: Some(from.id.to_string()),
                    continuation_count: 0,
                };
                if let Err(e) = fork.insert_new(state_root, None) {
                    tracing::error!(
                        component = "engine",
                        job = %new_id,
                        error = %e,
                        "failed to record fork job"
                    );
                }
            }
        }
        Ok(new_id)
    }

    /// Emulated compact: summarise the run's worktree, write the compact
    /// record, and restart the run through the wrapped engine with the
    /// continuation prompt (which carries `instructions` when present). The
    /// new context id is recorded on the run in the registry.
    async fn emulated_compact(
        &self,
        run: &Run,
        instructions: Option<&str>,
    ) -> Result<(), EngineError> {
        // The summarise runs `git log`/`git status` in the run's worktree, so
        // it must run in the run's sandbox; the pre-compact checkpoint uses the
        // same policy. With an attached config a gone policy file refuses the
        // compact (the worktree is run-owned and the policy is the only guard
        // for a job; sessions are always run-owned). A wrapper without an
        // attached config (test/registry usage) runs the same calls WITHOUT a
        // policy: safe by the place-based guard -- in a place a run can write
        // the one-command sandbox applies (see
        // `crate::core::git::worktree_git_command`), elsewhere hardened git
        // runs on a tree no run can write. The restart below is best-effort.
        let config = self.config();
        let summary = match &config {
            Some(cfg) => {
                let policy_path = run_worktree_policy(cfg, run)
                    .map_err(|e| EngineError::Internal(e.to_string()))?;
                let policy = policy_path.as_deref();
                let _ = revert::take_checkpoint(run, policy, "compact-before");
                compact::summarise_and_write(run, policy, None, instructions, "action")
                    .map_err(|e| EngineError::Internal(e.to_string()))
            }
            None => {
                let _ = revert::take_checkpoint(run, None, "compact-before");
                compact::summarise_and_write(run, None, None, instructions, "action")
                    .map_err(|e| EngineError::Internal(e.to_string()))
            }
        }?;

        match run.kind {
            RunKind::Job => {
                // Restart the JOB with the summarised continuation prompt
                // through the job command layer (`commands::retry`), so the
                // emulated compact drives the same machinery both engines use
                // for a resumed turn (the antigravity trait `start_job` is not wired;
                // the job layer is the real driver for both antigravity and claude,
                // S2). The restart is best-effort: a wrapper without an
                // attached config (test/registry usage) or a job row that
                // cannot be resumed still answers the endpoint honestly -- the
                // compact record is written and survives for a later resume.
                let restart = self.config.lock().expect("config lock poisoned").clone();
                if let Some(config) = restart {
                    let job_id = run.id.clone();
                    match crate::core::commands::retry::run(
                        &config,
                        &crate::core::args::RetryArgs {
                            job_id: job_id.clone(),
                            hindsight: None,
                            hindsight_query: None,
                            hindsight_turn_sync: None,
                            compact_before_retry: None,
                            prompt: Some(summary.next_prompt.clone()),
                            credentials: None,
                        },
                    ) {
                        Ok(_) => {}
                        Err(e) => {
                            // A row that cannot be resumed (still running, no
                            // conversation id) leaves the compact record -- the
                            // summarised context survives -- and the restart is
                            // deferred. The endpoint still reports the compact
                            // honestly; it is not an engine gap (a 501).
                            append_compact_note(
                                &config,
                                &job_id,
                                &format!("compact written; restart deferred: {e}"),
                            );
                        }
                    }
                }
            }
            RunKind::Session => {
                // No session-restart surface in E1; record the summary and
                // report success so the compact endpoint answers a usable
                // body. The run's context id is kept.
                let _ = summary;
            }
        }
        Ok(())
    }

    /// Emulated revert: reset the run's worktree to its latest checkpoint
    /// (`commit` is ignored for the emulated path; `revert::revert` always
    /// resets to the checkpoint). An empty `commit` means *unrevert*: restore
    /// the work `revert` discarded.
    async fn emulated_revert(&self, run: &Run, commit: &str) -> Result<(), EngineError> {
        let _ = commit;
        match run.kind {
            RunKind::Job => {
                // `revert`/`unrevert` run `reset --hard` + `clean -fd` in the
                // job's worktree (a smudge filter the job planted runs per path),
                // so they run in the job's sandbox. A gone policy refuses the
                // request (never run plain).
                let config = self.config().ok_or_else(|| {
                    EngineError::Internal("no worker config attached to the emulator".to_string())
                })?;
                let policy_path = run_worktree_policy(&config, run)
                    .map_err(|e| EngineError::Internal(e.to_string()))?;
                let policy = policy_path.as_deref();
                if commit.is_empty() {
                    // Unrevert: restore the work `revert` discarded. A job that
                    // was never reverted has no preserved work -- that is a
                    // graceful no-op (the endpoint always answers a usable
                    // body), not an engine failure.
                    match revert::preserved_work_sha(run, policy) {
                        Ok(Some(_)) => revert::unrevert(run, policy)
                            .map(|_| ())
                            .map_err(|e| EngineError::Internal(e.to_string())),
                        Ok(None) => Ok(()),
                        Err(e) => Err(EngineError::Internal(e.to_string())),
                    }
                } else {
                    revert::revert(run, policy).map(|_| ()).map_err(|e| {
                        // No checkpoint to go back to is a refusal of the request (state
                        // conflict, 409), not an engine failure (500).
                        let msg = e.to_string();
                        if msg.starts_with("no engine checkpoint exists") {
                            EngineError::Conflict(msg)
                        } else {
                            EngineError::Internal(msg)
                        }
                    })
                }
            }
            RunKind::Session => Err(EngineError::unsupported(self.inner.id(), "revert")),
        }
    }
}

/// The sandbox policy file that must guard a worker-side git call on `run`'s
/// own worktree, or `None` when the worktree is one no run can write (an
/// externally supplied `--from-worktree` path of a job). A job's worktree lives
/// under the worker's jobs directory and the job's policy file (still present
/// while the job is live) must guard any git run in it; a session's workdir is
/// always run-writable and is guarded by the session's policy file. A missing
/// policy file for a run-owned worktree is a hard error: the git call would
/// otherwise run at worker privilege on a tree the run can write, and a filter,
/// smudge or fsmonitor the run planted in the worktree's gitdir would execute
/// with the worker's credentials.
fn run_worktree_policy(
    config: &crate::core::config::Config,
    run: &Run,
) -> anyhow::Result<Option<PathBuf>> {
    match run.kind {
        RunKind::Job => {
            let jobs_root = config.workspace_root.join(&config.jobs_dir_name);
            let wt = run
                .workdir
                .canonicalize()
                .unwrap_or_else(|_| run.workdir.clone());
            let jr = jobs_root.canonicalize().unwrap_or(jobs_root);
            if !wt.starts_with(&jr) {
                // An externally supplied worktree no worker path can write.
                return Ok(None);
            }
            let policy = crate::core::git::job_policy_path(&config.state_root, &run.id);
            if policy.is_file() {
                Ok(Some(policy))
            } else {
                anyhow::bail!(
                    "job '{}' worktree {} is under the jobs directory but its sandbox policy file {} is missing; a worker-side git call on it cannot run without the job sandbox",
                    run.id,
                    run.workdir.display(),
                    policy.display()
                )
            }
        }
        RunKind::Session => {
            let policy = crate::core::git::session_policy_path(&config.state_root, &run.workdir);
            if policy.is_file() {
                Ok(Some(policy))
            } else {
                anyhow::bail!(
                    "session in {} has no sandbox policy file at {}; a worker-side git call on its workdir cannot run without the session sandbox",
                    run.workdir.display(),
                    policy.display()
                )
            }
        }
    }
}

/// A fresh worktree directory for a fork, derived from the source worktree's
/// parent (`<parent>/<source-name>-fork-<seq>`).
fn fork_workdir(source: &Path, new_id: &str) -> Result<PathBuf, EngineError> {
    let parent = source.parent().ok_or_else(|| {
        EngineError::Conflict(format!("worktree {} has no parent", source.display()))
    })?;
    let name = source.file_name().and_then(|n| n.to_str()).unwrap_or("run");
    Ok(parent.join(format!("{name}-{new_id}")))
}

/// Copies a worktree directory into `dst` (best effort; the `.git` entry is
/// left out so the fork is an independent directory, not a second worktree of
/// the same repository). Symlinks are recreated as symlinks rather than
/// followed so a self-referential symlink cannot trigger infinite recursion
/// and a symlink to an external path cannot materialize external file contents.
fn copy_worktree(src: &Path, dst: &Path) -> std::io::Result<()> {
    if !src.is_dir() {
        return Err(std::io::Error::new(
            std::io::ErrorKind::NotFound,
            format!("source worktree {} is not a directory", src.display()),
        ));
    }
    std::fs::create_dir_all(dst)?;
    for entry in std::fs::read_dir(src)? {
        let entry = entry?;
        let name = entry.file_name();
        if name == ".git" {
            continue;
        }
        let from = entry.path();
        let to = dst.join(&name);
        let meta = std::fs::symlink_metadata(&from)?;
        let file_type = meta.file_type();
        if file_type.is_symlink() {
            let link_target = std::fs::read_link(&from)?;
            #[cfg(unix)]
            std::os::unix::fs::symlink(&link_target, &to)?;
        } else if file_type.is_dir() {
            copy_worktree(&from, &to)?;
        } else if file_type.is_file() {
            std::fs::copy(&from, &to)?;
        }
    }
    Ok(())
}

/// Appends a `[engine compact]` note to a job's log (best-effort; the note
/// records that the emulated compact wrote its record but the restart was
/// deferred).
fn append_compact_note(config: &crate::core::config::Config, job_id: &str, note: &str) {
    use std::io::Write;
    let log_path = crate::core::job::JobMetadata::log_path(&config.state_root, job_id);
    if let Ok(mut f) = std::fs::OpenOptions::new()
        .create(true)
        .append(true)
        .open(&log_path)
    {
        let _ = f.write_all(format!("[engine compact] {note}\n").as_bytes());
    }
}

#[async_trait]
impl Engine for EmulatingEngine {
    fn id(&self) -> crate::engine::EngineId {
        self.inner.id()
    }

    async fn start_job(
        &self,
        spec: JobSpec,
        ctx: &mut dyn EngineCtx,
    ) -> Result<RunId, EngineError> {
        self.inner.start_job(spec, ctx).await
    }

    async fn resume_job(&self, run: &Run, prompt: &str) -> Result<(), EngineError> {
        // Deliver any queued mid-run messages as part of the next turn's
        // prompt (the antigravity queue: messages written while paused or mid-turn are
        // delivered at the next turn boundary). The queue is drained first and
        // its messages are passed along with the prompt, so a real antigravity resume
        // naturally carries them in the same turn input.
        let queued = queue::drain(run).map_err(|e| {
            EngineError::Internal(format!(
                "failed to drain message queue for run '{}': {e}",
                run.id
            ))
        })?;
        let full_prompt = if queued.is_empty() {
            prompt.to_string()
        } else {
            format!("{}\n\n{}", prompt, queued.join("\n"))
        };
        self.checkpoint_turn(run)?;
        self.inner.resume_job(run, &full_prompt).await
    }

    async fn job_status(&self, run: &Run) -> Result<RunStatus, EngineError> {
        self.inner.job_status(run).await
    }

    fn is_idle(&self, run: &Run) -> Result<bool, EngineError> {
        self.inner.is_idle(run)
    }

    async fn idle_turn(&self, run: &Run, joined: &str) -> Result<(), EngineError> {
        self.inner.idle_turn(run, joined).await
    }

    async fn start_session(
        &self,
        spec: SessionSpec,
        ctx: &mut dyn EngineCtx,
    ) -> Result<RunId, EngineError> {
        self.inner.start_session(spec, ctx).await
    }

    async fn send_message(&self, run: &Run, text: &str) -> Result<(), EngineError> {
        // Hold messages sent while a job is paused in the per-run queue so
        // they are delivered in order, once, on resume.
        if run.kind == RunKind::Job {
            let paused = self
                .config
                .lock()
                .expect("config lock poisoned")
                .as_ref()
                .is_some_and(|c| crate::core::job::is_job_paused(&c.state_root, &run.id));
            if paused {
                let _ = queue::enqueue(run, text).map_err(|e| {
                    EngineError::Internal(format!(
                        "failed to queue message for run '{}': {e}",
                        run.id
                    ))
                })?;
                return Ok(());
            }
        }
        // Mid-run messages for a batch engine are queued to the run's per-run
        // queue file and delivered at the next turn boundary (resume). The
        // native path (a live PTY) is preferred when the engine has one.
        match self.inner.send_message(run, text).await {
            Ok(()) => {
                self.checkpoint_turn(run)?;
                Ok(())
            }
            Err(EngineError::Unsupported { .. }) => {
                let _ = queue::enqueue(run, text).map_err(|e| {
                    EngineError::Internal(format!(
                        "failed to queue message for run '{}': {e}",
                        run.id
                    ))
                })?;
                Ok(())
            }
            Err(other) => Err(other),
        }
    }

    async fn stop_session(&self, run: &Run, restart: bool) -> Result<(), EngineError> {
        self.inner.stop_session(run, restart).await
    }

    fn job_command(
        &self,
        job: &crate::core::job::JobMetadata,
        turn: crate::engine::TurnInput<'_>,
    ) -> Result<crate::engine::LaunchPlan, EngineError> {
        self.inner.job_command(job, turn)
    }

    fn session_command(
        &self,
        session: &crate::engine::SessionDef,
        resume: crate::engine::ResumeMode,
    ) -> Result<crate::engine::LaunchPlan, EngineError> {
        self.inner.session_command(session, resume)
    }

    fn classify_exit(
        &self,
        exit: crate::engine::run::ExitInfo,
        log_tail: &[u8],
    ) -> crate::core::job::JobStatus {
        self.inner.classify_exit(exit, log_tail)
    }

    fn conversation_id(
        &self,
        job: &crate::core::job::JobMetadata,
    ) -> Option<crate::engine::ContextId> {
        self.inner.conversation_id(job)
    }

    async fn interrupt(&self, run: &Run) -> Result<(), EngineError> {
        // A session-mode run is always interrupted through the wrapped
        // engine's own stop surface: the only way to interrupt a live session
        // is to stop it (an inner engine's native `interrupt` default is
        // `Unsupported` anyway). A job-mode run uses the inner engine's
        // native interrupt when it reports one.
        if run.kind == RunKind::Session {
            self.checkpoint_turn(run)?;
            return self.emulated_interrupt(run).await;
        }
        if self.inner.capabilities().capability("interrupt") == Some(Capability::Native) {
            return self.inner.interrupt(run).await;
        }
        self.checkpoint_turn(run)?;
        self.emulated_interrupt(run).await
    }

    async fn pause(&self, run: &Run, paused: bool) -> Result<(), EngineError> {
        if self.inner.capabilities().capability("pause") == Some(Capability::Native) {
            return self.inner.pause(run, paused).await;
        }
        self.emulated_pause(run, paused).await
    }

    async fn fork(&self, run: &Run, from: &Run) -> Result<RunId, EngineError> {
        // `run` is the (new) run the caller pre-created; `from` is the source.
        if self.inner.capabilities().capability("fork") == Some(Capability::Native) {
            return self.inner.fork(run, from).await;
        }
        let _ = run;
        self.emulated_fork(from).await
    }

    async fn compact(
        &self,
        run: &Run,
        instructions: Option<&str>,
    ) -> Result<Compaction, EngineError> {
        // Exactly one program writes a job's conversation at a time. A
        // compaction serve rewrites the ended conversation, so it holds the
        // same per-job marker that `start`/`retry` hold while their program
        // runs: a retry that starts during a compaction, or a compaction that
        // starts while a retry is launching, is refused with a conflict that
        // names the holder instead of letting two programs write one
        // conversation. Kept here, in the shared emulating surface, so every
        // engine's compaction path is covered regardless of engine.
        // The guard also releases the marker when the caller goes away and the
        // future is dropped in the middle.
        let _writer = crate::core::job::ConversationWriterGuard::begin(
            run.id.as_str(),
            crate::core::job::ConversationWriter::Compact,
        )
        .map_err(|existing| {
            EngineError::Conflict(format!(
                "job '{}' is already being written by {}; a compaction cannot start while it is in progress",
                run.id,
                existing.label()
            ))
        })?;
        self.compact_inner(run, instructions).await
    }

    async fn revert(&self, run: &Run, commit: &str) -> Result<(), EngineError> {
        if self.inner.capabilities().capability("revert") == Some(Capability::Native) {
            return self.inner.revert(run, commit).await;
        }
        self.emulated_revert(run, commit).await
    }

    async fn events(&self, run: &Run, after: u64) -> Result<Vec<EngineEvent>, EngineError> {
        // An engine with a native event stream surfaces it directly; any
        // `Todo` events it carries are also recorded into the emulated list so
        // `/todo` is populated even for engines that stream todos natively.
        let evs = if self.inner.capabilities().capability("job.events") == Some(Capability::Native)
        {
            self.inner.events(run, after).await?
        } else {
            Vec::new()
        };
        for ev in &evs {
            if let EngineEvent::Todo(item) = ev {
                self.record_todo(run, item.clone());
            }
        }
        if !evs.is_empty() {
            return Ok(evs);
        }

        // No native stream (emulated): the todos gathered so far are surfaced
        // as `Todo` events, each exactly once, in the order they were
        // recorded. `sent` is the per-run count already delivered (seeded from
        // the caller's `after` on first poll), so a re-poll only yields the
        // newly recorded items.
        let mut cursor = self.cursor.lock().expect("cursor lock poisoned");
        let sent = cursor.after.entry(run.id.clone()).or_insert(after);
        let todos = self.todo_for(run);
        let events: Vec<EngineEvent> = todos
            .iter()
            .skip(*sent as usize)
            .cloned()
            .map(EngineEvent::Todo)
            .collect();
        *sent = todos.len() as u64;
        Ok(events)
    }

    fn list_models(
        &self,
        config: &crate::core::config::Config,
    ) -> Result<Vec<(String, String)>, EngineError> {
        self.inner.list_models(config)
    }

    fn supports_remote_control(&self) -> bool {
        self.inner.supports_remote_control()
    }

    fn supports_auth(&self) -> bool {
        self.inner.supports_auth()
    }

    fn auth_status(&self, config: &crate::core::config::Config) -> Result<bool, EngineError> {
        self.inner.auth_status(config)
    }

    fn auth_start(
        &self,
        config: &crate::core::config::Config,
        provider: Option<&str>,
        method: Option<&str>,
    ) -> Result<crate::core::auth::AuthStart, EngineError> {
        self.inner.auth_start(config, provider, method)
    }

    fn auth_submit_code(
        &self,
        config: &crate::core::config::Config,
        code: &str,
    ) -> Result<crate::core::auth::AuthResult, EngineError> {
        self.inner.auth_submit_code(config, code)
    }

    fn auth_cancel(&self, config: &crate::core::config::Config) -> Result<(), EngineError> {
        self.inner.auth_cancel(config)
    }

    fn auth_providers_status(
        &self,
        config: &crate::core::config::Config,
    ) -> Result<Vec<crate::core::auth::AuthProviderStatus>, EngineError> {
        self.inner.auth_providers_status(config)
    }

    fn auth_methods(
        &self,
        config: &crate::core::config::Config,
    ) -> Result<crate::core::auth::AuthMethodsResponse, EngineError> {
        self.inner.auth_methods(config)
    }

    fn auth_set_credentials(
        &self,
        config: &crate::core::config::Config,
        provider: &str,
        method: Option<&str>,
        api_key: &str,
    ) -> Result<(), EngineError> {
        self.inner
            .auth_set_credentials(config, provider, method, api_key)
    }

    fn auth_delete_credentials(
        &self,
        config: &crate::core::config::Config,
        provider: &str,
    ) -> Result<(), EngineError> {
        self.inner.auth_delete_credentials(config, provider)
    }

    fn remote_control_enable(
        &self,
        config: &crate::core::config::Config,
    ) -> Result<crate::core::output::CommandOutput, EngineError> {
        self.inner.remote_control_enable(config)
    }

    fn remote_control_disable(
        &self,
        config: &crate::core::config::Config,
    ) -> Result<crate::core::output::CommandOutput, EngineError> {
        self.inner.remote_control_disable(config)
    }

    fn remote_control_status(
        &self,
        config: &crate::core::config::Config,
    ) -> Result<crate::core::output::CommandOutput, EngineError> {
        self.inner.remote_control_status(config)
    }

    fn refresh_quota(
        &self,
        config: &crate::core::config::Config,
        conn: &rusqlite::Connection,
        account_key: &str,
    ) -> Result<Vec<crate::core::quota::model::QuotaSnapshot>, EngineError> {
        self.inner.refresh_quota(config, conn, account_key)
    }

    fn capabilities(&self) -> CapabilityTable {
        self.table()
    }

    fn parse_log_line(&self, line: &str, job_id: &str) -> Vec<crate::engine::logs::LogEntry> {
        self.inner.parse_log_line(line, job_id)
    }

    fn display_name(&self) -> &str {
        self.inner.display_name()
    }

    fn classify_status(&self, exit_code: Option<i32>, log: &str) -> JobStatus {
        self.inner.classify_status(exit_code, log)
    }

    fn extract_response(&self, log: &str) -> Option<String> {
        self.inner.extract_response(log)
    }

    fn extract_error(&self, log: &str) -> Option<String> {
        self.inner.extract_error(log)
    }

    fn extract_usage(&self, log: &str) -> Option<crate::engine::JobUsage> {
        self.inner.extract_usage(log)
    }

    fn normalize_prompt(&self, prompt: &str, job_id: &str, retry_count: u32) -> String {
        self.inner.normalize_prompt(prompt, job_id, retry_count)
    }

    fn configured_program(&self, config: &crate::core::config::Config) -> PathBuf {
        self.inner.configured_program(config)
    }

    fn prepare_session(
        &self,
        session: &crate::engine::SessionDef,
        cfg_path: &std::path::Path,
        settings_path: &std::path::Path,
    ) -> Result<(), String> {
        self.inner.prepare_session(session, cfg_path, settings_path)
    }

    fn readiness(
        &self,
        session: &crate::engine::SessionDef,
        poll_interval: std::time::Duration,
        shutdown: &std::sync::atomic::AtomicBool,
        paused: &std::sync::atomic::AtomicBool,
    ) -> (bool, String) {
        self.inner
            .readiness(session, poll_interval, shutdown, paused)
    }

    fn session_file(
        &self,
        supervisor_config: &crate::orchestrate::config::SupervisorConfig,
        session: &crate::engine::SessionDef,
    ) -> PathBuf {
        self.inner.session_file(supervisor_config, session)
    }

    fn has_session_transcript(&self) -> bool {
        self.inner.has_session_transcript()
    }

    fn supports_legacy_memory_file(&self) -> bool {
        self.inner.supports_legacy_memory_file()
    }

    fn frame_pty_message(&self, payload: &[u8]) -> Vec<u8> {
        self.inner.frame_pty_message(payload)
    }

    fn deliver_session_message(
        &self,
        session: &crate::engine::SessionDef,
        text: &str,
    ) -> Option<crate::engine::ServerDelivery> {
        self.inner.deliver_session_message(session, text)
    }

    fn deliver_session_synthetic(
        &self,
        session: &crate::engine::SessionDef,
        id: &str,
        text: &str,
        description: &str,
        metadata: &serde_json::Value,
    ) -> Option<crate::engine::ServerDelivery> {
        self.inner
            .deliver_session_synthetic(session, id, text, description, metadata)
    }

    fn after_session_spawn(
        &self,
        session: &crate::engine::SessionDef,
        stop: &std::sync::Arc<std::sync::atomic::AtomicBool>,
    ) {
        self.inner.after_session_spawn(session, stop)
    }

    fn engine_ready(&self, session: &crate::engine::SessionDef) -> Option<bool> {
        self.inner.engine_ready(session)
    }

    fn materialize_instructions(
        &self,
        home: &std::path::Path,
        workdir: &std::path::Path,
        global_text: Option<(PathBuf, String)>,
        per_session_text: Option<(PathBuf, String)>,
        log: &mut Vec<String>,
    ) -> bool {
        self.inner
            .materialize_instructions(home, workdir, global_text, per_session_text, log)
    }
}

fn find_state_root(run: &Run) -> Option<PathBuf> {
    if let Some(root) = run.meta.get("state_root").and_then(|v| v.as_str()) {
        if Path::new(root).join("state.sqlite").is_file() {
            return Some(PathBuf::from(root));
        }
    }
    if run.workdir.join("state.sqlite").exists() {
        return Some(run.workdir.clone());
    }
    if let Some(parent) = run.workdir.parent() {
        if parent.join("state.sqlite").exists() {
            return Some(parent.to_path_buf());
        }
        if let Some(gp) = parent.parent() {
            if gp.join("state.sqlite").exists() {
                return Some(gp.to_path_buf());
            }
        }
    }
    None
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::engine::capability::CapabilityTable;
    use crate::engine::run::{Run, RunKind};

    /// A recording mock inner engine: every call is appended to `calls`, and
    /// its capability table is built from the native/emulated sets given.
    struct MockInner {
        id: &'static str,
        table: CapabilityTable,
        calls: Arc<Mutex<Vec<String>>>,
    }

    impl MockInner {
        fn new(
            id: &'static str,
            native: &[CapEndpointKey],
            emulated: &[CapEndpointKey],
            calls: Arc<Mutex<Vec<String>>>,
        ) -> Self {
            Self {
                id,
                table: CapabilityTable::builder(id)
                    .native(native)
                    .emulated(emulated)
                    .build(),
                calls,
            }
        }
    }

    #[async_trait]
    impl Engine for MockInner {
        fn id(&self) -> crate::engine::EngineId {
            self.id.to_string()
        }
        async fn start_job(
            &self,
            spec: JobSpec,
            _ctx: &mut dyn crate::engine::EngineCtx,
        ) -> Result<RunId, EngineError> {
            let ctx = spec.conversation_id.clone().unwrap_or_default();
            self.calls
                .lock()
                .unwrap()
                .push(format!("start_job|{ctx}|{}", spec.prompt));
            Ok(format!("{}-started", self.id))
        }
        async fn resume_job(&self, run: &Run, prompt: &str) -> Result<(), EngineError> {
            self.calls
                .lock()
                .unwrap()
                .push(format!("resume_job|{}|{}", run.id, prompt));
            Ok(())
        }
        async fn job_status(&self, _run: &Run) -> Result<RunStatus, EngineError> {
            Ok(RunStatus::Running)
        }
        async fn start_session(
            &self,
            _spec: SessionSpec,
            _ctx: &mut dyn crate::engine::EngineCtx,
        ) -> Result<RunId, EngineError> {
            Ok(format!("{}-session", self.id))
        }
        async fn send_message(&self, run: &Run, text: &str) -> Result<(), EngineError> {
            self.calls
                .lock()
                .unwrap()
                .push(format!("send_message|{}|{}", run.id, text));
            Err(EngineError::unsupported(self.id, "session.message"))
        }
        async fn stop_session(&self, run: &Run, restart: bool) -> Result<(), EngineError> {
            self.calls
                .lock()
                .unwrap()
                .push(format!("stop_session|{}|{}", run.id, restart));
            Ok(())
        }
        fn job_command(
            &self,
            job: &crate::core::job::JobMetadata,
            _turn: crate::engine::TurnInput<'_>,
        ) -> Result<crate::engine::LaunchPlan, EngineError> {
            self.calls
                .lock()
                .unwrap()
                .push(format!("job_command|{}", job.job_id));
            Ok(crate::engine::LaunchPlan {
                program: std::path::PathBuf::from("/bin/true"),
                args: vec![job.job_id.clone()],
                env: Vec::new(),
                stdin: crate::engine::StdinMode::Null,
                pty: false,
            })
        }
        fn session_command(
            &self,
            session: &crate::engine::SessionDef,
            _resume: crate::engine::ResumeMode,
        ) -> Result<crate::engine::LaunchPlan, EngineError> {
            self.calls
                .lock()
                .unwrap()
                .push(format!("session_command|{}", session.name));
            Ok(crate::engine::LaunchPlan {
                program: std::path::PathBuf::from("/bin/true"),
                args: vec![session.name.clone()],
                env: Vec::new(),
                stdin: crate::engine::StdinMode::Null,
                pty: true,
            })
        }
        fn classify_exit(
            &self,
            exit: crate::engine::run::ExitInfo,
            _log_tail: &[u8],
        ) -> crate::core::job::JobStatus {
            match exit.code {
                Some(0) => crate::core::job::JobStatus::Done,
                _ => crate::core::job::JobStatus::Failed,
            }
        }
        fn conversation_id(
            &self,
            job: &crate::core::job::JobMetadata,
        ) -> Option<crate::engine::ContextId> {
            job.conversation_id.clone()
        }
        async fn pause(&self, run: &Run, paused: bool) -> Result<(), EngineError> {
            self.calls
                .lock()
                .unwrap()
                .push(format!("pause|{}|{}", run.id, paused));
            Ok(())
        }
        fn capabilities(&self) -> CapabilityTable {
            self.table.clone()
        }
    }

    #[tokio::test]
    async fn wrapper_is_transparent_until_enabled() {
        let calls: Arc<Mutex<Vec<String>>> = Arc::new(Mutex::new(Vec::new()));
        let inner = Arc::new(MockInner::new(
            "mock",
            &["interrupt", "pause"],
            &[],
            Arc::clone(&calls),
        ));
        let engine = EmulatingEngine::new_over(inner);
        let run = Run::new("r-1", RunKind::Session, "/workspace/proj");

        // Transparent capability report before any enable: the inner table.
        assert_eq!(engine.capability("interrupt"), Capability::Native);
        assert_eq!(engine.capability("fork"), Capability::Unsupported);

        // Native interrupt passes through to the inner engine's stop surface.
        engine.interrupt(&run).await.unwrap();
        assert!(calls
            .lock()
            .unwrap()
            .iter()
            .any(|c| c.starts_with("stop_session|r-1|")));

        // enable() flips only the reported label, not the dispatch.
        engine.enable("pause");
        assert_eq!(engine.capability("pause"), Capability::Emulated);
        engine.pause(&run, true).await.unwrap();
        assert!(
            calls.lock().unwrap().iter().any(|c| c == "pause|r-1|true"),
            "inner pause must still be the native dispatch (enable only flips the table)"
        );
    }

    #[tokio::test]
    async fn emulated_interrupt_uses_stop_surface_for_sessions() {
        let calls: Arc<Mutex<Vec<String>>> = Arc::new(Mutex::new(Vec::new()));
        let inner = Arc::new(MockInner::new("mock", &[], &[], Arc::clone(&calls)));
        let engine = EmulatingEngine::new_over(inner);
        let run = Run::new("r-2", RunKind::Session, "/workspace/proj");

        engine.interrupt(&run).await.unwrap();
        assert!(calls
            .lock()
            .unwrap()
            .iter()
            .any(|c| c == "stop_session|r-2|false"));
    }

    #[tokio::test]
    async fn emulated_interrupt_for_job_without_native_is_unsupported() {
        let calls: Arc<Mutex<Vec<String>>> = Arc::new(Mutex::new(Vec::new()));
        let inner = Arc::new(MockInner::new("mock", &[], &[], Arc::clone(&calls)));
        let engine = EmulatingEngine::new_over(inner);
        let run = Run::new("r-3", RunKind::Job, "/workspace/proj");
        assert!(matches!(
            engine.interrupt(&run).await.unwrap_err(),
            EngineError::Unsupported {
                endpoint: "interrupt",
                ..
            }
        ));
    }

    #[tokio::test]
    async fn resume_job_drains_queued_messages_into_prompt() {
        let tmp = tempfile::tempdir().unwrap();
        let calls: Arc<Mutex<Vec<String>>> = Arc::new(Mutex::new(Vec::new()));
        let inner = Arc::new(MockInner::new("mock", &[], &[], Arc::clone(&calls)));
        let engine = EmulatingEngine::new_over(inner);
        let run = Run::new("r-4", RunKind::Job, tmp.path());

        // send_message is Unsupported in the mock -> queued.
        engine.send_message(&run, "mid-run ping").await.unwrap();
        assert_eq!(queue::len(&run).unwrap(), 1);

        // resume drains the queue and passes the queued text with the prompt.
        engine.resume_job(&run, "continue").await.unwrap();
        let recorded = calls.lock().unwrap().clone();
        let resume = recorded
            .iter()
            .find(|c| c.starts_with("resume_job|r-4|"))
            .cloned()
            .unwrap();
        assert!(
            resume.contains("mid-run ping"),
            "queued message lost: {resume}"
        );
        assert_eq!(queue::len(&run).unwrap(), 0, "queue must drain on resume");
    }

    #[tokio::test]
    async fn emulated_compact_writes_record_and_is_graceful_without_config() {
        let tmp = tempfile::tempdir().unwrap();
        let workdir = tmp.path().join("work");
        std::fs::create_dir_all(&workdir).unwrap();
        let init = crate::core::reaper::output_tracked(
            crate::core::git::hardened_git(workdir.parent().unwrap())
                .unwrap()
                .arg("init")
                .arg("-b")
                .arg("main")
                .arg(&workdir),
        )
        .unwrap();
        assert!(init.status.success());
        std::process::Command::new("git")
            .args(["-C", workdir.to_string_lossy().as_ref()])
            .args(["config", "user.name", "emulate-compact-test"])
            .status()
            .unwrap();
        std::process::Command::new("git")
            .args(["-C", workdir.to_string_lossy().as_ref()])
            .args(["config", "user.email", "emulate@example.com"])
            .status()
            .unwrap();
        std::fs::write(workdir.join("a.txt"), "a\n").unwrap();
        crate::core::git::commit_uncommitted_changes(&workdir, "summ", "add a", None).unwrap();

        let calls: Arc<Mutex<Vec<String>>> = Arc::new(Mutex::new(Vec::new()));
        let inner = Arc::new(MockInner::new("mock", &[], &[], Arc::clone(&calls)));
        let runs = Arc::new(EngineRunRegistry::default());
        let engine = EmulatingEngine::new_over_with(inner, Arc::clone(&runs));
        let mut run = Run::new("r-5", RunKind::Job, &workdir);
        run.context_id = Some("ctx-5".to_string());
        run.engine = "mock".to_string();
        runs.register(run.clone());

        // No config attached (test/registry wrapper): the compact record is
        // still written and the endpoint answers Ok -- the restart is
        // best-effort and deferred, never an engine gap.
        engine.compact(&run, None).await.unwrap();

        assert!(
            compact::compact_meta_path(&run).exists(),
            "compact must write its record file"
        );
        let record: serde_json::Value = serde_json::from_str(
            &std::fs::read_to_string(compact::compact_meta_path(&run)).unwrap(),
        )
        .unwrap();
        assert!(
            record["summary"]
                .as_str()
                .is_some_and(|s| s.contains("add a")),
            "compact summary must capture the worktree history"
        );

        // No restart was attempted: the wrapper has no config, so the mock's
        // start_job was never called.
        let recorded = calls.lock().unwrap().clone();
        assert!(
            recorded.iter().all(|c| !c.starts_with("start_job|")),
            "compact without a config must not attempt a restart: {recorded:?}"
        );
    }

    #[tokio::test]
    async fn enable_all_flips_only_emulated_capabilities() {
        let calls: Arc<Mutex<Vec<String>>> = Arc::new(Mutex::new(Vec::new()));
        // Native: interrupt + pause; everything else emulated-able.
        let inner = Arc::new(MockInner::new(
            "mock",
            &["interrupt", "pause"],
            &[],
            Arc::clone(&calls),
        ));
        let engine = EmulatingEngine::new_over(inner);
        engine.enable_all();

        // Native endpoints stay Native.
        assert_eq!(engine.capability("interrupt"), Capability::Native);
        assert_eq!(engine.capability("pause"), Capability::Native);
        // The remaining control keys are now Emulated.
        for key in ["fork", "compact", "revert", "todo"] {
            assert_eq!(engine.capability(key), Capability::Emulated, "{key}");
        }
        // Session-only native surface is untouched.
        assert_eq!(engine.capability("session.start"), Capability::Unsupported);
    }

    #[tokio::test]
    async fn emulated_events_surface_each_todo_once() {
        let calls: Arc<Mutex<Vec<String>>> = Arc::new(Mutex::new(Vec::new()));
        let inner = Arc::new(MockInner::new("mock", &[], &[], Arc::clone(&calls)));
        let engine = EmulatingEngine::new_over(inner);
        let run = Run::new("r-6", RunKind::Job, "/workspace/proj");

        engine.record_todo(
            &run,
            TodoItem {
                content: "one".into(),
                status: None,
            },
        );
        engine.record_todo(
            &run,
            TodoItem {
                content: "two".into(),
                status: None,
            },
        );

        // First poll within cursor range surfaces both.
        let evs = engine.events(&run, 0).await.unwrap();
        let todos: Vec<&EngineEvent> = evs
            .iter()
            .filter(|e| matches!(e, EngineEvent::Todo(_)))
            .collect();
        assert_eq!(todos.len(), 2);

        // Second poll (same cursor) surfaces nothing new, not a duplicate.
        let evs2 = engine.events(&run, 0).await.unwrap();
        assert!(evs2.is_empty(), "re-poll must not duplicate: {evs2:?}");
    }

    #[tokio::test]
    async fn emulated_fork_registers_a_new_run_with_copied_worktree() {
        let tmp = tempfile::tempdir().unwrap();
        let src = tmp.path().join("work");
        std::fs::create_dir_all(&src).unwrap();
        std::fs::write(src.join("a.txt"), "a\n").unwrap();
        // A .git dir is excluded from the copy (the fork is an independent dir).
        std::fs::create_dir_all(src.join(".git")).unwrap();
        std::fs::write(src.join(".git/config"), "x\n").unwrap();

        let calls: Arc<Mutex<Vec<String>>> = Arc::new(Mutex::new(Vec::new()));
        let inner = Arc::new(MockInner::new("mock", &[], &[], Arc::clone(&calls)));
        let runs = Arc::new(EngineRunRegistry::default());
        let engine = EmulatingEngine::new_over_with(inner, Arc::clone(&runs));

        let mut from = Run::new("r-fork", RunKind::Job, &src);
        from.context_id = Some("ctx-f".to_string());
        from.engine = "mock".to_string();

        let placeholder = Run::new("r-fork:pending", RunKind::Job, &src);
        let new_id = engine.fork(&placeholder, &from).await.unwrap();
        assert!(new_id.starts_with("r-fork-fork-"), "{new_id}");

        let forked = runs.lookup(&new_id).expect("forked run must be registered");
        assert_eq!(forked.context_id.as_deref(), Some("ctx-f"));
        assert!(forked.workdir.join("a.txt").exists());
        assert!(
            !forked.workdir.join(".git").exists(),
            "the fork must not carry the source .git dir"
        );
    }

    /// Build the production job layout for a fork test: a private bare repo
    /// (`<repos_root>/proj.git`), the source job worktree as a *linked* worktree
    /// of that repo (so its HEAD commit lives in the repo the fork is created
    /// from), a job row for it, and a state db at a separate `state/` root that
    /// the engine's attached config resolves (the production path, where the
    /// source workdir's parent does not itself hold the state db). Returns the
    /// engine (with the config attached) plus the paths the tests assert on.
    async fn fork_job_fixture(
        job_id: &str,
    ) -> (
        Arc<EngineRunRegistry>,
        EmulatingEngine,
        tempfile::TempDir,
        PathBuf, // state_root
        PathBuf, // source worktree
        PathBuf, // bare repo
        String,  // source HEAD sha (before the fork)
    ) {
        use crate::core::job::{JobMetadata, JobStatus};

        let tmp = tempfile::tempdir().unwrap();
        let root = tmp.path();
        let state_root = root.join("state");
        let workspace_root = root.join("ws");
        let repos_root = root.join("repos");
        let src = root.join("work");
        let repo = repos_root.join("proj.git");
        for d in [
            &state_root,
            &workspace_root,
            &repos_root,
            src.parent().unwrap(),
        ] {
            std::fs::create_dir_all(d).unwrap();
        }

        let git = |args: &[&str]| {
            let out = std::process::Command::new("git")
                .args([
                    "-c",
                    "user.name=emulate-fork-test",
                    "-c",
                    "user.email=fork@test.local",
                ])
                .args(args)
                .env("GIT_AUTHOR_NAME", "emulate-fork-test")
                .env("GIT_AUTHOR_EMAIL", "fork@test.local")
                .env("GIT_COMMITTER_NAME", "emulate-fork-test")
                .env("GIT_COMMITTER_EMAIL", "fork@test.local")
                .output()
                .unwrap();
            assert!(
                out.status.success(),
                "git {args:?} failed: {}",
                String::from_utf8_lossy(&out.stderr)
            );
            String::from_utf8_lossy(&out.stdout).trim().to_string()
        };

        // Private bare repo with a `main` branch carrying one commit.
        git(&[
            "init",
            "--bare",
            "-b",
            "main",
            repo.to_string_lossy().as_ref(),
        ]);
        git(&[
            "init",
            "-b",
            "main",
            workspace_root.to_string_lossy().as_ref(),
        ]);
        std::fs::write(workspace_root.join("a.txt"), "a\n").unwrap();
        std::fs::write(workspace_root.join("b.txt"), "b\n").unwrap();
        git(&["-C", workspace_root.to_string_lossy().as_ref(), "add", "-A"]);
        git(&[
            "-C",
            workspace_root.to_string_lossy().as_ref(),
            "commit",
            "-m",
            "init",
        ]);
        git(&[
            "-C",
            workspace_root.to_string_lossy().as_ref(),
            "push",
            repo.to_string_lossy().as_ref(),
            "main",
        ]);
        // The source job worktree: a linked worktree of the private repo.
        git(&[
            "-C",
            repo.to_string_lossy().as_ref(),
            "worktree",
            "add",
            "-b",
            "agent-run/r-fork",
            src.to_string_lossy().as_ref(),
            "main",
        ]);

        // The state db (resolved by the attached config's state_root).
        crate::state::StateDb::open(&state_root).unwrap();
        let source = JobMetadata {
            job_id: job_id.to_string(),
            project: "proj".to_string(),
            prompt: "build it".to_string(),
            resolved_prompt: "build it".to_string(),
            model: Some("m-1".to_string()),
            effort: Some("high".to_string()),
            sandbox: true,
            mode: "code".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: chrono::Utc::now(),
            worktree_path: src.clone(),
            branch: "agent-run/r-fork".to_string(),
            base_ref: "main".to_string(),
            conversation_id: Some("ctx-f".to_string()),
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
            engine: Some("mock".to_string()),
            finished_at: None,
            forked_from: None,
            continuation_count: 0,
        };
        source.insert_new(&state_root, None).unwrap();
        // The fork reads the source's uncommitted state in the source's
        // sandbox (the policy-gone check refuses a gone policy), so the
        // fixture source job needs its policy file: the for_job shape plus
        // the repo rw grant (the worktree's admin dir lives in the repo).
        crate::core::git::test_support::write_job_policy_file_for_tests(
            &state_root,
            job_id,
            &src,
            Some(&repo),
        );

        let config = crate::core::config::Config {
            state_root,
            workspace_root,
            repos_root,
            ..Default::default()
        };
        let runs = Arc::new(EngineRunRegistry::default());
        let calls: Arc<Mutex<Vec<String>>> = Arc::new(Mutex::new(Vec::new()));
        let inner = Arc::new(MockInner::new("mock", &[], &[], calls));
        let engine = EmulatingEngine::new_over_with(inner, Arc::clone(&runs));
        engine.set_config(Arc::new(config));

        let src_head = git(&["-C", src.to_string_lossy().as_ref(), "rev-parse", "HEAD"]);
        let state_ret = root.join("state");
        (runs, engine, tmp, state_ret, src, repo, src_head)
    }

    /// A job fork builds a REAL git worktree on `agent-run/<id>` at the source
    /// HEAD and carries the source's uncommitted state (tracked diff + untracked
    /// files) over; it also writes a finished/idle job record.
    // The launcher guard deliberately spans the awaited fixture: it
    // serializes the process-global KUBEADP_SANDBOX_LAUNCHER env against the
    // other launcher tests (which may remove the variable mid-run).
    #[allow(clippy::await_holding_lock)]
    #[tokio::test]
    async fn emulated_fork_of_a_job_creates_a_git_worktree_and_job_record() {
        use crate::core::job::{JobMetadata, JobStatus};

        // The fork reads the source's uncommitted state through the source's
        // sandbox: point the launcher at the built agent binary and hold the
        // guard for the whole body.
        let _launcher_guard = crate::core::git::test_support::launcher_guard();
        crate::core::git::test_support::point_launcher_at_agent_binary_for_tests();

        let (runs, engine, _tmp, state_root, src, repo, src_head) =
            fork_job_fixture("r-fork").await;
        // The source has uncommitted state: a tracked modification, a tracked
        // deletion and a new untracked file.
        std::fs::write(src.join("a.txt"), "a\nforked\n").unwrap();
        std::fs::remove_file(src.join("b.txt")).unwrap();
        std::fs::write(src.join("untracked.txt"), "new\n").unwrap();

        let mut from = Run::new("r-fork", RunKind::Job, &src);
        from.context_id = Some("ctx-f".to_string());
        from.engine = "mock".to_string();
        let placeholder = Run::new("r-fork:pending", RunKind::Job, &src);
        let new_id = engine.fork(&placeholder, &from).await.unwrap();
        assert!(new_id.starts_with("r-fork-fork-"), "{new_id}");

        let forked = runs.lookup(&new_id).expect("forked run must be registered");
        let fwt = &forked.workdir;

        // The fork worktree is a real git worktree (not a plain copy).
        let gitout = |args: &[&str]| -> String {
            let out = std::process::Command::new("git")
                .args(args)
                .output()
                .unwrap();
            assert!(
                out.status.success(),
                "git {args:?} failed: {}",
                String::from_utf8_lossy(&out.stderr)
            );
            String::from_utf8_lossy(&out.stdout).trim().to_string()
        };
        assert_eq!(
            gitout(&[
                "-C",
                fwt.to_string_lossy().as_ref(),
                "rev-parse",
                "--abbrev-ref",
                "HEAD",
            ]),
            format!("agent-run/{new_id}"),
            "the fork worktree must be checked out on its own branch"
        );
        // The carried tracked diff (modified + deleted) and the untracked file.
        let diff = gitout(&["-C", fwt.to_string_lossy().as_ref(), "diff", "HEAD"]);
        assert!(
            diff.contains("forked"),
            "the carried modification must be present in the fork diff: {diff}"
        );
        assert!(
            !fwt.join("b.txt").exists(),
            "the carried deletion must be present (b.txt removed)"
        );
        assert!(
            fwt.join("untracked.txt").exists(),
            "the untracked file must be copied to the fork"
        );

        // The job record: finished/idle, its own worktree + branch, forked_from
        // the source, base pinned at the source HEAD.
        let row = JobMetadata::load(&state_root, &new_id).expect("fork job record must exist");
        assert_eq!(row.forked_from.as_deref(), Some("r-fork"));
        assert_eq!(row.status, Some(JobStatus::Done));
        assert_eq!(row.exit_code, Some(0));
        assert_eq!(
            row.conversation_id, None,
            "a fork starts without a conversation"
        );
        assert_eq!(row.retry_count, 0);
        assert_eq!(row.branch, format!("agent-run/{new_id}"));
        assert_eq!(row.worktree_path, forked.workdir);
        assert_eq!(row.project, "proj");
        assert_eq!(row.model.as_deref(), Some("m-1"));
        assert_eq!(row.engine.as_deref(), Some("mock"));
        assert_eq!(
            row.base_ref, src_head,
            "the fork is pinned at the source HEAD"
        );
        assert!(
            gitout(&[
                "-C",
                repo.to_string_lossy().as_ref(),
                "rev-parse",
                "--verify",
                &format!("refs/heads/agent-run/{new_id}"),
            ])
            .chars()
            .all(|c| c.is_ascii_hexdigit()),
            "the fork branch must be a real ref in the project repo"
        );
    }

    /// A commit on the fork's branch lands on the fork only: the source
    /// worktree, its branch and its uncommitted state are untouched.
    // The launcher guard deliberately spans the awaited fixture (see the
    // first fork test above).
    #[allow(clippy::await_holding_lock)]
    #[tokio::test]
    async fn emulated_fork_commit_is_isolated_from_the_source() {
        // The fork reads the source's uncommitted state through the source's
        // sandbox: point the launcher at the built agent binary and hold the
        // guard for the whole body.
        let _launcher_guard = crate::core::git::test_support::launcher_guard();
        crate::core::git::test_support::point_launcher_at_agent_binary_for_tests();

        let (_runs, engine, _tmp, _state_root, src, repo, src_head) =
            fork_job_fixture("r-fork").await;
        std::fs::write(src.join("a.txt"), "a\nforked\n").unwrap();
        std::fs::write(src.join("untracked.txt"), "new\n").unwrap();

        let mut from = Run::new("r-fork", RunKind::Job, &src);
        from.engine = "mock".to_string();
        let placeholder = Run::new("r-fork:pending", RunKind::Job, &src);
        let new_id = engine.fork(&placeholder, &from).await.unwrap();
        let fwt = _runs
            .lookup(&new_id)
            .expect("forked run must be registered")
            .workdir;

        // Commit the fork's carried changes on its own branch.
        assert!(
            crate::core::git::commit_uncommitted_changes(&fwt, &new_id, "carry", None).unwrap(),
            "the fork's uncommitted work must be committable"
        );
        let rev = |args: &[&str]| -> String {
            let out = std::process::Command::new("git")
                .args(args)
                .output()
                .unwrap();
            assert!(
                out.status.success(),
                "git {args:?} failed: {}",
                String::from_utf8_lossy(&out.stderr)
            );
            String::from_utf8_lossy(&out.stdout).trim().to_string()
        };
        let fork_tip = rev(&[
            "-C",
            repo.to_string_lossy().as_ref(),
            "rev-parse",
            &format!("refs/heads/agent-run/{new_id}"),
        ]);
        assert_ne!(
            fork_tip, src_head,
            "the fork branch must move past the source HEAD"
        );

        // The source is untouched: same HEAD, same branch tip, same file state.
        let src_head_after = rev(&["-C", src.to_string_lossy().as_ref(), "rev-parse", "HEAD"]);
        assert_eq!(src_head_after, src_head, "the source HEAD must not move");
        let src_branch_tip = rev(&[
            "-C",
            repo.to_string_lossy().as_ref(),
            "rev-parse",
            "refs/heads/agent-run/r-fork",
        ]);
        assert_eq!(
            src_branch_tip, src_head,
            "the source branch tip must not move"
        );
        assert_eq!(
            std::fs::read_to_string(src.join("a.txt")).unwrap(),
            "a\nforked\n",
            "the source worktree file must be unchanged"
        );
        assert!(
            src.join("untracked.txt").exists(),
            "the source untracked file must remain"
        );
    }

    /// `clean <fork> --force` removes the fork worktree and its branch, and the
    /// source job's worktree, branch and record survive.
    // The launcher guard deliberately spans the awaited fixture (see the
    // first fork test above).
    #[allow(clippy::await_holding_lock)]
    #[tokio::test]
    async fn emulated_fork_clean_removes_only_the_fork() {
        use crate::core::job::JobMetadata;

        // The fork reads the source's uncommitted state through the source's
        // sandbox: point the launcher at the built agent binary and hold the
        // guard for the whole body.
        let _launcher_guard = crate::core::git::test_support::launcher_guard();
        crate::core::git::test_support::point_launcher_at_agent_binary_for_tests();

        let (_runs, engine, _tmp, state_root, src, repo, _src_head) =
            fork_job_fixture("r-fork").await;
        std::fs::write(src.join("a.txt"), "a\nforked\n").unwrap();
        std::fs::write(src.join("untracked.txt"), "new\n").unwrap();

        let mut from = Run::new("r-fork", RunKind::Job, &src);
        from.engine = "mock".to_string();
        let placeholder = Run::new("r-fork:pending", RunKind::Job, &src);
        let new_id = engine.fork(&placeholder, &from).await.unwrap();
        let fwt = _runs
            .lookup(&new_id)
            .expect("forked run registered")
            .workdir
            .clone();
        let fork_branch = format!("agent-run/{new_id}");
        let config = engine.config().expect("config attached");

        // The fork is dirty (carried uncommitted work), so a plain clean is
        // refused; --force removes it.
        let plain = crate::core::commands::clean::run(
            &config,
            &crate::core::args::CleanArgs {
                job_id: new_id.clone(),
                force: false,
                purge_log: false,
            },
        );
        assert!(
            plain.is_err(),
            "a dirty fork must not be removed without --force"
        );

        crate::core::commands::clean::run(
            &config,
            &crate::core::args::CleanArgs {
                job_id: new_id.clone(),
                force: true,
                purge_log: false,
            },
        )
        .unwrap();

        assert!(!fwt.exists(), "the fork worktree must be removed");
        assert!(
            !crate::core::git::git_ref_exists(&repo, &fork_branch).unwrap(),
            "the fork branch must be deleted"
        );
        assert!(
            JobMetadata::load(&state_root, &new_id).is_err(),
            "the fork job record must be removed"
        );

        // The source job is untouched: worktree, branch and record intact.
        assert!(src.exists() && src.join("a.txt").exists());
        assert!(
            crate::core::git::git_ref_exists(&repo, "agent-run/r-fork").unwrap(),
            "the source branch must survive"
        );
        let src_row = JobMetadata::load(&state_root, "r-fork").expect("source record intact");
        assert_eq!(src_row.worktree_path, src);
    }

    /// A job whose worktree is not a git worktree cannot be forked as a job: a
    /// clear, actionable error.
    // The launcher guard deliberately spans the awaited fork (see the first
    // fork test above).
    #[allow(clippy::await_holding_lock)]
    #[tokio::test]
    async fn emulated_fork_of_a_non_git_source_is_an_error() {
        use crate::core::job::{JobMetadata, JobStatus};

        // The fork's source-read runs in the source's sandbox (it must fail
        // with the non-git error, not a launcher one): point the launcher at
        // the built agent binary and hold the guard for the whole body.
        let _launcher_guard = crate::core::git::test_support::launcher_guard();
        crate::core::git::test_support::point_launcher_at_agent_binary_for_tests();

        let tmp = tempfile::tempdir().unwrap();
        let state_root = tmp.path().to_path_buf();
        let src = tmp.path().join("work");
        std::fs::create_dir_all(&src).unwrap();
        std::fs::write(src.join("a.txt"), "a\n").unwrap();
        crate::state::StateDb::open(&state_root).unwrap();
        let source = JobMetadata {
            job_id: "r-plain".to_string(),
            project: "proj".to_string(),
            prompt: "build it".to_string(),
            resolved_prompt: "build it".to_string(),
            model: Some("m-1".to_string()),
            effort: Some("high".to_string()),
            sandbox: true,
            mode: "code".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: chrono::Utc::now(),
            worktree_path: src.clone(),
            branch: "agent-run/r-plain".to_string(),
            base_ref: "main".to_string(),
            conversation_id: Some("ctx-f".to_string()),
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
            engine: Some("mock".to_string()),
            finished_at: None,
            forked_from: None,
            continuation_count: 0,
        };
        source.insert_new(&state_root, None).unwrap();
        // The fork must pass the source's policy-gone check to reach the
        // non-git refusal: give the plain source its (repo-less) policy file.
        crate::core::git::test_support::write_job_policy_file_for_tests(
            &state_root,
            "r-plain",
            &src,
            None,
        );

        let runs = Arc::new(EngineRunRegistry::default());
        let calls: Arc<Mutex<Vec<String>>> = Arc::new(Mutex::new(Vec::new()));
        let inner = Arc::new(MockInner::new("mock", &[], &[], calls));
        let engine = EmulatingEngine::new_over_with(inner, Arc::clone(&runs));
        engine.set_config(Arc::new(crate::core::config::Config {
            state_root: state_root.clone(),
            ..Default::default()
        }));

        let mut from = Run::new("r-plain", RunKind::Job, &src);
        from.engine = "mock".to_string();
        let placeholder = Run::new("r-plain:pending", RunKind::Job, &src);
        let err = engine.fork(&placeholder, &from).await.unwrap_err();
        assert!(
            err.to_string().contains("not a git worktree"),
            "a non-git source must give a clear error, got: {err}"
        );
        assert!(
            !runs.all().iter().any(|r| r.id.contains("-fork-")),
            "a failed fork must not register a run"
        );
    }

    /// A bare run fork (no resolvable jobs row) stays run-only: no job record.
    #[tokio::test]
    async fn emulated_fork_without_a_job_row_creates_no_record() {
        let tmp = tempfile::tempdir().unwrap();
        let state_root = tmp.path().to_path_buf();
        let src = state_root.join("work");
        std::fs::create_dir_all(&src).unwrap();
        std::fs::write(src.join("a.txt"), "a\n").unwrap();
        crate::state::StateDb::open(&state_root).unwrap();

        let calls: Arc<Mutex<Vec<String>>> = Arc::new(Mutex::new(Vec::new()));
        let inner = Arc::new(MockInner::new("mock", &[], &[], Arc::clone(&calls)));
        let runs = Arc::new(EngineRunRegistry::default());
        let engine = EmulatingEngine::new_over_with(inner, Arc::clone(&runs));

        let mut from = Run::new("r-bare", RunKind::Job, &src);
        from.engine = "mock".to_string();
        let placeholder = Run::new("r-bare:pending", RunKind::Job, &src);
        let new_id = engine.fork(&placeholder, &from).await.unwrap();

        assert!(
            runs.lookup(&new_id).is_some(),
            "the fork run is still registered"
        );
        assert!(
            crate::core::job::JobMetadata::load(&state_root, &new_id).is_err(),
            "a run with no jobs row must not gain one from a fork"
        );
    }

    #[test]
    fn copy_worktree_preserves_symlinks_without_following_cycles() {
        let tmp = tempfile::tempdir().unwrap();
        let src = tmp.path().join("src");
        let dst = tmp.path().join("dst");
        std::fs::create_dir_all(&src).unwrap();
        std::fs::write(src.join("file.txt"), "hello\n").unwrap();
        // A directory symlink loop (`loop -> .`) would infinitely recurse if followed.
        std::os::unix::fs::symlink(".", src.join("loop")).unwrap();
        std::os::unix::fs::symlink("file.txt", src.join("rel_link")).unwrap();

        copy_worktree(&src, &dst).expect("copy_worktree must succeed on symlinks and cycles");
        let loop_meta = std::fs::symlink_metadata(dst.join("loop")).unwrap();
        assert!(loop_meta.file_type().is_symlink());
        assert_eq!(
            std::fs::read_link(dst.join("loop")).unwrap(),
            std::path::PathBuf::from(".")
        );
        let rel_meta = std::fs::symlink_metadata(dst.join("rel_link")).unwrap();
        assert!(rel_meta.file_type().is_symlink());
        assert_eq!(
            std::fs::read_link(dst.join("rel_link")).unwrap(),
            std::path::PathBuf::from("file.txt")
        );
    }

    #[tokio::test]
    async fn pause_on_finished_job_is_refused() {
        let tmp = tempfile::tempdir().unwrap();
        let state_root = tmp.path().to_path_buf();
        let work = state_root.join("work");
        std::fs::create_dir_all(&work).unwrap();
        crate::state::StateDb::open(&state_root).unwrap();

        let job = crate::core::job::JobMetadata {
            job_id: "done-pause-job".to_string(),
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
            branch: "agent-run/done-pause-job".to_string(),
            base_ref: "main".to_string(),
            conversation_id: Some("conv-done".to_string()),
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
            engine: Some("claude-code".to_string()),
            finished_at: Some(chrono::Utc::now()),
            forked_from: None,
            continuation_count: 0,
        };
        job.insert_new(&state_root, None).unwrap();

        let calls: Arc<Mutex<Vec<String>>> = Arc::new(Mutex::new(Vec::new()));
        let inner = Arc::new(MockInner::new("claude-code", &[], &[], calls));
        let engine = EmulatingEngine::new_over(inner);
        engine.set_config(Arc::new(crate::core::config::Config {
            state_root: state_root.clone(),
            ..Default::default()
        }));

        let run = Run::from_job(&job, "claude-code", &state_root);
        let err = engine.pause(&run, true).await.unwrap_err();
        assert!(
            matches!(err, EngineError::Conflict(_)),
            "expected Conflict error, got: {err}"
        );
        assert!(err.to_string().contains("already finished"));
    }

    #[tokio::test]
    async fn pause_persists_frees_slot_skips_recovery_holds_messages_and_resumes_all_engines() {
        use std::os::unix::fs::PermissionsExt;

        for engine_id in ["opencode", "claude-code", "antigravity"] {
            let tmp = tempfile::tempdir().unwrap();
            let state_root = tmp.path().join("state");
            let ws = tmp.path().join("ws");
            let work = ws.join(format!("work-{engine_id}"));
            std::fs::create_dir_all(&work).unwrap();
            crate::state::StateDb::open(&state_root).unwrap();

            // Write a fake engine binary whose name matches the engine so
            // kill/cmdline checks recognize it, writes conversation_id, and
            // loops appending to stdout until killed.
            let fake_bin = tmp.path().join(format!("{engine_id}-fake"));
            let capture_file = tmp.path().join(format!("{engine_id}-prompt.txt"));
            let loop_script = format!(
                "#!/bin/sh\necho '{{\"sessionID\":\"conv-{engine_id}\",\"conversation_id\":\"conv-{engine_id}\",\"session_id\":\"conv-{engine_id}\"}}'\nwhile true; do echo \"tick\"; sleep 1; done\n"
            );
            std::fs::write(&fake_bin, loop_script).unwrap();
            let mut perms = std::fs::metadata(&fake_bin).unwrap().permissions();
            perms.set_mode(0o755);
            std::fs::set_permissions(&fake_bin, perms).unwrap();

            let mut config = crate::core::config::Config {
                state_root: state_root.clone(),
                workspace_root: ws.clone(),
                repos_root: ws.join(".agent-repos"),
                max_parallel: 1,
                antigravity_path: fake_bin.clone(),
                claude_code_path: fake_bin.clone(),
                opencode_path: fake_bin.clone(),
                ..Default::default()
            };
            config.default_engine = Some(engine_id.to_string());

            let job_id = format!("pause-{engine_id}");
            let log_path = crate::core::job::JobMetadata::log_path(&state_root, &job_id);
            std::fs::create_dir_all(log_path.parent().unwrap()).unwrap();
            let log_file = std::fs::File::create(&log_path).unwrap();

            let mut child = std::process::Command::new(&fake_bin)
                .stdout(log_file)
                .stderr(std::process::Stdio::null())
                .spawn()
                .expect("spawn fake engine");
            let pid = child.id();
            let start_time = crate::core::job::get_process_start_time(pid);

            let started_at = chrono::Utc::now() - chrono::Duration::seconds(20);
            let job = crate::core::job::JobMetadata {
                job_id: job_id.clone(),
                project: "proj".to_string(),
                prompt: "initial prompt".to_string(),
                resolved_prompt: "initial prompt".to_string(),
                model: None,
                effort: None,
                sandbox: false,
                mode: "normal".to_string(),
                add_dirs: vec![],
                print_timeout: None,
                created_at: started_at,
                worktree_path: work.clone(),
                branch: format!("agent-run/{job_id}"),
                base_ref: "main".to_string(),
                conversation_id: Some(format!("conv-{engine_id}")),
                retry_count: 0,
                pid: Some(pid),
                exit_code: None,
                status: Some(JobStatus::Running),
                hindsight: Some(false),
                auto_recall: Some(false),
                auto_retain: Some(false),
                retry_prompt: None,
                read_only: false,
                external_worktree: false,
                pid_start_time: start_time,
                hindsight_bank: None,
                proxy: None,
                max_runtime: Some(chrono::Duration::seconds(60)),
                started_at: Some(started_at),
                hindsight_query: None,
                hindsight_turn_sync: None,
                compact_before_retry: None,
                sandbox_info: None,
                engine: Some(engine_id.to_string()),
                finished_at: None,
                forked_from: None,
                continuation_count: 0,
            };
            job.insert_new(&state_root, None).unwrap();

            // Wait briefly so the fake engine emits at least one line.
            std::thread::sleep(std::time::Duration::from_millis(150));

            let calls: Arc<Mutex<Vec<String>>> = Arc::new(Mutex::new(Vec::new()));
            let inner = Arc::new(MockInner::new(engine_id, &[], &[], calls));
            let engine = EmulatingEngine::new_over(inner);
            engine.set_config(Arc::new(config.clone()));
            let run = Run::from_job(&job, engine_id, &state_root);

            // Pause the running job.
            engine.pause(&run, true).await.unwrap();
            let _ = child.wait();

            let loaded = crate::core::job::JobMetadata::load(&state_root, &job_id).unwrap();
            assert_eq!(
                crate::core::job::compute_status(&loaded, &state_root),
                JobStatus::Paused,
                "engine {engine_id}: job must be Paused"
            );
            assert!(
                !crate::core::job::is_pid_alive(pid),
                "engine {engine_id}: paused process must be terminated"
            );
            assert!(
                crate::core::job::is_job_paused(&state_root, &job_id),
                "engine {engine_id}: run_meta.paused must be persisted"
            );
            assert!(
                crate::core::job::job_paused_at(&state_root, &job_id).is_some(),
                "engine {engine_id}: run_meta.paused_at must be persisted"
            );

            // Log must not grow while paused.
            let log_len_before = std::fs::read(&log_path).unwrap().len();
            std::thread::sleep(std::time::Duration::from_millis(250));
            let log_len_after = std::fs::read(&log_path).unwrap().len();
            assert_eq!(
                log_len_before, log_len_after,
                "engine {engine_id}: log must not grow while paused"
            );

            // Pause again is an idempotent no-op.
            engine.pause(&run, true).await.unwrap();

            // Slot is freed (max_parallel = 1).
            crate::core::commands::start::check_parallel_limit(&config)
                .expect("paused job must not hold a parallel slot");

            // max_runtime does not count while paused.
            assert!(!crate::core::job::max_runtime_kill_due(
                JobStatus::Paused,
                loaded.started_at,
                loaded.max_runtime,
                chrono::Utc::now() + chrono::Duration::hours(5),
            ));

            // Worker restart recovery skips paused jobs.
            let continued = crate::worker::recovery::continue_interrupted_jobs(&config);
            assert_eq!(
                continued, 0,
                "engine {engine_id}: recovery must skip paused job"
            );
            assert_eq!(
                crate::core::job::compute_status(&loaded, &state_root),
                JobStatus::Paused
            );

            // Messages sent while paused are queued in order.
            engine.send_message(&run, "first-held-msg").await.unwrap();
            engine.send_message(&run, "second-held-msg").await.unwrap();
            assert_eq!(queue::len(&run).unwrap(), 2);

            // Backdate paused_at by 100s to verify max_runtime excludes pause duration.
            {
                let db = crate::state::StateDb::open(&state_root).unwrap();
                let conn = db.connection().unwrap();
                let backdated = chrono::Utc::now().timestamp() - 100;
                conn.execute(
                    "UPDATE run_meta SET paused_at = ?1 WHERE run_id = ?2",
                    rusqlite::params![backdated, job_id],
                )
                .unwrap();
            }

            // Replace fake binary with one that captures argv and stdin and exits cleanly.
            let resume_script = format!(
                "#!/bin/sh\n{{ printf '%s\\n' \"$@\"; cat; }} > \"{0}.tmp\" && mv \"{0}.tmp\" \"{0}\"\necho '{{\"status\":\"SUCCESS\",\"response\":\"resumed\",\"conversation_id\":\"conv-{engine_id}\"}}'\nexit 0\n",
                capture_file.display()
            );
            std::fs::write(&fake_bin, resume_script).unwrap();
            let mut perms = std::fs::metadata(&fake_bin).unwrap().permissions();
            perms.set_mode(0o755);
            std::fs::set_permissions(&fake_bin, perms).unwrap();

            // Resume the job.
            engine.pause(&run, false).await.unwrap();

            // Queue must be drained exactly once.
            assert_eq!(
                queue::len(&run).unwrap(),
                0,
                "engine {engine_id}: queue must be drained on resume"
            );
            assert!(
                !crate::core::job::is_job_paused(&state_root, &job_id),
                "engine {engine_id}: run_meta.paused must be cleared on resume"
            );

            // started_at must have shifted forward by ~100s (so paused time is excluded).
            let resumed = crate::core::job::JobMetadata::load(&state_root, &job_id).unwrap();
            assert!(
                resumed.started_at.unwrap() > started_at + chrono::Duration::seconds(10),
                "engine {engine_id}: started_at must shift forward across pause duration"
            );

            // Wait briefly for the fake resume script to write argv.
            for _ in 0..30 {
                if capture_file.exists() {
                    break;
                }
                std::thread::sleep(std::time::Duration::from_millis(50));
            }
            if capture_file.exists() {
                let captured = std::fs::read_to_string(&capture_file).unwrap();
                let first_pos = captured.find("first-held-msg");
                let second_pos = captured.find("second-held-msg");
                assert!(
                    matches!((first_pos, second_pos), (Some(a), Some(b)) if a < b),
                    "engine {engine_id}: held messages must appear in order in resumed prompt, got: {captured}"
                );
            }
        }
    }

    #[test]
    fn kill_on_paused_job_marks_killed_and_clears_paused() {
        let tmp = tempfile::tempdir().unwrap();
        let state_root = tmp.path().to_path_buf();
        let work = state_root.join("work");
        std::fs::create_dir_all(&work).unwrap();
        crate::state::StateDb::open(&state_root).unwrap();

        let job = crate::core::job::JobMetadata {
            job_id: "kill-paused-job".to_string(),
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
            worktree_path: work,
            branch: "agent-run/kill-paused-job".to_string(),
            base_ref: "main".to_string(),
            conversation_id: None,
            retry_count: 0,
            pid: None,
            exit_code: None,
            status: Some(JobStatus::Running),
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
            finished_at: None,
            forked_from: None,
            continuation_count: 0,
        };
        job.insert_new(&state_root, None).unwrap();
        crate::core::job::set_job_paused(&state_root, "kill-paused-job", true).unwrap();
        assert_eq!(
            crate::core::job::compute_status(&job, &state_root),
            JobStatus::Paused
        );

        let config = crate::core::config::Config {
            state_root: state_root.clone(),
            ..Default::default()
        };
        let out = crate::core::commands::kill::run_exact(&config, "kill-paused-job").unwrap();
        assert_eq!(out.data["terminated"], true);
        let reloaded = crate::core::job::JobMetadata::load(&state_root, "kill-paused-job").unwrap();
        assert_eq!(
            crate::core::job::compute_status(&reloaded, &state_root),
            JobStatus::Killed
        );
        assert!(!crate::core::job::is_job_paused(
            &state_root,
            "kill-paused-job"
        ));
    }

    /// A compaction that arrives while a start/retry already holds the per-job
    /// marker must be refused with a conflict: exactly one program may write a
    /// conversation. This is the reverse ordering of the retry-during-
    /// compaction test on the command side.
    #[tokio::test]
    async fn compaction_during_a_starting_retry_is_refused() {
        let dir = tempfile::tempdir().unwrap();
        let calls: Arc<Mutex<Vec<String>>> = Arc::new(Mutex::new(Vec::new()));
        let inner = Arc::new(MockInner::new(
            "mock",
            &["compact"],
            &[],
            Arc::clone(&calls),
        ));
        let runs = Arc::new(EngineRunRegistry::default());
        let engine = EmulatingEngine::new_over_with(inner, Arc::clone(&runs));
        let mut run = Run::new("job-r", RunKind::Job, dir.path().join("w"));
        run.context_id = Some("ctx-r".to_string());
        run.engine = "mock".to_string();
        runs.register(run.clone());

        // A starting retry holds the marker as `Start`.
        crate::core::job::begin_conversation_write(
            "job-r",
            crate::core::job::ConversationWriter::Start,
        )
        .unwrap();

        let err = engine.compact(&run, None).await.unwrap_err();
        assert!(
            matches!(&err, EngineError::Conflict(msg) if msg.contains("job-r") && msg.contains("a start or retry")),
            "a compaction during a starting retry must be a conflict naming the holder, got {err:?}"
        );

        // Nothing was served or restarted.
        let recorded = calls.lock().unwrap().clone();
        assert!(
            recorded.is_empty(),
            "a refused compaction must not drive the engine: {recorded:?}"
        );

        crate::core::job::end_conversation_write("job-r");
    }
}
