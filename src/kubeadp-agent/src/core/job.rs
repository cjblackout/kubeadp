use anyhow::Result;
use chrono::{DateTime, Duration, Utc};
use rusqlite::{Connection, Row};
use std::collections::{HashMap, HashSet};
use std::fmt;
use std::fs;
use std::path::{Path, PathBuf};
use std::sync::{LazyLock, Mutex};

/// Status of a kubeadp-agent job.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Hash, serde::Serialize)]
#[serde(rename_all = "kebab-case")]
pub enum JobStatus {
    Running,
    /// Paused by the operator: the running turn was interrupted, the worktree
    /// and conversation are preserved, no parallel slot is held, and stall/max-runtime
    /// timers do not count until resumed.
    Paused,
    /// Waiting for its per-run credentials to be (re-)delivered after a worker
    /// restart: the job has not ended. Once the operator delivers the
    /// credentials it resumes in the same conversation and worktree, so the
    /// operator keeps the Job Running (like `paused`) instead of reading the
    /// dead process as a terminal end. Not terminal: it is an in-flight wait,
    /// and the bound is enforced by [`crate::core::run_creds::CREDS_AWAITING_TIMEOUT`].
    Waiting,
    Done,
    Failed,
    SelfTerminated,
    Killed,
    /// The process exited cleanly but antigravity never produced a structured
    /// SUCCESS result with non-empty response text.
    Incomplete,
    /// The log shows a quota/rate-limit exhaustion signal from the upstream
    /// model provider (classified instead of waiting for the print timeout).
    QuotaExhausted,
    /// The running turn was cut short by an interrupt (the engine emulation
    /// stopped the process): the worktree and conversation are preserved and
    /// the job keeps its slot until it is continued with a message or a
    /// retry. The attempt is over (the process is gone), so the status is
    /// terminal -- but it is not a finished job: the operator keeps the Job
    /// Running (unlike every other terminal status).
    Interrupted,
}

impl JobStatus {
    pub fn as_str(&self) -> &'static str {
        match self {
            JobStatus::Running => "running",
            JobStatus::Paused => "paused",
            JobStatus::Waiting => "waiting",
            JobStatus::Done => "done",
            JobStatus::Failed => "failed",
            JobStatus::SelfTerminated => "self-terminated",
            JobStatus::Killed => "killed",
            JobStatus::Incomplete => "incomplete",
            JobStatus::QuotaExhausted => "quota-exhausted",
            JobStatus::Interrupted => "interrupted",
        }
    }

    /// Parses a status string produced by `as_str`; returns `None` for unrecognized values.
    pub fn parse(s: &str) -> Option<Self> {
        match s {
            "running" => Some(JobStatus::Running),
            "paused" => Some(JobStatus::Paused),
            "waiting" => Some(JobStatus::Waiting),
            "done" => Some(JobStatus::Done),
            "failed" => Some(JobStatus::Failed),
            "self-terminated" => Some(JobStatus::SelfTerminated),
            "killed" => Some(JobStatus::Killed),
            "incomplete" => Some(JobStatus::Incomplete),
            "quota-exhausted" => Some(JobStatus::QuotaExhausted),
            "interrupted" => Some(JobStatus::Interrupted),
            _ => None,
        }
    }

    pub fn is_terminal(&self) -> bool {
        matches!(
            self,
            JobStatus::Done
                | JobStatus::Failed
                | JobStatus::SelfTerminated
                | JobStatus::Killed
                | JobStatus::Incomplete
                | JobStatus::QuotaExhausted
                | JobStatus::Interrupted
        )
    }

    /// The valid status names, in enum order, for error messages.
    pub const ALL_NAMES: [&'static str; 10] = [
        "running",
        "paused",
        "waiting",
        "done",
        "failed",
        "self-terminated",
        "killed",
        "incomplete",
        "quota-exhausted",
        "interrupted",
    ];
}

impl fmt::Display for JobStatus {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        write!(f, "{}", self.as_str())
    }
}

/// Job ids whose `start` is actively in flight in this process (row claimed,
/// engine process not yet confirmed running). A claimed row has no pid yet, so
/// without this the row is indistinguishable from a phantom left behind by a
/// crashed or failed start: the registry is what `compute_status` checks before
/// it decides an old pidless `running` row is a dead orphan to end as `failed`.
///
/// A claim is registered before the row is written and unregistered once the
/// launch is confirmed (pid recorded) or on any error path that rolls the claim
/// back, so an entry here always means a start is genuinely still progressing.
static ACTIVE_STARTS: LazyLock<Mutex<HashSet<String>>> =
    LazyLock::new(|| Mutex::new(HashSet::new()));

/// Marks `job_id` as having a start in progress in this process.
pub fn register_active_start(job_id: &str) {
    if let Ok(mut set) = ACTIVE_STARTS.lock() {
        set.insert(job_id.to_string());
    }
}

/// Clears the in-progress mark for `job_id`. Safe to call more than once.
pub fn unregister_active_start(job_id: &str) {
    if let Ok(mut set) = ACTIVE_STARTS.lock() {
        set.remove(job_id);
    }
}

/// Whether a start for `job_id` is currently in flight in this process.
pub fn is_active_start(job_id: &str) -> bool {
    ACTIVE_STARTS
        .lock()
        .map(|set| set.contains(job_id))
        .unwrap_or(false)
}

/// The kind of program that is currently (re)writing a job's conversation in
/// this process. Exactly one of these may hold a job at a time: either the
/// job's own program (started or retried) or a compaction serve that rewrites
/// the ended conversation. The marker lives here in the core, consulted by
/// start/retry and by every engine's compaction path, so two programs never
/// write the same conversation concurrently no matter which engine produced it.
#[derive(Clone, Copy, PartialEq, Eq, Debug)]
pub enum ConversationWriter {
    /// A `start`/`retry` that launched (or is launching) the job's program.
    Start,
    /// A compaction serve that is rewriting the ended job's conversation.
    Compact,
}

impl ConversationWriter {
    /// A short label used in conflict messages to say who already holds the job.
    pub fn label(&self) -> &'static str {
        match self {
            ConversationWriter::Start => "a start or retry",
            ConversationWriter::Compact => "a compaction",
        }
    }
}

/// Jobs whose conversation is currently being written in this process and by
/// which kind of program. Keyed by job id. Held for the whole duration of the
/// write (a launched program, or a compaction serve), so a concurrent writer
/// of the same conversation is refused with a conflict instead of letting two
/// programs append to one conversation.
static CONVERSATION_WRITERS: LazyLock<Mutex<HashMap<String, ConversationWriter>>> =
    LazyLock::new(|| Mutex::new(HashMap::new()));

/// Tries to mark `job_id` as currently being written by `writer`.
///
/// Returns `Ok(())` when the job was free and this call holds it now. Returns
/// `Err(existing)` when another writer already holds the job; the caller turns
/// that into a conflict that names the holder.
pub fn begin_conversation_write(
    job_id: &str,
    writer: ConversationWriter,
) -> Result<(), ConversationWriter> {
    let mut map = CONVERSATION_WRITERS
        .lock()
        .unwrap_or_else(|e| e.into_inner());
    if let Some(existing) = map.get(job_id).copied() {
        return Err(existing);
    }
    map.insert(job_id.to_string(), writer);
    Ok(())
}

/// Releases the write mark for `job_id`. Safe to call more than once.
pub fn end_conversation_write(job_id: &str) {
    CONVERSATION_WRITERS
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .remove(job_id);
}

/// Whether a program of this process writes the conversation of `job_id` now.
pub fn is_conversation_written(job_id: &str) -> bool {
    CONVERSATION_WRITERS
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .contains_key(job_id)
}

/// RAII guard that holds the per-job conversation-write mark for as long as it
/// lives and releases it on drop, so a start/retry (or a compaction) holds the
/// marker for its whole duration -- including on every early-return error path
/// -- and a concurrent writer of the same conversation is refused. The owner
/// decides, via the error, what conflict text to surface.
pub struct ConversationWriterGuard {
    job_id: String,
}

impl ConversationWriterGuard {
    /// Tries to mark `job_id` as being written by `writer`. Returns the guard
    /// on success, or `Err(existing)` when another writer already holds the job.
    pub fn begin(job_id: &str, writer: ConversationWriter) -> Result<Self, ConversationWriter> {
        begin_conversation_write(job_id, writer)?;
        Ok(Self {
            job_id: job_id.to_string(),
        })
    }
}

impl Drop for ConversationWriterGuard {
    fn drop(&mut self) {
        end_conversation_write(&self.job_id);
    }
}

/// Jobs this process is ending because it shuts down itself.
static INTERRUPTED_BY_SHUTDOWN: LazyLock<Mutex<HashSet<String>>> =
    LazyLock::new(|| Mutex::new(HashSet::new()));

/// Starts the log line that says why an attempt was not started: after a
/// restart of the worker, or because the compaction before it failed.
pub const RECOVERY_LINE_PREFIX: &str = "[recovery] ";

/// Why the last attempt in `log` was not started, when the agent noted that.
pub fn not_started_reason(log: &str) -> Option<&str> {
    last_attempt_log(log)
        .lines()
        .rev()
        .find_map(|line| {
            // The log line may start with the time in brackets.
            let (time, reason) = line.split_once(RECOVERY_LINE_PREFIX)?;
            (time.is_empty() || (time.starts_with('[') && time.ends_with("] "))).then_some(reason)
        })
        .map(str::trim)
}

/// Marks a job as ended by the shutdown of the worker. Its failure is then not
/// stored: the row stays `running`, which is what makes the next worker start
/// continue it.
pub fn mark_interrupted_by_shutdown(job_id: &str) {
    if let Ok(mut set) = INTERRUPTED_BY_SHUTDOWN.lock() {
        set.insert(job_id.to_string());
    }
}

fn interrupted_by_shutdown(job_id: &str) -> bool {
    INTERRUPTED_BY_SHUTDOWN
        .lock()
        .map(|set| set.contains(job_id))
        .unwrap_or(false)
}

/// Whether an ending can be the effect of a worker restart: not a success, an
/// explicit kill or an exhausted quota.
pub fn is_restart_interrupt(status: JobStatus) -> bool {
    matches!(
        status,
        JobStatus::SelfTerminated | JobStatus::Failed | JobStatus::Incomplete
    )
}

/// Maximum number of times a job is automatically continued (same conversation,
/// same worktree) after a worker restart interrupted it while running. A job
/// whose process died with the worker is resumed up to this many times; once
/// the bound is reached it is left terminal with a clear reason instead of
/// being continued again.
pub const MAX_RESTART_CONTINUATIONS: u32 = 3;

/// Metadata for a single kubeadp-agent job, stored as one row in the `jobs` table
/// of `<state_root>/state.sqlite`.
#[derive(Debug, Clone, PartialEq, Eq, serde::Serialize)]
pub struct JobMetadata {
    pub job_id: String,
    pub project: String,
    pub prompt: String,
    pub resolved_prompt: String,
    pub model: Option<String>,
    pub effort: Option<String>,
    pub sandbox: bool,
    pub mode: String,
    pub add_dirs: Vec<PathBuf>,
    pub print_timeout: Option<String>,
    pub created_at: DateTime<Utc>,
    pub worktree_path: PathBuf,
    pub branch: String,
    pub base_ref: String,
    pub conversation_id: Option<String>,
    pub retry_count: u32,
    pub pid: Option<u32>,
    pub exit_code: Option<i32>,
    pub status: Option<JobStatus>,
    pub hindsight: Option<bool>,
    pub auto_recall: Option<bool>,
    pub auto_retain: Option<bool>,
    #[serde(default)]
    pub hindsight_turn_sync: Option<bool>,
    #[serde(default)]
    pub compact_before_retry: Option<bool>,
    pub retry_prompt: Option<String>,
    /// Started with `--plan`: a read-only investigation where the agent must
    /// not modify files. Jobs are never removed by `result`; they are
    /// reclaimed only by an explicit `kubeadp-cli job clean <id>` or
    /// `kubeadp-cli agent gc <agent>`.
    pub read_only: bool,
    /// The worktree was supplied externally via `--from-worktree`: cleanup
    /// must not remove the worktree or its pre-existing branch.
    pub external_worktree: bool,
    /// The process start time (in clock ticks since boot, from /proc/<pid>/stat)
    /// captured at the exact moment the process was spawned. Used to verify process
    /// identity before sending signals, guarding against PID reuse.
    pub pid_start_time: Option<u64>,
    /// Resolved Hindsight memory bank for this job. Persisted so retry, review,
    /// and auto-retain always retain into the same bank.
    pub hindsight_bank: Option<String>,
    /// Per-job proxy override (`<url>` or `"none"` to disable).
    ///
    /// Serialized in REDACTED form in every JSON output (credentials are
    /// stripped by [`crate::core::proxy::redact_proxy_url`]) so a URL such as
    /// `http://user:secret@host:8080` never reaches `status --json`,
    /// `list --json`, or an API response. The raw value stays in the state
    /// DB, where retry/re-execution needs it.
    #[serde(serialize_with = "serialize_proxy_redacted")]
    pub proxy: Option<String>,
    /// Opt-in maximum wall-clock runtime for this job (same duration syntax
    /// as `wait --timeout`), persisted so enforcement survives a server
    /// restart. `None` = unbounded (no default limit exists).
    pub max_runtime: Option<Duration>,
    /// Wall-clock time this attempt started, reset by `retry`. The start
    /// anchor for `max_runtime` enforcement; the `created_at` clock is
    /// shared by other consumers (gc age, status Elapsed) and must not
    /// change meaning.
    pub started_at: Option<DateTime<Utc>>,
    /// Explicit Hindsight recall query for this job (trimmed). Replaces the
    /// prompt as the recall query and is persisted so `retry` reuses it.
    pub hindsight_query: Option<String>,
    /// Sandbox attribution ({backend, runtime, policy_path}) recorded at every
    /// launch -- start and each retry, which goes through the same
    /// `build_command` path. `None` only for rows never launched (or written
    /// before the field existed). Serialized in every JSON output so status
    /// and info can print it.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub sandbox_info: Option<crate::sandbox::SandboxInfo>,
    /// The engine this job runs on (`"antigravity"`, `"claude-code"`, ...). `None` for
    /// rows created before engine selection existed (they are antigravity jobs by
    /// definition). Resolved from request > config > role default at start
    /// (E1 §3.1), persisted so status/retry/kill re-derive the right
    /// driver after a server restart (E5).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub engine: Option<String>,
    /// Wall-clock time the job first reached a terminal state (`done`,
    /// `error`, `killed`, ...), set on the non-terminal -> terminal
    /// transition and persisted so it survives server restarts and is the
    /// operator's `status.worker.finishedAt` source. `None` for a job that
    /// has not reached a terminal state yet, and for rows written before
    /// this column existed (treated as "unknown", never fabricated).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub finished_at: Option<DateTime<Utc>>,
    /// The job id this row was forked from. `Some` only for fork job records:
    /// a finished, idle copy of the source worktree with its own worktree and
    /// branch, no conversation of its own. A follow-up retry on a fork starts
    /// a fresh conversation whose first prompt is the compact summary of the
    /// source job (SPEC 3.6). `None` for every non-fork job.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub forked_from: Option<String>,
    /// How many times this job has been automatically continued after a
    /// worker restart interrupted it (shutdown or crash). `0` for a job never
    /// interrupted mid-run, and for rows written before the column existed.
    /// Bounded at [`crate::core::job::MAX_RESTART_CONTINUATIONS`]; a job that
    /// reaches the bound is left terminal with a clear reason instead of being
    /// continued again.
    #[serde(default)]
    pub continuation_count: u32,
    /// The recorded cause of this job's non-done terminal outcome, one line,
    /// redacted, at most 500 characters: the engine's error text (opencode
    /// `type:"error"` event, claude error `result`, antigravity failing
    /// result), `exit code N: last line` for plain process failures, or the
    /// kill reason for stopped/timed-out jobs (`stopped by user`, `timed out
    /// (max runtime reached)`). `None` for running/done jobs and rows written
    /// before the column existed. Carried in the worker job JSON as `reason`
    /// and surfaced in the Job CR's terminal condition message.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub reason: Option<String>,
}

/// Serde hook for [`JobMetadata::proxy`]: every JSON rendering carries the
/// redacted URL (see [`crate::core::proxy::redact_proxy_url`]) instead of the raw
/// stored value. Affects serialization only; the DB write/read paths are
/// plain field access and always keep the raw URL.
fn serialize_proxy_redacted<S: serde::Serializer>(
    proxy: &Option<String>,
    ser: S,
) -> std::result::Result<S::Ok, S::Error> {
    let redacted: Option<String> = proxy.as_deref().map(crate::core::proxy::redact_proxy_url);
    serde::Serialize::serialize(&redacted, ser)
}

/// Returns the path of the state database: `<state_root>/state.sqlite`.
pub fn state_db_path(state_root: &Path) -> PathBuf {
    state_root.join("state.sqlite")
}

/// Opens the state database, creating the parent directory, the database file,
/// and the schema (via the numbered migrations in
/// [`crate::core::migrations`], applied exactly once per database) if they do
/// not exist yet.
///
/// WAL journal mode is enabled so multiple concurrent `kubeadp-agent` processes
/// (e.g. a running internal runner plus status/tail/kill commands) can safely
/// share the database with SQLite's own locking.
pub fn open_state_db(state_root: &Path) -> Result<Connection> {
    let db = crate::state::StateDb::open(state_root)?;
    db.connection()
}

/// Returns a remediation hint when `err` wraps a `PermissionDenied` I/O error.
pub fn permission_denied_hint(err: &anyhow::Error, path: &Path) -> Option<String> {
    let is_perm_denied = err.chain().any(|cause| {
        cause
            .downcast_ref::<std::io::Error>()
            .is_some_and(|io_err| io_err.kind() == std::io::ErrorKind::PermissionDenied)
    });
    if is_perm_denied {
        Some(format!(
            "{} must be writable by the agent user (uid 1000): set `podSecurityContext.fsGroup` on the Agent or fix the volume ownership",
            path.display()
        ))
    } else {
        None
    }
}

pub fn ensure_state_store(state_root: &Path) -> Result<()> {
    fs::create_dir_all(state_root).map_err(|e| {
        let err = anyhow::Error::new(e).context(format!(
            "Failed to create state directory {}",
            state_root.display()
        ));
        match permission_denied_hint(&err, state_root) {
            Some(hint) => err.context(hint),
            None => err,
        }
    })?;
    let log_dir = JobMetadata::log_dir(state_root);
    fs::create_dir_all(&log_dir).map_err(|e| {
        let err = anyhow::Error::new(e).context(format!(
            "Failed to create log directory {}",
            log_dir.display()
        ));
        match permission_denied_hint(&err, &log_dir) {
            Some(hint) => err.context(hint),
            None => err,
        }
    })?;
    let _conn = open_state_db(state_root)?;
    Ok(())
}

/// Maps one database row to a `JobMetadata` value. Column order must match the
/// SELECT list in `JobMetadata::load`.
pub(crate) fn row_to_job(row: &Row<'_>) -> rusqlite::Result<JobMetadata> {
    let add_dirs_json: String = row.get(8)?;
    let created_at_ns: i64 = row.get(10)?;
    let status: Option<String> = row.get(18)?;
    Ok(JobMetadata {
        job_id: row.get(0)?,
        project: row.get(1)?,
        prompt: row.get(2)?,
        resolved_prompt: row.get(3)?,
        model: row.get(4)?,
        effort: row.get(5)?,
        sandbox: row.get::<_, i64>(6)? != 0,
        mode: row.get(7)?,
        add_dirs: serde_json::from_str(&add_dirs_json).map_err(|e| {
            rusqlite::Error::FromSqlConversionFailure(8, rusqlite::types::Type::Text, Box::new(e))
        })?,
        print_timeout: row.get(9)?,
        created_at: DateTime::from_timestamp_nanos(created_at_ns),
        worktree_path: PathBuf::from(row.get::<_, String>(11)?),
        branch: row.get(12)?,
        base_ref: row.get(13)?,
        conversation_id: row.get(14)?,
        retry_count: row.get(15)?,
        pid: row.get(16)?,
        exit_code: row.get(17)?,
        status: status.and_then(|s| JobStatus::parse(&s)),
        hindsight: row.get::<_, Option<i64>>(19)?.map(|b| b != 0),
        auto_recall: row.get::<_, Option<i64>>(20)?.map(|b| b != 0),
        auto_retain: row.get::<_, Option<i64>>(21)?.map(|b| b != 0),
        retry_prompt: row.get(22)?,
        read_only: row.get::<_, i64>(23)? != 0,
        external_worktree: row.get::<_, i64>(24)? != 0,
        pid_start_time: row.get::<_, Option<i64>>(25)?.map(|v| v as u64),
        hindsight_bank: row.get(26)?,
        proxy: row.get(27)?,
        max_runtime: row.get::<_, Option<i64>>(28)?.map(Duration::nanoseconds),
        started_at: row.get::<_, Option<i64>>(29)?.and_then(|v: i64| {
            DateTime::from_timestamp(
                v.div_euclid(1_000_000_000),
                (v.rem_euclid(1_000_000_000)) as u32,
            )
        }),
        hindsight_query: row.get(30)?,
        hindsight_turn_sync: None,
        sandbox_info: row
            .get::<_, Option<String>>(31)?
            .and_then(|s| serde_json::from_str::<crate::sandbox::SandboxInfo>(&s).ok()),
        engine: row.get(32)?,
        finished_at: row.get::<_, Option<i64>>(33)?.and_then(|v: i64| {
            DateTime::from_timestamp(
                v.div_euclid(1_000_000_000),
                (v.rem_euclid(1_000_000_000)) as u32,
            )
        }),
        forked_from: row.get(34)?,
        continuation_count: row.get::<_, u32>(35)?,
        compact_before_retry: row.get::<_, Option<i64>>(36)?.map(|b| b != 0),
        reason: row.get(37)?,
    })
}

/// Escapes SQLite LIKE special characters (`%`, `_`, and `\`) using `\` as the escape character.
pub fn escape_like(s: &str) -> String {
    let mut out = String::with_capacity(s.len());
    for c in s.chars() {
        if c == '%' || c == '_' || c == '\\' {
            out.push('\\');
        }
        out.push(c);
    }
    out
}

impl JobMetadata {
    pub fn log_dir(state_root: &Path) -> PathBuf {
        state_root.join("logs")
    }

    pub fn log_path(state_root: &Path, job_id: &str) -> PathBuf {
        Self::log_dir(state_root).join(format!("{}.log", job_id))
    }

    pub fn save(&self, state_root: &Path) -> Result<()> {
        let db = crate::state::StateDb::open(state_root)?;
        db.jobs().save(self)
    }

    /// Inserts a new job row. When `idempotency_key` is `Some` it is written in
    /// the same INSERT, so the row and its key are created atomically. Fails if
    /// the job id already exists or the key is already claimed by another row.
    pub fn insert_new(&self, state_root: &Path, idempotency_key: Option<&str>) -> Result<()> {
        let db = crate::state::StateDb::open(state_root)?;
        db.jobs().insert_new(self, idempotency_key)
    }

    pub fn load(state_root: &Path, job_id: &str) -> Result<Self> {
        let db = crate::state::StateDb::open(state_root)?;
        db.jobs().load(job_id)
    }

    pub fn resolve(state_root: &Path, job_id: &str) -> Result<Self> {
        let db = crate::state::StateDb::open(state_root)?;
        db.jobs().resolve(job_id)
    }

    pub fn delete(state_root: &Path, job_id: &str) -> Result<()> {
        let db = crate::state::StateDb::open(state_root)?;
        db.jobs().delete(job_id)?;
        // The job's entry leaves the per-job commit cache with the job.
        crate::core::git::evict_worktree_commits(job_id);
        Ok(())
    }
}

/// Persists the sandbox attribution of the current launch attempt onto a job
/// row without touching any other column. Called by the runner after every
/// `build_command` (a retry goes through the same path), so status/info can
/// print the active backend/runtime/policy file.
pub fn set_job_sandbox(
    state_root: &Path,
    job_id: &str,
    sandbox: &crate::sandbox::SandboxInfo,
) -> Result<()> {
    let db = crate::state::StateDb::open(state_root)?;
    db.jobs().set_job_sandbox(job_id, sandbox)
}

/// Returns whether `run_meta.paused` is set for `job_id` in the state database.
pub fn is_job_paused(state_root: &Path, job_id: &str) -> bool {
    let Ok(conn) = open_state_db(state_root) else {
        return false;
    };
    conn.query_row(
        "SELECT paused FROM run_meta WHERE run_id = ?1",
        rusqlite::params![job_id],
        |row| row.get::<_, i64>(0),
    )
    .map(|p| p != 0)
    .unwrap_or(false)
}

/// Returns the epoch-second timestamp at which `job_id` was paused, if paused.
pub fn job_paused_at(state_root: &Path, job_id: &str) -> Option<i64> {
    let Ok(conn) = open_state_db(state_root) else {
        return None;
    };
    conn.query_row(
        "SELECT paused_at FROM run_meta WHERE run_id = ?1 AND paused != 0",
        rusqlite::params![job_id],
        |row| row.get::<_, Option<i64>>(0),
    )
    .ok()
    .flatten()
}

/// Persists the `paused` flag (and `paused_at` timestamp when pausing) in `run_meta`.
pub fn set_job_paused(state_root: &Path, job_id: &str, paused: bool) -> Result<()> {
    let db = crate::state::StateDb::open(state_root)?;
    db.runs_meta()
        .set_paused(job_id, crate::engine::run::RunKind::Job, paused)
}

/// Atomically writes a job's final status, exit code, and conversation ID,
/// but only if the row's stored status is not already `killed`.
///
/// This exists for the background runner's final-status save, which races
/// `kubeadp-cli job stop` (a separate process) writing `status = 'killed'` to the
/// same row while the runner is still handling the child's exit. An
/// unconditional save there could land after kill's write and clobber
/// `killed` with a status computed from the raw SIGKILL exit code. The
/// single-row conditional UPDATE makes the check-and-write atomic: if
/// `killed` is already in the database, the update matches no row.
///
/// `expected_retry_count` guards a second race: `kubeadp-cli job retry` reuses the
/// same job row, bumps `retry_count` and sets `status = 'running'`, while the
/// PREVIOUS attempt's monitor thread may still be finalising (reaping the
/// killed child, reading its log). Its late write would find `status !=
/// 'killed'` and clobber the retried attempt's `running` with the old
/// attempt's failure. When `Some(n)` is given, the update only applies to a
/// row whose `retry_count` is still `n` (the attempt the caller belongs to);
/// a superseded attempt's write is a no-op. `None` keeps the unguarded
/// behaviour.
///
/// Returns `true` if the row was updated, `false` if it was skipped because
/// it already carries `killed` or belongs to a newer retry.
pub fn save_final_status_unless_killed(
    state_root: &Path,
    job_id: &str,
    status: JobStatus,
    exit_code: Option<i32>,
    conversation_id: Option<&str>,
    expected_retry_count: Option<u32>,
) -> Result<bool> {
    let db = crate::state::StateDb::open(state_root)?;
    if (is_restart_interrupt(status) && interrupted_by_shutdown(job_id))
        || (status != JobStatus::Killed && is_job_paused(state_root, job_id))
    {
        if let Some(conversation_id) = conversation_id {
            db.jobs().restore_conversation_id(job_id, conversation_id)?;
        }
        return Ok(false);
    }
    db.jobs().save_final_status_unless_killed(
        job_id,
        status,
        exit_code,
        conversation_id,
        expected_retry_count,
    )
}

/// Atomically marks a job row as killed: a targeted UPDATE of `status` and
/// `exit_code` only, guarded by the expected `retry_count` AND by the row
/// still being in the state a kill was aimed at.
///
/// The old `kill::run` flow loaded the row, set
/// `status = Some(Killed)` / `exit_code = Some(137)` in memory and saved the
/// whole row back. That full-row write raced the background runner's own
/// save, which records the job's `conversation_id` at (almost) the same
/// moment: a stale snapshot re-saved after the runner's write silently
/// clobbered it. Updating only `status`/`exit_code` cannot touch any other
/// column. The `retry_count` guard mirrors
/// `save_final_status_unless_killed`: a job that has moved on to a newer
/// attempt is not rewritten by a delayed kill.
///
/// The status/exit_code guard closes the same class of race on the terminal
/// end: between deciding to terminate a job and actually writing the killed
/// state, the job may have FINISHED on its own (the runner recorded its
/// terminal status plus the real exit code, and the process exited, so a
/// "terminate" call found the PID already gone and succeeded). Writing
/// `killed`/137 over that final state would report a completed job as
/// killed and fabricate an exit code the process never had. So the row is
/// marked killed unless the job finished SUCCESSFULLY on its own, the one
/// outcome a kill must never overwrite: a row whose stored status says
/// `done` (finished on its own) or `killed` (already marked) is untouched,
/// as is any row the runner finalised with a clean `exit_code` of 0.
///
/// Every other recorded state is a kill target, even one that already
/// carries an exit code: after WE send SIGTERM the process exits on its own
/// and the runner/reaper may record its signal-derived exit code (143) --
/// and occasionally a terminal status -- BEFORE this UPDATE runs. Such a row
/// is ours to take: the `killed`/137 state is what the job actually is, the
/// SIGTERM we sent is exactly how it exited.
///
/// The caller is expected to pair this with a termination path that reports
/// whether IT killed the process or found it already gone
/// (`crate::core::commands::kill::terminate_process`) and with a post-termination
/// re-read of the row; this guard is the last line of defense that holds
/// even if both callers race.
///
/// Returns `true` if the row was marked killed, `false` if it belongs to a
/// different retry attempt, is gone, or finished successfully on its own
/// (status `done`/`killed` or a recorded exit code of 0). The `reason` is the
/// cause of the kill (`stopped by user`, `timed out (max runtime reached)`),
/// persisted on the row so the job's terminal state says why it ended.
pub fn mark_job_killed(
    state_root: &Path,
    job_id: &str,
    expected_retry_count: u32,
    reason: Option<&str>,
) -> Result<bool> {
    let db = crate::state::StateDb::open(state_root)?;
    let marked = db
        .jobs()
        .mark_job_killed(job_id, expected_retry_count, reason)?;
    if marked {
        let _ = db
            .runs_meta()
            .set_paused(job_id, crate::engine::run::RunKind::Job, false);
    }
    Ok(marked)
}

/// Records the cause of a job's terminal outcome on its row unless the row
/// already carries one (the kill paths write the kill reason; the first
/// recorder of a failed outcome wins). A no-op when the row is gone or a newer
/// attempt owns it.
pub fn record_job_reason(
    state_root: &Path,
    job_id: &str,
    expected_retry_count: u32,
    reason: &str,
) -> Result<()> {
    let db = crate::state::StateDb::open(state_root)?;
    db.jobs()
        .set_job_reason_if_unset(job_id, expected_retry_count, reason)?;
    Ok(())
}

/// Records a recovered `conversation_id` on a job row that has none.
///
/// Mirrors `mark_job_killed`: a single targeted UPDATE instead of a full-row
/// save. A full-row save of the in-memory snapshot could clobber columns
/// written concurrently (the job monitor records PID/exit code at the same
/// moment recovery runs, and `claim_retry_attempt` bumps `retry_count`),
/// while this touches exactly one column. The `IS NULL` guard makes the
/// write a no-op if a conversation ID was captured in the meantime (e.g.
/// the runner extracted one from the log right before this call) -- a
/// real captured ID must never be overwritten by a recovered one.
///
/// Returns `true` if the ID was stored, `false` if the row already had one
/// (or is gone).
pub fn restore_conversation_id(
    state_root: &Path,
    job_id: &str,
    conversation_id: &str,
) -> Result<bool> {
    let db = crate::state::StateDb::open(state_root)?;
    db.jobs().restore_conversation_id(job_id, conversation_id)
}

/// The branches of jobs, `job/<id>`. A job of an earlier release keeps the
/// branch of its record, so the branch is read from there and never built anew.
pub const JOB_BRANCH_PREFIX: &str = "job/";

/// The branch of a new job.
pub fn job_branch(job_id: &str) -> String {
    format!("{JOB_BRANCH_PREFIX}{job_id}")
}

/// A new id for a job or a session: 12 lowercase hexadecimal characters (48
/// random bits). It names the folder and the branch of the run. The record of a
/// run has it as its key, so a duplicate would be refused, never overwritten.
pub fn generate_run_id() -> String {
    let bytes: [u8; 6] = rand::random();
    bytes.iter().map(|b| format!("{b:02x}")).collect()
}

/// Whether `name` has the shape of a run id: 12 lowercase hexadecimal
/// characters, or the 8 of earlier releases.
pub fn looks_like_run_id(name: &str) -> bool {
    matches!(name.len(), 8 | 12)
        && name
            .bytes()
            .all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b))
}

/// Checks whether an OS process ID is currently alive on Linux via `/proc/<pid>`.
pub fn is_pid_alive(pid: u32) -> bool {
    let proc_path = PathBuf::from(format!("/proc/{}", pid));
    if !proc_path.exists() {
        return false;
    }

    // Check status file to avoid counting zombie processes as running
    let status_path = proc_path.join("status");
    if let Ok(content) = fs::read_to_string(status_path) {
        for line in content.lines() {
            if line.starts_with("State:") {
                // 'Z (zombie)' means process terminated and is awaiting reap
                if line.contains('Z') {
                    return false;
                }
                break;
            }
        }
    }

    true
}

/// Extracts the start time (field 22, in clock ticks since system boot) from `/proc/<pid>/stat`.
///
/// In Linux procfs, `/proc/<pid>/stat` contains space-separated fields where field 2 is the process comm
/// in parentheses (which may itself contain spaces or closing parentheses). To parse robustly, locate the
/// last ')' and tokenize the remainder: field 3 (state) is index 0, so field 22 (starttime) is index 19.
pub fn get_process_start_time(pid: u32) -> Option<u64> {
    let stat = fs::read_to_string(format!("/proc/{}/stat", pid)).ok()?;
    let rparen = stat.rfind(')')?;
    let rest = stat[rparen + 1..].trim_start();
    let fields: Vec<&str> = rest.split_whitespace().collect();
    if fields.len() > 19 {
        fields[19].parse::<u64>().ok()
    } else {
        None
    }
}

/// Conservative process-identity check for rows that have NO recorded
/// `pid_start_time` (rows written before that column existed): the PID is
/// only accepted as the job's own if its `/proc/<pid>/cmdline` still looks
/// like a job process (the `antigravity`/`claude` engine, the always-on
/// `sandbox-exec` wrapper they run under, the engine itself, or a test
/// runner process such as `sleep`).
///
/// Rows without a start time must not pass the identity check
/// unconditionally: a reused PID would make a dead job look `Running`
/// (inflating the max-parallel count) or let a kill target an unrelated
/// process.
pub(crate) fn is_job_process_cmdline(pid: u32) -> bool {
    let bytes = match fs::read(format!("/proc/{}/cmdline", pid)) {
        Ok(b) if !b.is_empty() => b,
        _ => return false,
    };
    const EXPECTED: &[&str] = &[
        "antigravity",
        "claude-code",
        "sandbox-exec",
        "agent-run",
        "kubeadp-agent",
        "kubeadp_agent",
        "agent_core",
        "sleep",
    ];
    crate::core::commands::kill::cmdline_matches_expected_targets(&bytes, EXPECTED)
}

/// Returns `true` when `meta` has a tracked PID whose waiter in this process
/// has not yet recorded `exit_code`.
pub fn is_exit_pending_in_waiter(meta: &JobMetadata) -> bool {
    meta.pid.is_some_and(|pid| {
        meta.exit_code.is_none()
            && meta.status == Some(JobStatus::Running)
            && crate::core::reaper::is_tracked(pid)
    })
}

/// The stored record of a job whose process ended after `meta` was read, or
/// `None` when `meta` is still the latest state.
fn record_saved_since(meta: &JobMetadata, state_root: &Path) -> Option<JobMetadata> {
    if meta.pid.is_none()
        || meta.exit_code.is_some()
        || meta.status.is_some_and(|s| s.is_terminal())
    {
        return None;
    }
    JobMetadata::load(state_root, &meta.job_id)
        .ok()
        .filter(|stored| {
            stored.exit_code.is_some()
                || stored.status.is_some_and(|s| s.is_terminal())
                || stored.retry_count != meta.retry_count
        })
}

/// Computes the live job status.
///
/// Precedence:
/// 1. If PID is recorded and alive in `/proc/<pid>`, status is `JobStatus::Running`.
/// 2. If the job was explicitly marked as `JobStatus::Killed`, status is `JobStatus::Killed`.
///    (2c) If `is_exit_pending_in_waiter(meta)` holds (PID is tracked by a waiter in this
///    process and `exit_code` is not yet recorded), status stays `JobStatus::Running`.
/// 3. Otherwise (PID dead or unrecorded), the status is derived from the
///    recorded exit code and the captured log (`determine_status_from_signals`):
///    - A structured SUCCESS with non-empty response text is the only thing
///      that counts as `JobStatus::Done`; it wins over any other signal,
///      except a background-task cutoff in the log (bullet below).
///    - A quota/rate-limit exhaustion signal anywhere in the log
///      (`JobStatus::QuotaExhausted`) beats all remaining signals, so a quota
///      job is classified immediately instead of waiting for the print timeout.
///    - A background-task cutoff signal in the log forces `JobStatus::Incomplete`
///      instead of `JobStatus::Done`: antigravity cut the turn off with pending
///      background work, so the response is a "will wait" promise, not a
///      final answer. A quota signal present alongside it still wins.
///    - Exit code 0 with no complete SUCCESS (empty response or no structured
///      output at all) is `JobStatus::Incomplete`.
///    - Non-zero exit (137/143 without a structured error) is
///      `JobStatus::SelfTerminated`; other non-zero exits `JobStatus::Failed`.
///    - No exit code recorded: structured error is `JobStatus::Failed`,
///      anything else `JobStatus::SelfTerminated`.
pub fn compute_status(meta: &JobMetadata, state_root: &Path) -> JobStatus {
    // 1. Check if PID is actively running and matches recorded start time.
    //    When no start time was recorded for the row, fall back to a
    //    conservative cmdline check instead of trusting the PID blindly:
    //    a recycled PID must not make a dead job report as Running.
    if let Some(pid) = meta.pid {
        if is_pid_alive(pid) {
            let is_same = match meta.pid_start_time {
                Some(stored) => get_process_start_time(pid) == Some(stored),
                None => is_job_process_cmdline(pid),
            };
            if is_same {
                return JobStatus::Running;
            }
        }
    }

    // 2. If the job was explicitly marked as killed, retain that distinct status
    if meta.status == Some(JobStatus::Killed) {
        return JobStatus::Killed;
    }

    // 2a-paused. If the job is paused in `run_meta` and not stored as terminal,
    //            report `Paused` (survives worker restarts, releases the slot,
    //            and pauses stall/max-runtime timers).
    if !meta.status.is_some_and(|s| s.is_terminal()) && is_job_paused(state_root, &meta.job_id) {
        return JobStatus::Paused;
    }

    // 2a. A fork job record is a finished, idle copy of the source worktree:
    //     it has no engine log of its own (an empty log with exit 0 would
    //     classify Incomplete, which wrongly lets a bare retry re-run it).
    //     Until its first retry it is simply `done` -- a finished, idle job
    //     that takes no parallel slot and is refused for a bare retry exactly
    //     like any other done job (SPEC 3.6). Once retried (retry_count > 0)
    //     it classifies from its own log like any job.
    if meta.forked_from.is_some() && meta.retry_count == 0 && meta.pid.is_none() {
        return JobStatus::Done;
    }

    // 2b. A freshly created (or freshly re-claimed) job has no pid yet -- the
    //     monitor writes it only after the process actually starts. During
    //     that gap the row would otherwise classify from the empty log /
    //     missing exit code and look terminal (SelfTerminated), which makes
    //     `wait` exit early and lets `gc` prune the starting job. New rows
    //     only (created < 2 min ago): an OLD pidless 'running' row is an
    //     orphan of a dead server and must still classify from the log so
    //     `retry` can resume it (and so gc can consider it).
    //
    //     A start that is genuinely still in flight in THIS process (registered
    //     in `ACTIVE_STARTS` by the atomic claim) is protected past the 2-minute
    //     window as well: a slow first clone can legitimately take longer than
    //     that, and the pid is only recorded once the engine has actually
    //     spawned. Without the mark, an old pidless 'running' row is a phantom
    //     left by a crashed or failed start and is let through to the log
    //     classification below, which ends it with a clear terminal status
    //     (an empty log -> `SelfTerminated`) so it is recognised, stops
    //     occupying a parallel slot, `kill` reports it cleanly, and a later
    //     retry with the same idempotency key can take the key over.
    if meta.pid.is_none()
        && meta.exit_code.is_none()
        && meta.status == Some(JobStatus::Running)
        && (Utc::now() - meta.started_at.unwrap_or(meta.created_at) < Duration::minutes(2)
            || is_active_start(&meta.job_id))
    {
        return JobStatus::Running;
    }

    // 2c. Process just exited (pid is gone, exit_code not yet recorded) while
    //     the runner monitor thread is still finishing its post-exit save.
    //     Only applies when a waiter in this process is actively tracking the
    //     pid (`reaper::is_tracked(pid)`), so tests/launch paths without a
    //     waiter and jobs after a worker restart classify immediately.
    if is_exit_pending_in_waiter(meta) {
        return JobStatus::Running;
    }

    // 2c'. The snapshot can be older than the end of the process: the runner
    //      saves the exit code first and then stops tracking the pid, so the
    //      stored record now has what this one lacks.
    if let Some(ended) = record_saved_since(meta, state_root) {
        return compute_status(&ended, state_root);
    }

    // 2d. A job that is waiting for its per-run credentials after a restart has
    //     not ended: once the operator delivers them it resumes in the same
    //     conversation and worktree. Report it as `waiting` (non-terminal) so the
    //     operator keeps it Running and re-delivers, instead of reading the dead
    //     process as a terminal end (which would stop the re-delivery). If the
    //     credentials never arrive within the bound, end the job with a reason
    //     that says so: clear the awaiting mark and fall through to classify the
    //     dead process.
    if !meta.status.is_some_and(|s| s.is_terminal()) {
        match crate::core::run_creds::job_creds_awaiting(state_root, &meta.job_id) {
            crate::core::run_creds::JobCredsAwaiting::Waiting => return JobStatus::Waiting,
            crate::core::run_creds::JobCredsAwaiting::Expired => {
                crate::core::run_creds::clear_job_creds_awaiting(state_root, &meta.job_id);
                let _ = record_job_reason(
                    state_root,
                    &meta.job_id,
                    meta.retry_count,
                    "timed out waiting for per-run credentials after a restart",
                );
            }
            crate::core::run_creds::JobCredsAwaiting::None => {}
        }
    }

    let log_path = JobMetadata::log_path(state_root, &meta.job_id);

    // 3. Use the recorded exit code from the job record.
    //
    // The log is a raw capture of antigravity's stdout/stderr (plus appended retry
    // banners and diagnostics) and is not guaranteed to be valid UTF-8: a
    // single stray byte (e.g. from a crashed tool inside the job) must not
    // make the whole read fail and the log come back EMPTY, which would
    // classify a cleanly-finished job as Incomplete. Decode lossily instead,
    // and bound the read to the tail so large logs do not blow up memory on
    // repeated status checks.
    let log_content = read_log_tail(&log_path, COMPUTE_STATUS_LOG_TAIL_BYTES);

    // 3b. Engine-aware classification. The recorded `engine` selects the
    //     status taxonomy whose stream the log carries, resolved through the
    //     Engine trait so no engine names are branched on directly.
    let registry = cached_status_engine_registry();
    if let Ok(engine) = registry.for_job(meta) {
        engine.classify_status(meta.exit_code, &log_content)
    } else {
        determine_status_from_signals(meta.exit_code, &log_content)
    }
}

/// Computes the live status of a job and, when it transitions from a
/// non-terminal stored status (or `None`) to a terminal computed status,
/// atomically persists the computed terminal status back to the metadata store.
/// Never overwrites an already-terminal stored status.
pub fn compute_and_persist_status(meta: &mut JobMetadata, state_root: &Path) -> JobStatus {
    let mut status = compute_status(meta, state_root);
    // An old snapshot has no exit code: saving it would erase the stored one.
    if status.is_terminal() {
        if let Some(ended) = record_saved_since(meta, state_root) {
            *meta = ended;
            status = compute_status(meta, state_root);
        }
    }
    let stored_is_terminal = meta.status.is_some_and(|s| s.is_terminal());
    if status.is_terminal() && !stored_is_terminal {
        if let Ok(true) = save_final_status_unless_killed(
            state_root,
            &meta.job_id,
            status,
            meta.exit_code,
            meta.conversation_id.as_deref(),
            Some(meta.retry_count),
        ) {
            meta.status = Some(status);
            // The job has reached a terminal state and its final status was
            // newly persisted: record its usage into the quota ledger exactly
            // once for this (job_id, retry_count) attempt. This covers the
            // daemon's startup_scan (jobs found terminal by a restarting
            // supervisor) as well as the CLI status/list/wait paths. The
            // `run_internal_runner` daemon monitor records separately (it
            // does not pass through here); `record_usage`'s per-attempt dedup
            // makes any overlap harmless.
            crate::core::quota::ledger::record_terminal_job_usage(
                state_root,
                meta,
                &JobMetadata::log_path(state_root, &meta.job_id),
            );
            // Record WHY a non-done job ended: the engine's error text, or
            // `exit code N: last line` for a plain process failure. A killed
            // row already carries its kill reason (written by the kill
            // paths), and `record_job_reason` never overwrites it.
            if status != JobStatus::Done && meta.reason.is_none() {
                let log_path = JobMetadata::log_path(state_root, &meta.job_id);
                if let Some(cause) = extract_failure_cause(
                    meta.engine.as_deref(),
                    &read_log_tail_pub(&log_path),
                    meta.exit_code,
                ) {
                    meta.reason = Some(cause.clone());
                    let _ = record_job_reason(state_root, &meta.job_id, meta.retry_count, &cause);
                }
            }
        }
    }
    status
}

/// Live process and activity snapshot for non-terminal jobs.
#[derive(Debug, Clone, serde::Serialize, serde::Deserialize, PartialEq, Eq)]
pub struct LiveJobInfo {
    pub pid_alive: bool,
    pub pid_start_time_match: bool,
    pub last_activity_at: Option<String>,
    /// Number of non-zombie descendant processes of the job's PID, when the
    /// host exposes `/proc` (else `None`). A busy child (any live descendant)
    /// is positive evidence that the job is working even when the activity
    /// log is idle, so the operator must not treat an idle job with a live
    /// child as stalled.
    pub child_count: Option<u32>,
    /// `Some(true)` when at least one live descendant exists; `Some(false)`
    /// when the job has no live descendants; `None` when `/proc` is
    /// unavailable. This is the busy-child evidence the operator consumes.
    pub busy_child: Option<bool>,
    /// The agent compacts the conversation before a retry starts.
    #[serde(default)]
    pub compacting: bool,
}

/// Computes live process and activity info for non-terminal jobs; returns `None`
/// (serialized as `null`) for terminal jobs.
pub fn compute_live_info(
    meta: &JobMetadata,
    status: JobStatus,
    state_root: &Path,
) -> Option<LiveJobInfo> {
    if status.is_terminal() {
        return None;
    }
    let exit_pending = is_exit_pending_in_waiter(meta);
    let raw_pid_alive = meta.pid.is_some_and(is_pid_alive) || exit_pending;
    let pid_start_time_match = if exit_pending {
        true
    } else {
        match (meta.pid, meta.pid_start_time) {
            (Some(pid), Some(stored)) if raw_pid_alive => {
                get_process_start_time(pid) == Some(stored)
            }
            (Some(_), None) if raw_pid_alive => true,
            _ => false,
        }
    };
    let pid_alive = raw_pid_alive && (meta.pid_start_time.is_none() || pid_start_time_match);
    let log_path = JobMetadata::log_path(state_root, &meta.job_id);
    let last_activity_at = fs::metadata(&log_path)
        .ok()
        .and_then(|m| m.modified().ok())
        .map(|t| DateTime::<Utc>::from(t).to_rfc3339());
    let job_home = crate::core::run_home::job_home(state_root, &meta.job_id);
    let ctx = crate::core::activity::McpLookupContext {
        job_home: Some(&job_home),
        worktree_path: Some(&meta.worktree_path),
    };
    let child_count = meta
        .pid
        .and_then(|pid| crate::core::activity::live_children_in_proc_with_context(pid, &ctx));
    // A job that compacts before a retry has no process of its own: the agent
    // works for it, so it is neither lost nor stalled.
    let compacting = crate::core::compacting::is_compacting(&meta.job_id);
    let busy_child = child_count.map(|c| c > 0).or(compacting.then_some(true));
    // Neither has a job that is starting: `compute_status` reports it running
    // only for as long as the start may take.
    let starting = status == JobStatus::Running && meta.pid.is_none();
    let works = compacting || starting;
    Some(LiveJobInfo {
        pid_alive: pid_alive || works,
        pid_start_time_match: pid_start_time_match || works,
        last_activity_at,
        child_count,
        busy_child,
        compacting,
    })
}

/// Serializes `JobMetadata` to JSON using a pre-loaded [`MemoryStatusSnapshot`]
/// so list endpoints read `memory_status.json` and `retain_queue.json` once per request.
pub fn job_to_json_with_memory(
    meta: &JobMetadata,
    status: JobStatus,
    state_root: &Path,
    memory_snapshot: &crate::core::hindsight_queue::MemoryStatusSnapshot,
) -> Result<serde_json::Value> {
    let mut value = serde_json::to_value(meta)?;
    value["status"] = serde_json::json!(status.as_str());
    value["live"] = serde_json::to_value(compute_live_info(meta, status, state_root))?;
    // Every project is reported under its own name: there is no longer an
    // internal default repository whose name is hidden. The stored name is
    // kept in the state store and still accepted for worktree resolution.
    value["project"] = serde_json::json!(&meta.project);

    let mem = memory_snapshot.for_key(&meta.job_id, meta.hindsight_bank.as_deref());
    let expect_save = meta.hindsight == Some(true)
        && meta.auto_retain != Some(false)
        && !matches!(status, JobStatus::Killed);
    if !mem.is_empty() {
        let mut mem_json = mem.to_api_json();
        if mem_json.get("state").is_none() {
            mem_json["state"] = serde_json::json!(if expect_save { "pending" } else { "skipped" });
        }
        value["hindsight_memory"] = mem_json;
    } else if expect_save {
        value["hindsight_memory"] = serde_json::json!({
            "bank": meta.hindsight_bank,
            "waiting": 0,
            "last_success_at": null,
            "last_error": null,
            "state": "pending",
        });
    }

    // `finished_at` rides along from the record via serde (omitted when unset).
    // `elapsed_seconds` and the `commit`/`commits` worktree facts are NOT
    // computed here: this function is shared with the list route, where a git
    // call per job is unaffordable. The status route adds them itself (see
    // commands::status).
    Ok(value)
}

/// Serializes `JobMetadata` to JSON with `status` set to the computed
/// `JobStatus` and `live` set to `compute_live_info`.
pub fn job_to_json(
    meta: &JobMetadata,
    status: JobStatus,
    state_root: &Path,
) -> Result<serde_json::Value> {
    let memory_snapshot = crate::core::hindsight_queue::MemoryStatusSnapshot::load(state_root);
    job_to_json_with_memory(meta, status, state_root, &memory_snapshot)
}

/// Wall-clock seconds a job has run, for the status route's `elapsed_seconds`.
///
/// Measures from `started_at` (falling back to `created_at`) to `finished_at`
/// once the job has a finish time, so the value is stable for a finished job
/// instead of growing on every poll. A finished job whose record has no
/// `finished_at` (rows written before the column existed) yields `None` -- the
/// field is omitted rather than reported as a still-growing number. Running
/// jobs measure up to `now`. Clamped at zero for clock skew.
pub fn job_elapsed_seconds(
    meta: &JobMetadata,
    status: JobStatus,
    now: DateTime<Utc>,
) -> Option<i64> {
    let start = meta.started_at.unwrap_or(meta.created_at);
    let end = match meta.finished_at {
        Some(finished) => finished,
        None if status.is_terminal() => return None,
        None => now,
    };
    Some(end.signed_duration_since(start).num_seconds().max(0))
}

/// Scans all persisted jobs at startup and marks any job whose stored status
/// is non-terminal (or `None`) but whose process is no longer running as
/// terminal via write-through persistence. Returns the number of jobs updated.
pub fn startup_scan(state_root: &Path) -> usize {
    let Ok(mut jobs) = list_jobs(state_root, None) else {
        return 0;
    };
    let mut updated = 0;
    for job in &mut jobs {
        let was_non_terminal = !job.status.is_some_and(|s| s.is_terminal());
        if was_non_terminal {
            let status = compute_and_persist_status(job, state_root);
            if status.is_terminal() {
                updated += 1;
            }
        }
    }
    updated
}

/// Maximum number of trailing bytes read from a job log during `compute_status`.
const COMPUTE_STATUS_LOG_TAIL_BYTES: u64 = 256 * 1024;

/// Reads at most the last `max_bytes` of `path`, decoding lossily as UTF-8.
///
/// When the file is larger than `max_bytes` (truncated), the seek may land in
/// the middle of a line or a multi-byte UTF-8 character, so the incomplete
/// leading line up to and including the first `'\n'` is dropped. If the
/// truncated tail contains no `'\n'` at all, an empty string is returned.
fn read_log_tail(path: &Path, max_bytes: u64) -> String {
    use std::io::{Read, Seek, SeekFrom};
    let Ok(mut file) = fs::File::open(path) else {
        return String::new();
    };
    let len = file.metadata().map(|m| m.len()).unwrap_or(0);
    let truncated = len > max_bytes;
    if truncated {
        let _ = file.seek(SeekFrom::End(-(max_bytes as i64)));
    }
    let mut buf = Vec::with_capacity(len.min(max_bytes) as usize);
    if file.read_to_end(&mut buf).is_err() {
        return String::new();
    }
    let slice = if truncated {
        let Some(pos) = buf.iter().position(|&b| b == b'\n') else {
            return String::new();
        };
        &buf[pos + 1..]
    } else {
        &buf[..]
    };
    String::from_utf8_lossy(slice).into_owned()
}

/// Public shim over [`read_log_tail`] for quota-ledger usage extraction, using
/// the same 256 KB bound as status classification.
pub fn read_log_tail_pub(path: &Path) -> String {
    read_log_tail(path, COMPUTE_STATUS_LOG_TAIL_BYTES)
}

/// Cached builtin `EngineRegistry` used by `compute_status` so repeated status
/// checks do not reload `Config` from disk/env on every job.
fn cached_status_engine_registry() -> &'static crate::engine::EngineRegistry {
    static REGISTRY: std::sync::OnceLock<crate::engine::EngineRegistry> =
        std::sync::OnceLock::new();
    REGISTRY.get_or_init(|| {
        crate::engine::EngineRegistry::with_builtin(&crate::core::config::Config::default())
    })
}

/// Public accessor for the cached status engine registry, used by the quota
/// ledger to resolve a job's engine for usage extraction without rebuilding a
/// registry on every terminal transition.
pub fn cached_status_engine_registry_pub() -> &'static crate::engine::EngineRegistry {
    cached_status_engine_registry()
}

/// Status classification from structured antigravity JSON output.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum StructuredStatus {
    Success,
    Error,
}

/// Scans `log` from the end for the last structured result (legacy
/// single-object line or stream `event:"result"` line) with a recognized
/// `status` field. Returns the recognized status plus the `response` text of
/// that same result (empty string when the field is missing).
///
/// Recognizes "SUCCESS", "DONE", "OK" (case-insensitive) as
/// `StructuredStatus::Success` and "ERROR", "FAILED" (case-insensitive) as
/// `StructuredStatus::Error`. Unrecognized status values are skipped, keeping
/// the scan going at earlier lines.
///
/// An ERROR/FAILED line carries its own `response` field (empty string when
/// absent): antigravity can finish a turn with a complete answer and still report a
/// transient upstream error afterwards, so a recognized failure line can hold
/// finished work worth surfacing.
fn scan_final_structured(log: &str) -> Option<(StructuredStatus, String)> {
    for line in log.lines().rev() {
        // A claude stream-json terminal line has no antigravity `status` field, so
        // `structured_value` would skip it; recognize it first (its text is
        // the `result`/`error`/`message` payload).
        if let Some((outcome, text)) = claude_structured_text(line) {
            return Some((outcome, text));
        }
        let Some((status, val)) = structured_value(line) else {
            continue;
        };
        match status.to_ascii_uppercase().as_str() {
            "SUCCESS" | "DONE" | "OK" => {
                let response = val
                    .get("response")
                    .and_then(|r| r.as_str())
                    .unwrap_or("")
                    .to_string();
                return Some((StructuredStatus::Success, response));
            }
            "ERROR" | "FAILED" => {
                // The terminal ERROR/FAILED line may still carry a complete
                // `response` (e.g. antigravity finished its turn and produced a full
                // answer, then reported a transient upstream 5xx on a later
                // retry attempt). Preserve that text so the `result` command
                // can surface it instead of discarding the finished work. The
                // status variant is unchanged, so `determine_status_from_signals`
                // (which only looks at the variant, not the text) still
                // classifies the job `Failed`.
                let response = val
                    .get("response")
                    .and_then(|r| r.as_str())
                    .unwrap_or("")
                    .to_string();
                return Some((StructuredStatus::Error, response));
            }
            _ => {}
        }
    }
    None
}

/// Returns the `response` text of the last recognized structured JSON line in
/// the LAST attempt of `log`, for BOTH a terminal SUCCESS and a terminal
/// ERROR/FAILED line (empty string when the field is missing). `None` when
/// that attempt contains no recognized structured line.
///
/// Like `determine_status_from_signals`, only the text after the last retry
/// banner is scanned: a SUCCESS line left behind by a superseded attempt must
/// not be surfaced as the result of a later attempt that crashed without any
/// structured output.
pub fn extract_final_response(log: &str) -> Option<String> {
    scan_final_structured(last_attempt_log(log)).map(|(_, response)| response)
}

/// Prefix for worker-written control-plane lines in the job log.
pub const WORKER_CONTROL_PREFIX: &str = "[agent-run:ctl] ";

/// Classification of a single job log line into data plane (engine/model
/// output) or control plane (worker/provider status and error signals).
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum LogPlane {
    Data,
    Control,
}

/// Case-insensitive markers that indicate the upstream model provider rejected
/// the request because of quota or rate limiting. The single list shared by
/// the job status classification and the engine log view, so the two agree.
pub const QUOTA_MARKERS: &[&str] = &[
    "resource_exhausted",
    "insufficient_quota",
    "quota exceeded",
    "quota-exhausted",
    "quota limit",
    "exceeded your quota",
    "rate limit",
    "too many requests",
];

/// Checks whether `text` contains one of the shared [`QUOTA_MARKERS`].
pub fn text_has_quota_marker(text: &str) -> bool {
    let lower = text.to_ascii_lowercase();
    QUOTA_MARKERS.iter().any(|m| lower.contains(m))
}

fn value_has_429(val: &serde_json::Value) -> bool {
    match val {
        serde_json::Value::Number(n) => n.as_u64() == Some(429) || n.as_i64() == Some(429),
        serde_json::Value::String(s) => s.trim() == "429" || text_has_quota_marker(s),
        _ => false,
    }
}

fn json_field_has_quota_signal(val: &serde_json::Value) -> bool {
    match val {
        serde_json::Value::String(s) => text_has_quota_marker(s),
        serde_json::Value::Array(arr) => arr.iter().any(json_field_has_quota_signal),
        serde_json::Value::Object(map) => {
            for (k, v) in map {
                if matches!(k.as_str(), "statusCode" | "status_code" | "status" | "code")
                    && value_has_429(v)
                {
                    return true;
                }
                if json_field_has_quota_signal(v) {
                    return true;
                }
            }
            false
        }
        _ => false,
    }
}

fn is_raw_provider_quota_stderr(line: &str) -> bool {
    if line.contains("RESOURCE_EXHAUSTED") || line.contains("ResourceExhausted") {
        return true;
    }
    let lower = line.to_ascii_lowercase();
    lower.contains("429 too many requests")
        || lower.contains("http/1.1 429")
        || lower.contains("http/2 429")
        || lower.contains("http 429")
        || lower.contains("status 429")
        || lower.contains("status: 429")
        || lower.contains("status=429")
        || lower.contains("status code 429")
}

/// Classifies a single job log line as `LogPlane::Control` or `LogPlane::Data`.
///
/// Engine content (model text, tool I/O, final answer text) is emitted as
/// structured JSON stream events (`Data`, except for explicit error/failing
/// result objects whose structured error fields are `Control`). Plain non-JSON
/// lines (worker banners, `[agent-run:ctl] ` lines, `ERROR:` lines, antigravity exit
/// notices, provider stderr) are `Control`.
fn classify_log_line(line: &str) -> LogPlane {
    let Some(val) = json_object_line(line) else {
        return LogPlane::Control;
    };

    // (a) opencode NDJSON {"type":"error",...}
    if val.get("type").and_then(|t| t.as_str()) == Some("error") {
        return LogPlane::Control;
    }

    // (b) claude stream-json `result` (only when is_error is true or subtype is error*)
    if val.get("type").and_then(|t| t.as_str()) == Some("result") {
        let is_err = val.get("is_error").and_then(|b| b.as_bool()) == Some(true);
        let err_subtype = val
            .get("subtype")
            .and_then(|s| s.as_str())
            .is_some_and(|s| s.starts_with("error"));
        return if is_err || err_subtype {
            LogPlane::Control
        } else {
            LogPlane::Data
        };
    }

    // (b2) claude `system` api_retry / rate_limit_event or top-level `rate_limit_event` with rejected/exhausted status
    let event_type = val.get("type").and_then(|t| t.as_str());
    if event_type == Some("rate_limit_event") {
        let status_rejected = val
            .get("status")
            .and_then(|s| s.as_str())
            .is_some_and(|s| matches!(s, "rejected" | "exhausted" | "error"));
        let info_rejected = val
            .get("rate_limit_info")
            .and_then(|r| r.get("status"))
            .and_then(|s| s.as_str())
            .is_some_and(|s| matches!(s, "rejected" | "exhausted" | "error"));
        return if status_rejected || info_rejected {
            LogPlane::Control
        } else {
            LogPlane::Data
        };
    }
    if event_type == Some("system") {
        let subtype = val.get("subtype").and_then(|s| s.as_str());
        if matches!(subtype, Some("api_retry" | "rate_limit_event")) {
            let status_rejected = val
                .get("status")
                .and_then(|s| s.as_str())
                .is_some_and(|s| matches!(s, "rejected" | "exhausted" | "error"));
            let info_rejected = val
                .get("rate_limit_info")
                .and_then(|r| r.get("status"))
                .and_then(|s| s.as_str())
                .is_some_and(|s| matches!(s, "rejected" | "exhausted" | "error"));
            if status_rejected || info_rejected || subtype == Some("api_retry") {
                return LogPlane::Control;
            }
        }
        return LogPlane::Data;
    }

    // (c) antigravity `event:"result"` or legacy top-level `status` with a failing status
    if let Some((status, _)) = structured_value(line) {
        return if !status.eq_ignore_ascii_case("SUCCESS")
            && !status.eq_ignore_ascii_case("OK")
            && !status.eq_ignore_ascii_case("DONE")
        {
            LogPlane::Control
        } else {
            LogPlane::Data
        };
    }

    LogPlane::Data
}

fn control_line_has_quota_signal(line: &str) -> bool {
    let Some(val) = json_object_line(line) else {
        return text_has_quota_marker(line) || is_raw_provider_quota_stderr(line);
    };

    // (a) opencode error event: inspect structured error fields only
    if val.get("type").and_then(|t| t.as_str()) == Some("error") {
        for key in ["error", "message", "name", "code", "statusCode", "status"] {
            if let Some(field) = val.get(key) {
                if json_field_has_quota_signal(field) {
                    return true;
                }
            }
        }
        return false;
    }

    // (b) claude error result / system event: inspect error fields, never `result`
    if val.get("type").and_then(|t| t.as_str()) == Some("result") {
        for key in ["error", "errors", "message", "subtype"] {
            if let Some(field) = val.get(key) {
                if json_field_has_quota_signal(field) {
                    return true;
                }
            }
        }
        return false;
    }
    if matches!(
        val.get("type").and_then(|t| t.as_str()),
        Some("system" | "rate_limit_event")
    ) {
        if val
            .get("rate_limit_info")
            .and_then(|r| r.get("status"))
            .and_then(|s| s.as_str())
            .is_some_and(|s| matches!(s, "rejected" | "exhausted"))
        {
            return true;
        }
        for key in ["error", "message", "subtype", "status", "rate_limit_info"] {
            if let Some(field) = val.get(key) {
                if json_field_has_quota_signal(field) {
                    return true;
                }
            }
        }
        return false;
    }

    // (c) antigravity failing `event:"result"` or legacy top-level `status`: inspect `error` only
    if let Some((_, inner)) = structured_value(line) {
        if let Some(err) = inner.get("error") {
            return json_field_has_quota_signal(err);
        }
        return false;
    }

    false
}

/// Returns true when `log` contains a quota/rate-limit exhaustion signal.
///
/// Uses an allowlist (`classify_log_line`) so only control-plane lines
/// (opencode `type:"error"` events, claude error `result` / `system` events,
/// antigravity failing `event:"result"` lines, worker-prefixed `[agent-run:ctl] `
/// lines, and raw provider 429/`RESOURCE_EXHAUSTED` stderr lines) are scanned.
/// Data-plane lines (model text, tool inputs/outputs, file contents, final
/// answers, plain stdout) are never scanned.
pub fn has_quota_exhaustion_signal(log: &str) -> bool {
    for line in log.lines() {
        if classify_log_line(line) == LogPlane::Control && control_line_has_quota_signal(line) {
            return true;
        }
    }
    false
}

/// The `kubeadp-cli job retry` banner written to the job log before each new
/// attempt (see `commands::retry`): `==================== RETRY AT <ts>
/// ====================`.
const RETRY_AT_MARKER: &str = "==================== RETRY AT";

/// Returns the portion of `log` after the LAST retry banner line, i.e. the
/// text of the most recent attempt only. Returns `log` unchanged when no
/// retry banner is present.
///
/// A retried job accumulates every attempt in one log file. Status signals
/// that are searched anywhere in the text (currently the quota/rate-limit
/// scan) must only look at the latest attempt, otherwise a signal from a
/// superseded attempt (e.g. a rate-limit error in attempt 1 that attempt 2
/// then overcame) misclassifies the whole job.
pub(crate) fn last_attempt_log(log: &str) -> &str {
    let Some(marker) = log.rfind(RETRY_AT_MARKER) else {
        return log;
    };
    // Skip past the banner line itself.
    let rest = &log[marker..];
    match rest.find('\n') {
        Some(nl) => &log[marker + nl + 1..],
        None => &log[marker..],
    }
}

/// Parses a log line as a JSON object, trimming surrounding whitespace.
/// Returns `None` when the line is not a JSON object (does not start with
/// `{` / end with `}`, or fails to parse, or parses to a non-object). This is
/// the generic "is this an NDJSON event line" check the stream-json aware
/// scans build on.
fn json_object_line(line: &str) -> Option<serde_json::Value> {
    let trimmed = line.trim();
    if !trimmed.starts_with('{') || !trimmed.ends_with('}') {
        return None;
    }
    let val = serde_json::from_str::<serde_json::Value>(trimmed).ok()?;
    val.is_object().then_some(val)
}

/// Recognizes one of antigravity's structured JSON result objects in EITHER output
/// format. Returns the `status` string and the structured object that
/// `response` / `error` are read from.
///
/// Two shapes are recognized:
/// 1. Legacy (`--output-format json`): a line that is itself a JSON object
///    with a string top-level `status` field. The whole line object is the
///    structured value.
/// 2. Stream (`--output-format stream-json`): the final
///    `{"event":"result","result":{...}}` line, whose `result` field is an
///    object carrying a string `status`. The INNER `result` object is the
///    structured value, so `response` / `error` (nested one level down) are
///    read from it.
///
/// The structured-line recognition rules live ONLY here; every structured
/// consumer (`scan_final_structured`, the status determination,
/// `extract_final_response`, and `final_error_text`) goes
/// through this single helper, so both shapes work unchanged.
pub(crate) fn structured_value(line: &str) -> Option<(String, serde_json::Value)> {
    let val = json_object_line(line)?;
    // Stream shape (checked first: it is the more specific of the two): an
    // `event:"result"` line whose `result` payload is an object with a string
    // `status`.
    if val.get("event").and_then(|e| e.as_str()) == Some("result") {
        let inner = val.get("result")?;
        let status = inner.get("status")?.as_str()?;
        return Some((status.to_string(), inner.clone()));
    }
    // Legacy shape: a top-level string `status` on the line object itself.
    let status = val.get("status")?.as_str()?;
    Some((status.to_string(), val))
}

/// Returns true when `log` contains antigravity's own exit message for terminating
/// still-pending background tasks (e.g. "terminating 1 background task(s) on
/// exit"). antigravity prints this when it deliberately ends a turn while background
/// work is still running, so the "SUCCESS" response of that turn is a "will
/// wait" promise rather than a final answer.
///
/// Matching is case-insensitive and line-based: a single log line must
/// contain "background task" (covers "task(s)" and "tasks"), a "terminat*"
/// verb form ("terminating", "terminated", "termination"), AND "on exit" --
/// this last anchor is required (not optional) because antigravity's structured
/// JSON response line is itself emitted as a single line, so a genuinely
/// completed turn whose own response text happens to mention both
/// "background task" and "terminat*" (e.g. describing work it just did)
/// would otherwise false-trigger this check and downgrade a real `Done` to
/// `Incomplete`. Requiring "on exit" too keeps the match anchored to antigravity's
/// own specific exit notice rather than arbitrary narrative text, while
/// still tolerating wording variance in the "background task(s)" phrasing
/// itself (count, plural, punctuation).
///
/// One further anchor, required because the JSON `response` field is free
/// text: a line that parses as a JSON object is never that notice -- antigravity
/// prints the notice as plain text, so a completed turn whose response merely
/// QUOTES the notice ("terminating 1 background task(s) on exit") inside a
/// JSON line must not false-trigger this check.
///
/// In stream-json mode the exclusion is broadened to EVERY JSON object line
/// (not only structured results): the agent's free text also appears in
/// `step_update` lines (`text_delta`, tool output), and those lines have NO
/// top-level `status` field. Skipping any `event` line keeps a quoted notice
/// inside ANY JSON line from triggering the signal; plain-text lines keep
/// matching exactly as before.
pub fn has_pending_background_task_signal(log: &str) -> bool {
    log.lines().any(|line| {
        if json_object_line(line).is_some() || classify_log_line(line) != LogPlane::Control {
            return false;
        }
        let lower = line.to_ascii_lowercase();
        lower.contains("background task") && lower.contains("terminat") && lower.contains("on exit")
    })
}

/// Whether a final response is not a conclusion but a tool call that never ran:
/// raw tool-call markup of a model's chat template, or a last line that only
/// announces the call. Code spans and fenced blocks do not count, so a report
/// that quotes such markup stays a report.
pub fn final_response_has_leaked_tool_markup(response: &str) -> bool {
    const MARKUP: &[&str] = &[
        "<dsml",
        "<|dsml",
        "<\u{ff5c}dsml",
        "<invoke name=",
        "</invoke>",
        "<parameter name=",
        "<antml:invoke",
        "</antml:invoke>",
        "<antml:parameter",
        "<tool_call>",
        "<tool_calls>",
        "</tool_calls>",
        "<use_mcp_tool>",
    ];
    const ANNOUNCEMENTS: &[&str] = &[
        "i will now call the",
        "i will call the",
        "i'm about to call the",
        "i am about to call the",
        "let's call the",
        "let me call the",
    ];
    let mut fenced = false;
    let mut last = String::new();
    for line in response.lines() {
        if line.trim_start().starts_with("```") {
            fenced = !fenced;
            continue;
        }
        if fenced || line.trim().is_empty() {
            continue;
        }
        let prose: String = line.split('`').step_by(2).collect();
        last = prose.trim().to_ascii_lowercase();
        if MARKUP.iter().any(|m| last.contains(m)) {
            return true;
        }
    }
    last.contains("tool") && ANNOUNCEMENTS.iter().any(|m| last.starts_with(m))
}

/// Pure logic to determine status from recorded exit code (if any) and log output.
///
/// Anchors status detection specifically to antigravity's structured JSON output
/// (`--output-format stream-json`, and legacy `--output-format json`) by
/// finding the last valid JSON result object with a recognized status field,
/// avoiding false positives from substring matches within the AI model's
/// generated text.
///
/// `JobStatus::Done` is reserved for a structured SUCCESS whose `response`
/// field carries non-empty text; a process that exits cleanly without that is
/// `JobStatus::Incomplete`. A background-task cutoff signal in the log forces
/// `JobStatus::Incomplete` even over such a SUCCESS: antigravity cut the turn off with
/// pending background work, so the response is a "will wait" promise, not a
/// final answer. A quota/rate-limit signal anywhere in the log is
/// `JobStatus::QuotaExhausted` (checked before the exit-code fallbacks, so a
/// quota job is classified as soon as it dies, not after the print timeout),
/// and it also wins over the background-task cutoff signal.
pub fn determine_status_from_signals(exit_code: Option<i32>, log: &str) -> JobStatus {
    // A retried job accumulates every attempt in one log. ALL signals here
    // (structured status, background-task cutoff, quota) describe the outcome
    // of the most recent attempt only: a notice/SUCCESS left behind by a
    // superseded attempt must not misclassify a later attempt (an old
    // pending-task notice would pin a job Incomplete forever, and a SUCCESS in
    // an earlier attempt would be re-reported once a later attempt crashes
    // without JSON).
    let current = last_attempt_log(log);
    let structured = scan_final_structured(current);
    let has_error = matches!(structured, Some((StructuredStatus::Error, _)));
    let success_complete = matches!(
        structured,
        Some((StructuredStatus::Success, ref response)) if !response.trim().is_empty()
    );
    let pending_bg_task = has_pending_background_task_signal(current);

    // A complete structured SUCCESS is the only thing that counts as Done --
    // unless antigravity cut the turn off with background tasks still pending, in
    // which case the non-empty response is a "will wait" promise, not a
    // final answer. A SUCCESS whose response text has leaked raw tool-call
    // markup (or only announces it will call a tool) is likewise not a real
    // answer: the model emitted an internal template fragment instead of a
    // conclusion, so the job must not be reported done. It stays
    // `Incomplete` so the corrective continuation (a single short follow-up)
    // is offered by retry rather than silently accepted as finished.
    if success_complete && !pending_bg_task {
        let leaked_markup = matches!(
            structured,
            Some((StructuredStatus::Success, ref response))
                if final_response_has_leaked_tool_markup(response)
        );
        if !leaked_markup {
            return JobStatus::Done;
        }
    }

    // Quota/rate-limit exhaustion from the upstream provider is a distinct,
    // diagnosable terminal state -- and the more actionable of the two
    // "didn't finish" signals, so it wins over the background-task cutoff.
    //
    // Scanned only over the LAST attempt's text: a retried job accumulates
    // all attempts in one log, and a quota error from a superseded attempt
    // must not misclassify a later attempt that got further.
    if has_quota_exhaustion_signal(current) {
        return JobStatus::QuotaExhausted;
    }

    // The engine emulation interrupted the run (the operator's interrupt
    // action): a distinct, non-finished status -- the worktree and
    // conversation are preserved and the job keeps its slot until it is
    // continued with a message or a retry.
    if has_engine_interrupt_signal(current) {
        return JobStatus::Interrupted;
    }
    // antigravity terminated pending background tasks on exit: the work is
    // not actually done, so the job is Incomplete regardless of the recorded
    // exit code or structured status.
    if pending_bg_task {
        return JobStatus::Incomplete;
    }

    if let Some(code) = exit_code {
        if code == 0 {
            // Exited cleanly but without a complete SUCCESS.
            if has_error {
                JobStatus::Failed
            } else {
                JobStatus::Incomplete
            }
        } else {
            // Non-zero exit code
            // Check if killed abruptly by SIGKILL / SIGTERM without failure explanation
            if (code == 137 || code == 143) && !has_error {
                JobStatus::SelfTerminated
            } else {
                JobStatus::Failed
            }
        }
    } else {
        // No exit code recorded
        if has_error {
            JobStatus::Failed
        } else {
            JobStatus::SelfTerminated
        }
    }
}

/// True when `log` (already scoped to the last attempt) contains an
/// `[engine interrupt]` line written by `emulate::emulated_interrupt`.
fn has_engine_interrupt_signal(log: &str) -> bool {
    log.lines()
        .any(|line| line.trim_start().starts_with("[engine interrupt]"))
}

/// A claude stream-json terminal outcome, read from a `result` line.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum ClaudeOutcome {
    /// A `result` line that is not an error (`subtype` != `"error"`, `is_error`
    /// false or absent): the claude job completed.
    Done,
    /// A `result` line with `subtype:"error"` / `is_error:true`, or a `system`
    /// `subtype:"error"` line: the claude job failed.
    Failed,
}

/// Recognizes a claude stream-json terminal line in `line` and returns its
/// outcome. The shapes mirror `engine/claude/stream_json.rs`:
/// - `{"type":"result","subtype":"success"|...,"is_error":false|absent,...}` -> Done
/// - `{"type":"result","subtype":"error","is_error":true,...}` -> Failed
/// - `{"type":"system","subtype":"error","message":"..."}` -> Failed
///
/// Any other line (a `stream_event`, an `assistant`/`user` message, an
/// unparseable blob) is `None`, so the scan keeps going.
fn claude_line_outcome(line: &str) -> Option<ClaudeOutcome> {
    let value = json_object_line(line)?;
    let ty = value.get("type").and_then(|t| t.as_str())?;
    match ty {
        "result" => {
            let is_err = value.get("subtype").and_then(|s| s.as_str()) == Some("error")
                || value.get("is_error") == Some(&serde_json::Value::Bool(true));
            Some(if is_err {
                ClaudeOutcome::Failed
            } else {
                ClaudeOutcome::Done
            })
        }
        "system" => {
            if value.get("subtype").and_then(|s| s.as_str()) == Some("error") {
                Some(ClaudeOutcome::Failed)
            } else {
                None
            }
        }
        _ => None,
    }
}

/// The last claude terminal outcome in `log` (scanning backwards), restricted
/// to the LAST attempt like the antigravity scan, so a stale `result` from a
/// superseded attempt never misclassifies a later attempt.
fn scan_claude_outcome(log: &str) -> Option<ClaudeOutcome> {
    for line in last_attempt_log(log).lines().rev() {
        if let Some(outcome) = claude_line_outcome(line) {
            return Some(outcome);
        }
    }
    None
}

/// Returns the `StructuredStatus` + text payload of a claude stream-json
/// terminal line, for the `result`/error surfacing path (`result` command):
/// a success `result` line yields its `result` text; an error `result` yields
/// its `error` text; a `system:error` line yields its `message`.
pub(crate) fn claude_structured_text(line: &str) -> Option<(StructuredStatus, String)> {
    let value = json_object_line(line)?;
    let ty = value.get("type").and_then(|t| t.as_str())?;
    match ty {
        "result" => {
            let is_err = value.get("subtype").and_then(|s| s.as_str()) == Some("error")
                || value.get("is_error") == Some(&serde_json::Value::Bool(true));
            // Defect 2 (S1): an error `result` line carries its reason in
            // the `result` field (the live claude 2.1.322 error shape):
            //   {"type":"result","subtype":"error","is_error":true,
            //    "result":"Failed to authenticate: OAuth session expired ..."}
            // with no `error` field at all. Surface that text in preference to
            // the empty `error` field so `kubeadp-cli job result` reports the reason.
            let text = if is_err {
                value
                    .get("result")
                    .and_then(|r| r.as_str())
                    .filter(|s| !s.trim().is_empty())
                    .or_else(|| value.get("error").and_then(|e| e.as_str()))
                    .unwrap_or("")
            } else {
                value.get("result").and_then(|r| r.as_str()).unwrap_or("")
            }
            .to_string();
            Some(if is_err {
                (StructuredStatus::Error, text)
            } else {
                (StructuredStatus::Success, text)
            })
        }
        "system" => {
            if value.get("subtype").and_then(|s| s.as_str()) == Some("error") {
                let text = value
                    .get("message")
                    .and_then(|m| m.as_str())
                    .unwrap_or("")
                    .to_string();
                Some((StructuredStatus::Error, text))
            } else {
                None
            }
        }
        _ => None,
    }
}

/// True when `log` carries a claude stream-json shape: a `[claude-code:...]`
/// marker line or any `assistant`/`result`/`system` JSON event line. The
/// reason-fallback scan (_HL-71 S1_) only applies to such logs, so an antigravity
/// job's unstructured tail (agent chatter) can never be mistaken for an
/// error reason.
fn looks_like_claude_stream(log: &str) -> bool {
    log.lines().any(|line| {
        if line.trim_start().starts_with("[claude-code:") {
            return true;
        }
        json_object_line(line).is_some_and(|value| {
            matches!(
                value.get("type").and_then(|t| t.as_str()),
                Some("assistant" | "result" | "system")
            )
        })
    })
}

/// Returns the concatenated text content of the LAST synthetic `assistant`
/// message in `log` -- the claude message with `model:"<synthetic>"` that a
/// failing run emits to carry its reason text without a real model
/// attribution (e.g. "Failed to authenticate: OAuth session expired ...").
/// `None` when no such message carries any text.
fn last_synthetic_assistant_text(log: &str) -> Option<String> {
    for line in log.lines().rev() {
        let Some(value) = json_object_line(line) else {
            continue;
        };
        if value.get("type").and_then(|t| t.as_str()) != Some("assistant") {
            continue;
        }
        let message = value.get("message");
        if message
            .and_then(|m| m.get("model"))
            .and_then(|m| m.as_str())
            != Some("<synthetic>")
        {
            continue;
        }
        let content = message
            .and_then(|m| m.get("content"))
            .or_else(|| value.get("content"));
        let Some(blocks) = content.and_then(|c| c.as_array()) else {
            continue;
        };
        let text: String = blocks
            .iter()
            .filter_map(|b| b.get("text").and_then(|t| t.as_str()))
            .collect();
        if !text.trim().is_empty() {
            return Some(text);
        }
    }
    None
}

/// Returns the last line of `log` that is neither blank nor a JSON-object
/// event line -- the plain-text stderr tail of a failed run (e.g. a
/// `[claude-code:...]` marker or a raw error line).
fn last_non_json_line(log: &str) -> Option<String> {
    log.lines()
        .rev()
        .map(str::trim)
        .find(|l| !l.is_empty() && json_object_line(l).is_none())
        .map(ToOwned::to_owned)
}

/// Defect 2 fallback chain (_HL-71 S1_): when a claude job failed but its log
/// carries NO terminal error `result` line (the `result` command's
/// `final_error_text` scan finds nothing), surface a reason instead of an
/// empty `error`:
///
/// 1. the text of the last synthetic `assistant` message
///    (`model:"<synthetic>"` -- claude's reason-carrying message), else
/// 2. the last non-JSON log line (the `[claude-code:...]` marker / stderr
///    tail).
///
/// Only applies to claude-shaped logs; returns `None` otherwise so antigravity and
/// quota-classified jobs are untouched.
pub(crate) fn claude_fallback_error_text(log: &str) -> Option<String> {
    let last_attempt = last_attempt_log(log);
    if !looks_like_claude_stream(last_attempt) {
        return None;
    }
    if let Some(text) = last_synthetic_assistant_text(last_attempt) {
        if !text.trim().is_empty() {
            return Some(text);
        }
    }
    last_non_json_line(last_attempt)
}

/// The maximum length (characters) of the cause recorded on a job row (and
/// thus carried in the Job CR's terminal condition message): long enough for
/// a meaningful engine error, short enough to stay one readable line.
pub const FAILURE_CAUSE_MAX_LEN: usize = 500;

/// Returns the `error` field of the last recognized structured result
/// (terminal status: SUCCESS / ERROR / FAILED / FAILURE, case-insensitive),
/// if that result carries one.
pub fn final_error_text(log: &str) -> Option<String> {
    let mut last: Option<Option<String>> = None;
    for line in log.lines() {
        // A claude stream-json terminal line (`result`/`system` with
        // `type`), which `structured_value`'s antigravity status-field recognition
        // would skip: its error text is the `error`/`message` payload.
        if let Some((st, text)) = claude_structured_text(line) {
            last = Some(if matches!(st, StructuredStatus::Error) {
                Some(text)
            } else {
                None
            });
            continue;
        }
        let Some((status, v)) = structured_value(line) else {
            continue;
        };
        // Terminal structured statuses: the success token plus the failure
        // spellings (case-insensitive). Anything else is skipped, keeping
        // the scan running at earlier lines.
        match status.to_ascii_uppercase().as_str() {
            "SUCCESS" | "ERROR" | "FAILED" | "FAILURE" => {}
            _ => continue,
        }
        last = Some(
            v.get("error")
                .and_then(|e| e.as_str())
                .map(|s| s.to_string()),
        );
    }
    let Some(err) = last.and_then(|e| e) else {
        // Defect 2 fallback (_HL-71 S1_): no terminal error line was found, but
        // a failed claude job may still carry its reason text in a synthetic
        // `assistant` message (`model:"<synthetic>"`) or in the plain-text
        // stderr tail of the log. Surface that instead of an empty `error`.
        return claude_fallback_error_text(log);
    };
    if err.trim().is_empty() {
        return claude_fallback_error_text(log);
    }
    Some(err)
}

/// The last plain-text line of the most recent attempt: not blank, not a
/// JSON-object event line, and not a worker control line
/// (`[agent-run:ctl] ...`) -- the stderr tail of a process that died
/// without a structured result.
fn last_plain_failure_line(log: &str) -> Option<String> {
    last_attempt_log(log)
        .lines()
        .rev()
        .map(str::trim)
        .find(|l| {
            !l.is_empty() && json_object_line(l).is_none() && !l.starts_with(WORKER_CONTROL_PREFIX)
        })
        .map(ToOwned::to_owned)
}

/// Extracts the cause of a job's failed outcome from its log, for recording
/// on the job row: the engine's error text for structured engines (the last
/// `type:"error"` event for opencode; the last terminal structured result
/// for claude-code and antigravity), or -- for a plain process failure --
/// the last plain log line, prefixed with the exit code when it is known.
/// The result is one line with secrets redacted, at most
/// [`FAILURE_CAUSE_MAX_LEN`] characters; `None` when nothing usable was
/// found.
pub fn extract_failure_cause(
    engine: Option<&str>,
    log: &str,
    exit_code: Option<i32>,
) -> Option<String> {
    let raw = match engine {
        Some("opencode") => extract_opencode_error(log).or_else(|| final_error_text(log)),
        _ => final_error_text(log),
    }
    .or_else(|| {
        last_plain_failure_line(log).map(|line| match exit_code {
            Some(code) => format!("exit code {code}: {line}"),
            None => line,
        })
    });
    normalize_failure_cause(raw)
}

/// Collapses `raw` to a single line, redacts secrets and truncates it to
/// [`FAILURE_CAUSE_MAX_LEN`] characters. `None` when the result is empty.
fn normalize_failure_cause(raw: Option<String>) -> Option<String> {
    let one_line = raw?.split_whitespace().collect::<Vec<_>>().join(" ");
    let redacted = crate::core::redact::redact_secrets(one_line.as_bytes());
    let redacted = String::from_utf8_lossy(&redacted);
    let truncated = crate::core::hindsight::truncate_chars(&redacted, FAILURE_CAUSE_MAX_LEN);
    if truncated.trim().is_empty() {
        None
    } else {
        Some(truncated)
    }
}

/// Status classification for a claude stream-json job log (E5).
///
/// Rules, mirroring the antigravity taxonomy on the claude contract:
/// - A terminal `result` success (the claude analogue of a complete antigravity
///   SUCCESS) is `Done`. claude exits 0 on a successful `result`, so the
///   outcome carries the same weight as antigravity's structured SUCCESS.
/// - A `result`/`system` error line is `Failed` -- but a 137/143 kill without
///   an error line stays `SelfTerminated` (the external-kill taxonomy).
/// - A quota/rate-limit exhaustion signal anywhere in the log is
///   `QuotaExhausted` (claude surfaces upstream rejection in its error text,
///   including on `system`/`result` lines, which the generic scan matches).
/// - Exit 0 with no terminal success line is `Incomplete` (the harness
///   finished without reporting a result).
/// - Non-zero exit with no error line is `Failed` (137/143 unless the log
///   shows an error, which the killed-job paths write explicitly).
/// - No exit code with no error line is `SelfTerminated` (the row was cut
///   short without an outcome, e.g. an orphan of a dead server).
pub fn determine_status_from_claude(exit_code: Option<i32>, log: &str) -> JobStatus {
    let outcome = scan_claude_outcome(log);
    let has_error = outcome == Some(ClaudeOutcome::Failed);
    let done = outcome == Some(ClaudeOutcome::Done);

    if done {
        return JobStatus::Done;
    }

    // Quota/rate-limit exhaustion (same markers and last-attempt scoping as
    // the antigravity scan; claude emits the upstream error text on its error lines,
    // which the marker scan catches).
    if has_quota_exhaustion_signal(last_attempt_log(log)) {
        return JobStatus::QuotaExhausted;
    }

    // The engine emulation interrupted the run: a distinct, non-finished
    // status (the worktree and conversation are preserved; the job keeps its
    // slot until it is continued with a message or a retry).
    if has_engine_interrupt_signal(last_attempt_log(log)) {
        return JobStatus::Interrupted;
    }

    match exit_code {
        Some(0) => {
            // Clean exit but no terminal success result.
            if has_error {
                JobStatus::Failed
            } else {
                JobStatus::Incomplete
            }
        }
        Some(code) => {
            // Non-zero exit: kill signals (137/143) without an error line are
            // SelfTerminated, anything else Failed.
            if (code == 137 || code == 143) && !has_error {
                JobStatus::SelfTerminated
            } else {
                JobStatus::Failed
            }
        }
        None => {
            if has_error {
                JobStatus::Failed
            } else {
                JobStatus::SelfTerminated
            }
        }
    }
}

/// Status classification for an opencode JSON-event job log.
///
/// opencode `run --format json` emits one NDJSON event per line: `step_start`,
/// `text`, `step_finish`, `tool_use` and (on failure, before exit 1)
/// `error`. Rules, mirroring the antigravity/claude taxonomy on the opencode contract:
/// - A complete run ends with a `step_finish` whose `reason` is `"stop"` (an
///   answered turn); that is `Done` (the opencode analogue of a structured
///   SUCCESS / terminal `result`). Tool-calling turns (`reason:"tool-calls"`)
///   are NOT completion: opencode continues the session, so the job only
///   completes when the model stops.
/// - A terminal `error` event is `Failed`.
/// - A quota/rate-limit exhaustion signal anywhere in the log is
///   `QuotaExhausted` (opencode surfaces the upstream rejection in the `error`
///   line's message, which the generic marker scan matches).
/// - Exit 0 with no terminal `step_finish`/`stop` is `Incomplete` (the harness
///   exited cleanly but the model never completed a turn).
/// - Non-zero exit with an `error` line is `Failed`; a 137/143 kill without an
///   error line is `SelfTerminated` (the external-kill taxonomy).
/// - No exit code with no error line is `SelfTerminated`.
pub fn determine_status_from_opencode(exit_code: Option<i32>, log: &str) -> JobStatus {
    let current = last_attempt_log(log);
    let done = scan_opencode_completed(current);

    if done {
        return JobStatus::Done;
    }

    // Quota/rate-limit exhaustion wins over every other "didn't finish"
    // signal (same markers and last-attempt scoping as the other engines).
    if has_quota_exhaustion_signal(current) {
        return JobStatus::QuotaExhausted;
    }

    // The engine emulation interrupted the run: a distinct, non-finished
    // status (the worktree and conversation are preserved; the job keeps its
    // slot until it is continued with a message or a retry).
    if has_engine_interrupt_signal(current) {
        return JobStatus::Interrupted;
    }

    // The terminal `error` event (present when opencode exits 1 on a failed
    // run, e.g. an unknown model or an upstream provider error).
    let has_error = scan_opencode_error(current);

    match exit_code {
        Some(0) => {
            if has_error {
                JobStatus::Failed
            } else {
                JobStatus::Incomplete
            }
        }
        Some(code) => {
            if (code == 137 || code == 143) && !has_error {
                JobStatus::SelfTerminated
            } else {
                JobStatus::Failed
            }
        }
        None => {
            if has_error {
                JobStatus::Failed
            } else {
                JobStatus::SelfTerminated
            }
        }
    }
}

/// True when `log` carries a completed opencode run: a `step_finish` event
/// whose `part.reason` is `"stop"` (the model answered the turn). Scanning
/// backwards so the outcome of the LAST attempt wins; a `step_finish` with
/// `reason:"tool-calls"` does not complete the job (opencode would continue
/// the session with the tool result).
fn scan_opencode_completed(log: &str) -> bool {
    for line in last_attempt_log(log).lines().rev() {
        let Some(value) = json_object_line(line) else {
            continue;
        };
        if value.get("type").and_then(|t| t.as_str()) != Some("step_finish") {
            continue;
        }
        let reason = value
            .get("part")
            .and_then(|p| p.get("reason"))
            .and_then(|r| r.as_str())
            .unwrap_or("");
        return reason == "stop";
    }
    false
}

/// True when `log` carries the terminal `error` event opencode emits before
/// exiting non-zero (`{"type":"error",...,"error":{...}}`). Scanning the last
/// attempt only, so a stale error from a superseded attempt never misclassifies
/// a later attempt.
fn scan_opencode_error(log: &str) -> bool {
    for line in last_attempt_log(log).lines().rev() {
        let Some(value) = json_object_line(line) else {
            continue;
        };
        if value.get("type").and_then(|t| t.as_str()) == Some("error") {
            return true;
        }
    }
    false
}

/// Returns the opencode job's final response text: the concatenated `text`
/// event parts from the LAST attempt whose run data (the last `step_finish`
/// or `error` event) follows any retry marker, joined by newlines. opencode
/// has no single SUCCESS payload like antigravity/claude; the surfaced "response" is
/// the visible assistant text of the last completed turn.
pub fn extract_opencode_response(log: &str) -> Option<String> {
    let current = last_attempt_log(log);
    let mut texts: Vec<String> = Vec::new();
    for value in last_attempt_log(current)
        .lines()
        .rev()
        .filter_map(json_object_line)
    {
        if value.get("type").and_then(|t| t.as_str()) == Some("text") {
            let text = value
                .get("part")
                .and_then(|p| p.get("text"))
                .and_then(|t| t.as_str())
                .unwrap_or("");
            if !text.trim().is_empty() {
                texts.push(text.to_string());
            }
        }
    }
    if texts.is_empty() {
        return None;
    }
    texts.reverse();
    Some(texts.join("\n"))
}

/// Returns the opencode job's error text: the `error.data.message` of the
/// terminal `error` event (present when opencode exits non-zero, e.g. an
/// upstream provider rejection).
pub fn extract_opencode_error(log: &str) -> Option<String> {
    for line in last_attempt_log(log).lines().rev() {
        let Some(value) = json_object_line(line) else {
            continue;
        };
        if value.get("type").and_then(|t| t.as_str()) != Some("error") {
            continue;
        }
        let message = value
            .get("error")
            .and_then(|e| e.get("data"))
            .and_then(|d| d.get("message"))
            .and_then(|m| m.as_str())
            .unwrap_or("");
        if !message.trim().is_empty() {
            return Some(message.to_string());
        }
        return None;
    }
    None
}

/// Extracts token usage and cost accounting from an opencode job log.
/// Inspects `step_finish` lines from the last attempt, summing tokens and cost.
/// Returns `None` if no `step_finish` events exist in the last attempt.
pub fn extract_opencode_usage(log: &str) -> Option<crate::engine::JobUsage> {
    let mut found_any = false;
    let mut input_tokens: u64 = 0;
    let mut output_tokens: u64 = 0;
    let mut reasoning_tokens: Option<u64> = None;
    let mut cache_tokens: Option<u64> = None;
    let mut cost: Option<f64> = None;

    for line in last_attempt_log(log).lines() {
        let Some(value) = json_object_line(line) else {
            continue;
        };
        if value.get("type").and_then(|t| t.as_str()) != Some("step_finish") {
            continue;
        }
        let Some(part) = value.get("part") else {
            continue;
        };
        found_any = true;

        if let Some(tokens) = part.get("tokens") {
            if let Some(inp) = tokens.get("input").and_then(|v| v.as_u64()) {
                input_tokens = input_tokens.saturating_add(inp);
            }
            if let Some(out) = tokens.get("output").and_then(|v| v.as_u64()) {
                output_tokens = output_tokens.saturating_add(out);
            }
            if let Some(res) = tokens.get("reasoning").and_then(|v| v.as_u64()) {
                reasoning_tokens = Some(reasoning_tokens.unwrap_or(0).saturating_add(res));
            }
            if let Some(cache) = tokens.get("cache") {
                let read = cache.get("read").and_then(|v| v.as_u64()).unwrap_or(0);
                let write = cache.get("write").and_then(|v| v.as_u64()).unwrap_or(0);
                let sum = read.saturating_add(write);
                cache_tokens = Some(cache_tokens.unwrap_or(0).saturating_add(sum));
            }
        }

        if let Some(c) = part.get("cost").and_then(|v| v.as_f64()) {
            cost = Some(cost.unwrap_or(0.0) + c);
        }
    }

    if !found_any {
        return None;
    }

    Some(crate::engine::JobUsage {
        input_tokens,
        output_tokens,
        reasoning_tokens,
        cache_tokens,
        cost,
    })
}

/// Extracts token usage from an antigravity job log.
///
/// antigravity's structured result object (in either the legacy whole-line shape or
/// the stream `{"event":"result","result":{...}}` shape, both recognised by
/// [`structured_value`]) carries a `usage` object with `input_tokens`,
/// `output_tokens`, `thinking_tokens`, `cache_read_tokens` and
/// `total_tokens`. The `usage` is the run TOTAL, so the LAST result line
/// that carries a `usage` object wins (never summed across lines). Only the
/// last attempt is considered ([`last_attempt_log`]). Returns `None` when no
/// structured result with usage is found.
pub fn extract_antigravity_usage(log: &str) -> Option<crate::engine::JobUsage> {
    let mut found: Option<crate::engine::JobUsage> = None;
    for line in last_attempt_log(log).lines() {
        let Some((_, value)) = structured_value(line) else {
            continue;
        };
        let Some(usage) = value.get("usage") else {
            continue;
        };
        let input_tokens = usage
            .get("input_tokens")
            .and_then(|v| v.as_u64())
            .unwrap_or(0);
        let output_tokens = usage
            .get("output_tokens")
            .and_then(|v| v.as_u64())
            .unwrap_or(0);
        let reasoning_tokens = usage.get("thinking_tokens").and_then(|v| v.as_u64());
        let cache_tokens = usage.get("cache_read_tokens").and_then(|v| v.as_u64());
        found = Some(crate::engine::JobUsage {
            input_tokens,
            output_tokens,
            reasoning_tokens,
            cache_tokens,
            cost: None,
        });
    }
    found
}

/// Extracts token usage and cost from a claude stream-json job log.
///
/// claude Code's final `{"type":"result","subtype":"success",...}` line (the
/// last attempt only, [`last_attempt_log`]) carries the run's cumulative
/// `usage` object (`input_tokens`, `output_tokens`, `cache_creation_input_tokens`,
/// `cache_read_input_tokens`) and a top-level `total_cost_usd`. The LAST
/// result line that carries a `usage` object wins (claude reports run-total
/// usage, never per-line increments). Returns `None` when no result line
/// with usage is found.
pub fn extract_claude_code_usage(log: &str) -> Option<crate::engine::JobUsage> {
    let mut found: Option<crate::engine::JobUsage> = None;
    for line in last_attempt_log(log).lines() {
        let Some(value) = json_object_line(line) else {
            continue;
        };
        if value.get("type").and_then(|t| t.as_str()) != Some("result") {
            continue;
        }
        let Some(usage) = value.get("usage") else {
            continue;
        };
        let input_tokens = usage
            .get("input_tokens")
            .and_then(|v| v.as_u64())
            .unwrap_or(0);
        let output_tokens = usage
            .get("output_tokens")
            .and_then(|v| v.as_u64())
            .unwrap_or(0);
        let cache_creation = usage
            .get("cache_creation_input_tokens")
            .and_then(|v| v.as_u64())
            .unwrap_or(0);
        let cache_read = usage
            .get("cache_read_input_tokens")
            .and_then(|v| v.as_u64())
            .unwrap_or(0);
        let cache_tokens = cache_creation.saturating_add(cache_read);
        let cost = value
            .get("total_cost_usd")
            .and_then(|v| v.as_f64())
            .or_else(|| usage.get("cost").and_then(|v| v.as_f64()));
        found = Some(crate::engine::JobUsage {
            input_tokens,
            output_tokens,
            reasoning_tokens: None,
            cache_tokens: Some(cache_tokens),
            cost,
        });
    }
    found
}

/// Strips ANSI escape sequences (CSI codes like `\x1b[32m`, OSC codes, etc.) from `input`.
pub fn strip_ansi_escapes(input: &str) -> String {
    let mut output = String::with_capacity(input.len());
    let mut chars = input.chars().peekable();
    while let Some(c) = chars.next() {
        if c == '\x1b' {
            match chars.peek() {
                Some('[') => {
                    chars.next(); // consume '['
                                  // Parameters / intermediate bytes: 0x20-0x3F (e.g. '0'-'9', ';', '?', ' ')
                    while let Some(&p) = chars.peek() {
                        if (0x20..=0x3F).contains(&(p as u32)) {
                            chars.next();
                        } else {
                            break;
                        }
                    }
                    // Final byte: 0x40-0x7E (e.g. 'm', 'H', 'J', etc.)
                    if let Some(&f) = chars.peek() {
                        if (0x40..=0x7E).contains(&(f as u32)) {
                            chars.next();
                        }
                    }
                }
                Some(']') => {
                    chars.next(); // consume ']'
                                  // OSC sequence: consume until BEL (\x07) or ST (\x1b\)
                    while let Some(osc_c) = chars.next() {
                        if osc_c == '\x07' {
                            break;
                        }
                        if osc_c == '\x1b' && chars.peek() == Some(&'\\') {
                            chars.next();
                            break;
                        }
                    }
                }
                Some('(') | Some(')') => {
                    chars.next();
                    chars.next(); // consume charset designator
                }
                _ => {}
            }
        } else {
            output.push(c);
        }
    }
    output
}

/// Searches for a 36-character UUID token (8-4-4-4-12 hex digits with hyphens) in `line`.
pub fn find_uuid_in_line(line: &str) -> Option<String> {
    let bytes = line.as_bytes();
    if bytes.len() < 36 {
        return None;
    }
    for i in 0..=bytes.len() - 36 {
        // Ensure word boundary before the candidate: not alphanumeric or hyphen
        if i > 0 && (bytes[i - 1].is_ascii_alphanumeric() || bytes[i - 1] == b'-') {
            continue;
        }
        // Ensure word boundary after the candidate: not alphanumeric or hyphen
        if i + 36 < bytes.len() && (bytes[i + 36].is_ascii_alphanumeric() || bytes[i + 36] == b'-')
        {
            continue;
        }
        if bytes[i + 8] == b'-'
            && bytes[i + 13] == b'-'
            && bytes[i + 18] == b'-'
            && bytes[i + 23] == b'-'
        {
            // Byte-aligned windows do not guarantee a char-boundary slice
            // when the line contains multibyte characters; `line.get`
            // validates the range and rejects it instead of panicking.
            let Some(candidate) = line.get(i..i + 36) else {
                continue;
            };
            let is_valid_uuid = candidate.char_indices().all(|(idx, c)| {
                if idx == 8 || idx == 13 || idx == 18 || idx == 23 {
                    c == '-'
                } else {
                    c.is_ascii_hexdigit()
                }
            });
            if is_valid_uuid {
                return Some(candidate.to_string());
            }
        }
    }
    None
}

/// Attempts to parse an antigravity conversation ID from the job log.
pub fn extract_conversation_id_from_log(log_path: &Path) -> Option<String> {
    if !log_path.exists() {
        return None;
    }
    // The log is a raw capture of antigravity's stdout/stderr and is not guaranteed to
    // be valid UTF-8: a single stray byte must not make the whole read fail
    // and the conversation id go uncaptured (compute_status already decodes
    // the same file lossily).
    let bytes = fs::read(log_path).ok()?;
    let content = String::from_utf8_lossy(&bytes);
    extract_conversation_id(&content)
}

/// Extracts conversation ID using regex-like substring patterns and robust UUID scanning.
pub fn extract_conversation_id(log: &str) -> Option<String> {
    for raw_line in log.lines() {
        let clean_line = strip_ansi_escapes(raw_line);
        let line = clean_line.as_str();

        // Pattern 0: the stream-json `init` event carries the conversation_id
        // as a JSON field at the very start of the run (first line of the
        // log), so pick it up here before the pattern 1-4 fallbacks. The
        // first (i.e. lowest) line in the log holding it wins, and the
        // remaining patterns still run as before on every line, so all
        // existing priority/fallback rules are unchanged.
        if let Some(val) = json_object_line(line) {
            if val.get("event").and_then(|e| e.as_str()) == Some("init") {
                if let Some(id) = val.get("conversation_id").and_then(|c| c.as_str()) {
                    if !id.is_empty() {
                        return Some(id.to_string());
                    }
                }
            }
        }

        // Pattern 1: Conversation ID: <id>
        if let Some(pos) = line.find("Conversation ID:") {
            let rest = line[pos + "Conversation ID:".len()..].trim();
            let token = rest.split_whitespace().next().unwrap_or("");
            let clean = token.trim_matches(|c: char| !c.is_ascii_alphanumeric() && c != '-');
            if !clean.is_empty() {
                return Some(clean.to_string());
            }
        }

        // Pattern 2: "conversation_id": "<id>" or "conversationId": "<id>"
        for key in &["\"conversation_id\"", "\"conversationId\""] {
            if let Some(pos) = line.find(key) {
                let rest = line[pos + key.len()..].trim_start();
                if let Some(after_colon) = rest.strip_prefix(':') {
                    let rest = after_colon.trim_start();
                    if let Some(after_quote) = rest.strip_prefix('"') {
                        if let Some(end) = after_quote.find('"') {
                            let id = &after_quote[..end];
                            if !id.is_empty() {
                                return Some(id.to_string());
                            }
                        }
                    }
                }
            }
        }

        // Pattern 2b: claude stream-json carries the harness session id on
        // `"session_id"` (assistant/result lines). This is the resume key for
        // a claude job, so it is captured exactly like an antigravity conversation id:
        // `retry` / resume reuse the same `conversation_id` field.
        if let Some(pos) = line.find("\"session_id\"") {
            let rest = line[pos + "\"session_id\"".len()..].trim_start();
            if let Some(after_colon) = rest.strip_prefix(':') {
                let rest = after_colon.trim_start();
                if let Some(after_quote) = rest.strip_prefix('"') {
                    if let Some(end) = after_quote.find('"') {
                        let id = &after_quote[..end];
                        if !id.is_empty() {
                            return Some(id.to_string());
                        }
                    }
                }
            }
        }

        // Pattern 2c: opencode JSON events carry the harness session id on
        // `"sessionID"` (every event line: step_start/text/tool_use/
        // step_finish/error). This is the resume key for an opencode job
        // (`--session <id>`), captured like an antigravity/claude conversation id so
        // `retry` / resume reuse the same `conversation_id` field.
        if let Some(pos) = line.find("\"sessionID\"") {
            let rest = line[pos + "\"sessionID\"".len()..].trim_start();
            if let Some(after_colon) = rest.strip_prefix(':') {
                let rest = after_colon.trim_start();
                if let Some(after_quote) = rest.strip_prefix('"') {
                    if let Some(end) = after_quote.find('"') {
                        let id = &after_quote[..end];
                        if !id.is_empty() {
                            return Some(id.to_string());
                        }
                    }
                }
            }
        }

        // Pattern 3: Early antigravity notice emitted before first turn completes:
        // "Forwarding user message to conversation <id>"
        // Real antigravity format: "Forwarding user message to conversation %s (items=%d, media=%d)"
        if let Some(pos) = line.find("Forwarding user message to conversation ") {
            let rest = line[pos + "Forwarding user message to conversation ".len()..].trim();
            let token = rest.split_whitespace().next().unwrap_or("");
            let clean = token.trim_matches(|c: char| !c.is_ascii_alphanumeric() && c != '-');
            if !clean.is_empty() {
                return Some(clean.to_string());
            }
        }

        // Pattern 4: Robust fallback: any UUID-v4-shaped token appearing anywhere on a line
        // containing "conversation" case-insensitively.
        if line.to_ascii_lowercase().contains("conversation") {
            if let Some(uuid) = find_uuid_in_line(line) {
                return Some(uuid);
            }
        }
    }
    None
}

/// Returns all job records from the state database, optionally filtered by
/// project name, sorted newest first.
pub fn list_jobs(state_root: &Path, project_filter: Option<&str>) -> Result<Vec<JobMetadata>> {
    let db = crate::state::StateDb::open(state_root)?;
    db.jobs().list(project_filter)
}

/// Returns the idempotency key persisted for each job that has one, keyed by
/// job id. The controller sets the key to the UID of the Job CR that submitted
/// the job, so a worker job can be matched back to its Job CR even before
/// `status.jobId` is written. Only jobs that have a key are returned; the map
/// is empty when none do (older workers / jobs started without a key).
pub fn list_idempotency_keys(
    state_root: &Path,
) -> Result<std::collections::HashMap<String, String>> {
    let db = crate::state::StateDb::open(state_root)?;
    db.jobs().idempotency_keys()
}

/// The effective max-runtime limit for a job: the per-job value wins over
/// the server-wide default; when neither is set there is NO limit (both
/// default to `None` -- a limit only ever exists when explicitly set).
pub fn effective_max_runtime(
    per_job: Option<Duration>,
    server_default: Option<Duration>,
) -> Option<Duration> {
    per_job.or(server_default)
}

/// The absolute deadline at which a job exceeds its max runtime: the
/// attempt's recorded start time plus the effective limit. `None` when the
/// job has no limit or no recorded start time (rows without a start time
/// never expire).
pub fn max_runtime_deadline(
    started_at: Option<DateTime<Utc>>,
    limit: Option<Duration>,
) -> Option<DateTime<Utc>> {
    Some(started_at? + limit?)
}

/// `true` when the job's max runtime has been exceeded: it has a limit, a
/// recorded start time, and the deadline is now in the past.
pub fn max_runtime_exceeded(
    started_at: Option<DateTime<Utc>>,
    limit: Option<Duration>,
    now: DateTime<Utc>,
) -> bool {
    match max_runtime_deadline(started_at, limit) {
        Some(deadline) => now >= deadline,
        None => false,
    }
}

/// Pure enforcement DECISION: given a job's current status, its attempt start
/// anchor, its max-runtime limit, and the current time, SHOULD the server
/// terminate it for exceeding its max runtime?
///
/// `true` only when ALL of the following hold:
///   * the job is currently `Running` (terminal/other states are never
///     terminated here -- they already have a final status),
///   * the job HAS a limit (`None` limit = unbounded = never, by definition),
///   * the deadline (`started_at + limit`) is at or behind `now`.
///
/// Intentionally pure (no I/O, no DB): the periodic server scan
/// ([`crate::core::max_runtime::enforce_once`]) calls this to decide, then performs
/// the actual termination through the shared `kill` path. Unit-tested in
/// isolation because it is the whole "should we kill?" policy.
pub fn max_runtime_kill_due(
    status: JobStatus,
    started_at: Option<DateTime<Utc>>,
    limit: Option<Duration>,
    now: DateTime<Utc>,
) -> bool {
    if status != JobStatus::Running {
        return false;
    }
    max_runtime_exceeded(started_at, limit, now)
}

/// Time remaining until the job's max runtime deadline; `None` when the job
/// has no deadline (no limit, no start time) or it has already passed.
pub fn max_runtime_remaining(
    started_at: Option<DateTime<Utc>>,
    limit: Option<Duration>,
    now: DateTime<Utc>,
) -> Option<Duration> {
    let deadline = max_runtime_deadline(started_at, limit)?;
    let remaining = deadline - now;
    // `remaining <= 0` (not yet started relative to now, or already past the
    // deadline) yields `None`; any positive remainder is returned.
    if remaining.num_nanoseconds().map(|n| n > 0).unwrap_or(false) {
        Some(remaining)
    } else {
        None
    }
}

/// Human form of a max-runtime duration for `status`/`start` output
/// (`30s`, `5m 10s`, `2h 5m`; days for >= 24h).
pub fn format_max_runtime(d: &Duration) -> String {
    let total = d.num_seconds().max(0);
    if total < 60 {
        format!("{total}s")
    } else if total < 3600 {
        format!("{}m {}s", total / 60, total % 60)
    } else if total < 86400 {
        format!("{}h {}m", total / 3600, (total % 3600) / 60)
    } else {
        format!("{}d {}h", total / 86400, (total % 86400) / 3600)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::collections::HashSet;

    #[test]
    fn test_permission_denied_hint_on_permission_error() {
        let io_err = std::io::Error::from(std::io::ErrorKind::PermissionDenied);
        let err = anyhow::Error::new(io_err).context("Failed to create log directory");
        let hint = permission_denied_hint(&err, Path::new("/data/sessions/logs"))
            .expect("expected hint for PermissionDenied");
        assert!(hint.contains("/data/sessions/logs"));
        assert!(hint.contains("podSecurityContext.fsGroup"));
    }

    #[test]
    fn test_permission_denied_hint_none_for_other_error() {
        let io_err = std::io::Error::from(std::io::ErrorKind::NotFound);
        let err = anyhow::Error::new(io_err).context("Failed to create log directory");
        assert!(permission_denied_hint(&err, Path::new("/data/sessions/logs")).is_none());
    }

    #[test]
    fn run_ids_have_twelve_hex_characters_and_differ() {
        let ids: HashSet<String> = (0..1000).map(|_| generate_run_id()).collect();
        assert_eq!(ids.len(), 1000);
        for id in &ids {
            assert!(id.len() == 12 && looks_like_run_id(id), "{id}");
        }
        assert!(looks_like_run_id("ece71e51"), "an id of an earlier release");
        for name in [
            "ece71e5",
            "ece71e51a",
            "ECE71E51",
            "homelab1",
            "ece71e51a04g",
        ] {
            assert!(!looks_like_run_id(name), "{name}");
        }
        assert_eq!(job_branch("ece71e51a04b"), "job/ece71e51a04b");
    }

    #[test]
    fn test_status_determination_signals() {
        // Case 1: Exit code 0 with structured SUCCESS line -> Done
        let status = determine_status_from_signals(
            Some(0),
            r#"{"conversation_id":"c1","status":"SUCCESS","response":"All tests passed."}"#,
        );
        assert_eq!(status, JobStatus::Done);

        // Case 2: Exit code 1 with structured ERROR line -> Failed
        let status = determine_status_from_signals(
            Some(1),
            r#"{"conversation_id":"c1","status":"ERROR","error":"file not found"}"#,
        );
        assert_eq!(status, JobStatus::Failed);

        // Case 3: Exit code 0 but empty log -> Incomplete (exited cleanly
        // without ever producing a structured SUCCESS with response text)
        let status = determine_status_from_signals(Some(0), "");
        assert_eq!(status, JobStatus::Incomplete);

        // Case 4: Process disappeared without exit code and no structured status -> SelfTerminated
        let status = determine_status_from_signals(None, "Starting tool execution...");
        assert_eq!(status, JobStatus::SelfTerminated);

        // Case 5: Process disappeared without exit code but structured SUCCESS line present -> Done
        let status = determine_status_from_signals(
            None,
            r#"{"conversation_id":"c1","status":"SUCCESS","response":"File saved."}"#,
        );
        assert_eq!(status, JobStatus::Done);

        // Case 6: Process disappeared without exit code but structured ERROR line present -> Failed
        let status = determine_status_from_signals(
            None,
            r#"{"conversation_id":"c1","status":"ERROR","error":"git connection refused"}"#,
        );
        assert_eq!(status, JobStatus::Failed);

        // Case 7: Signal 137 (SIGKILL) with no error explanation -> SelfTerminated
        let status = determine_status_from_signals(Some(137), "Running background build...");
        assert_eq!(status, JobStatus::SelfTerminated);

        // Case 8: Exit code 0, non-empty log with progress narration but no structured status line -> Incomplete
        let progress_log = "Running tests with go test -race ./...\nRunning background task...\nChecking compiler output...";
        let status = determine_status_from_signals(Some(0), progress_log);
        assert_eq!(status, JobStatus::Incomplete);
    }
    #[test]
    fn test_final_response_leaked_tool_markup_is_not_done() {
        // A structured SUCCESS whose response text carried leaked tool-call
        // markup is never Done: the model emitted an internal template
        // fragment instead of a conclusion. It classifies Incomplete (exit 0,
        // no other terminal signal) so a corrective follow-up is offered.
        let cases = [
            // DSML block
            r#"{"status":"SUCCESS","response":"<dsml><parameter name=\"path\">x</parameter></dsml>"}"#,
            // antml invoke tag
            r#"{"status":"SUCCESS","response":"I will <antml:invoke name=\"bash\">ls</antml:invoke> now"}"#,
            // antml parameter tag
            r#"{"status":"SUCCESS","response":"<antml:parameter name=\"cmd\">ls</antml:parameter>"}"#,
            // generic invoke close
            r#"{"status":"SUCCESS","response":"</invoke> leftover closing tag"}"#,
            // will-call-a-tool announcement without an actual tool call
            r#"{"status":"SUCCESS","response":"I will now call the bash tool to list files"}"#,
        ];
        for log in cases {
            assert_eq!(
                determine_status_from_signals(Some(0), log),
                JobStatus::Incomplete,
                "leaked tool-call markup must not be Done: {log}"
            );
        }

        // Sanity: a normal complete SUCCESS response is still Done.
        let clean = r#"{"status":"SUCCESS","response":"Done: tests pass."}"#;
        assert_eq!(
            determine_status_from_signals(Some(0), clean),
            JobStatus::Done
        );
        for clean in [
            "I called the bash tool and it returned the listing.",
            "The parser now drops `<invoke name=\"x\">` and `</invoke>`.",
            "Example:\n```xml\n<tool_call>\n```\nAll tests pass.",
            "Next time I will call the release tool first.\nAll tests pass.",
        ] {
            assert!(!final_response_has_leaked_tool_markup(clean), "{clean}");
        }
    }
    #[test]
    fn test_status_incomplete_and_quota_exhausted() {
        // SUCCESS with empty response, exit 0 -> Incomplete (NOT Done)
        let empty_response = r#"{"conversation_id":"c1","status":"SUCCESS","response":""}"#;
        assert_eq!(
            determine_status_from_signals(Some(0), empty_response),
            JobStatus::Incomplete,
            "SUCCESS with empty response must not count as Done"
        );
        // Whitespace-only response -> Incomplete
        let ws_response = r#"{"status":"SUCCESS","response":"  \n"}"#;
        assert_eq!(
            determine_status_from_signals(Some(0), ws_response),
            JobStatus::Incomplete
        );
        // SUCCESS with empty response, no exit code recorded -> SelfTerminated
        // (process outcome unknown; not a clean exit)
        assert_eq!(
            determine_status_from_signals(None, empty_response),
            JobStatus::SelfTerminated
        );

        // Quota signals -> QuotaExhausted regardless of exit code or shape
        let quota_grpc = "upstream error: grpc: RESOURCE_EXHAUSTED: monthly spend limit exceeded";
        assert_eq!(
            determine_status_from_signals(Some(1), quota_grpc),
            JobStatus::QuotaExhausted
        );
        let quota_error_json =
            r#"{"status":"ERROR","error":"429 Too Many Requests: rate limit exceeded"}"#;
        assert_eq!(
            determine_status_from_signals(Some(0), quota_error_json),
            JobStatus::QuotaExhausted,
            "quota signal in an ERROR line must be classified as QuotaExhausted, not Failed"
        );
        assert_eq!(
            determine_status_from_signals(Some(137), "request rejected: quota exceeded"),
            JobStatus::QuotaExhausted,
            "quota signal must beat the 137/143 SelfTerminated fallback"
        );
        assert_eq!(
            determine_status_from_signals(
                Some(137),
                "[agent-run:ctl] request rejected: quota exceeded"
            ),
            JobStatus::QuotaExhausted,
            "control-plane quota signal must beat the 137/143 SelfTerminated fallback"
        );

        // A complete SUCCESS with response text wins over quota text elsewhere
        // in the log (e.g. quota error hit earlier in the run, retried fine).
        let recovered =
            "[agent-run:ctl] upstream: rate limit exceeded, retrying...\n{\"status\":\"SUCCESS\",\"response\":\"done ok\"}";
        assert_eq!(
            determine_status_from_signals(Some(0), recovered),
            JobStatus::Done
        );

        // has_quota_exhaustion_signal unit behavior
        assert!(has_quota_exhaustion_signal(
            "got grpc.status=RESOURCE_EXHAUSTED back"
        ));
        assert!(has_quota_exhaustion_signal(
            "You have exceeded your quota for this month."
        ));
        assert!(has_quota_exhaustion_signal(
            "[agent-run:ctl] You have exceeded your quota for this month."
        ));
        assert!(!has_quota_exhaustion_signal(
            "All tests passed. No problems found."
        ));
    }

    #[test]
    fn test_status_pending_background_task_override() {
        // Regression: a real complete SUCCESS with a substantive response and
        // no background-task marker must still be Done.
        let complete_success = r#"
Running integration tests...
{"conversation_id":"conv-789","status":"SUCCESS","response":"All tests passed, changes committed to the branch.","duration_seconds":12.34,"num_turns":3,"usage":{"input_tokens":50000,"output_tokens":1200,"total_tokens":51200}}
"#;
        assert_eq!(
            determine_status_from_signals(Some(0), complete_success),
            JobStatus::Done,
            "complete SUCCESS without the background-task marker must still be Done"
        );
        assert_eq!(
            determine_status_from_signals(None, complete_success),
            JobStatus::Done,
            "complete SUCCESS without the background-task marker must still be Done (None exit code)"
        );

        // antigravity cut the turn off with a background task still pending: the
        // non-empty "will wait" response must NOT count as Done.
        let bg_task_log = r#"
Kicking off the long build in the background...
terminating 1 background task(s) on exit
{"conversation_id":"conv-789","status":"SUCCESS","response":"The build is running in the background, I will wait for it and report the result.","duration_seconds":8.1,"num_turns":2,"usage":{"input_tokens":40000,"output_tokens":800,"total_tokens":40800}}
"#;
        assert_eq!(
            determine_status_from_signals(Some(0), bg_task_log),
            JobStatus::Incomplete,
            "SUCCESS with a 'will wait' response plus the background-task cutoff signal must be Incomplete, not Done"
        );
        assert_eq!(
            determine_status_from_signals(None, bg_task_log),
            JobStatus::Incomplete,
            "background-task cutoff signal must force Incomplete even without a recorded exit code"
        );

        // Marker unit behavior: wording variance, and no false positives.
        assert!(has_pending_background_task_signal(
            "terminating 1 background task(s) on exit"
        ));
        assert!(has_pending_background_task_signal(
            "Terminating 3 background tasks on exit"
        ));
        assert!(has_pending_background_task_signal(
            "terminated background task on exit"
        ));
        assert!(!has_pending_background_task_signal(
            "Running background task..."
        ));
        assert!(!has_pending_background_task_signal(
            "terminating the docker daemon gracefully\nRunning background task for the build..."
        ));
        // "on exit" must be required, not optional: a genuinely completed
        // turn whose own response text happens to mention both other words
        // (describing work it just did, not antigravity's own exit notice) must not
        // false-trigger. Single-line because the structured JSON response is
        // itself emitted as one line -- exactly where this false positive
        // would actually occur.
        assert!(!has_pending_background_task_signal(
            r#"{"status":"SUCCESS","response":"Terminating background tasks is now handled cleanly."}"#
        ));

        // Quota exhaustion is the more actionable signal and wins when both
        // are present.
        let quota_bg_log =
            "upstream: rate limit exceeded\nterminating 1 background task(s) on exit\n{\"status\":\"SUCCESS\",\"response\":\"I will wait for the retry\"}";
        assert_eq!(
            determine_status_from_signals(Some(0), quota_bg_log),
            JobStatus::QuotaExhausted,
            "quota signal must win over the background-task cutoff signal"
        );
    }

    #[test]
    fn test_status_background_task_notice_quoted_in_structured_json() {
        // Regression (false positive 2026-09-30): a job that finished
        // normally with a complete structured SUCCESS was demoted to
        // Incomplete because the antigravity notice "terminating N background
        // task(s) on exit" appeared only as a QUOTE inside the `response`
        // text of the structured JSON result line -- the review answer was
        // explaining that bug. The notice match must be anchored to antigravity's
        // own plain-text exit notice, not narrative text (even text
        // embedded inside a JSON line).
        let quoted_in_success = r#"
Reviewing the agent's logs...
{"conversation_id":"conv-fp260930","status":"SUCCESS","response":"Fixed the job status classification. The notice (\"terminating 1 background task(s) on exit\") was matched even when the agent's own answer quoted it while explaining the bug; the fix anchors the match to antigravity's plain-text exit notice, so this completed run is now classified Done.","duration_seconds":74.2,"num_turns":9,"usage":{"input_tokens":120000,"output_tokens":3400,"total_tokens":123400}}
"#;
        assert!(
            !has_pending_background_task_signal(quoted_in_success),
            "the notice quoted inside the structured SUCCESS response must not false-trigger"
        );
        assert_eq!(
            determine_status_from_signals(Some(0), quoted_in_success),
            JobStatus::Done,
            "complete SUCCESS whose response QUOTES the notice must be Done, not Incomplete"
        );
        assert_eq!(
            determine_status_from_signals(None, quoted_in_success),
            JobStatus::Done,
            "complete SUCCESS whose response QUOTES the notice must be Done (None exit code)"
        );

        // But antigravity's own plain-text notice is still the cutoff signal: notice
        // line followed by a SUCCESS JSON line must remain Incomplete.
        let notice_then_success = "terminating 1 background task(s) on exit\n{\"conversation_id\":\"conv-789\",\"status\":\"SUCCESS\",\"response\":\"The build is running in the background, I will wait for it and report the result.\"}";
        assert!(has_pending_background_task_signal(notice_then_success));
        assert_eq!(
            determine_status_from_signals(Some(0), notice_then_success),
            JobStatus::Incomplete,
            "antigravity's own plain-text notice must still force Incomplete over the SUCCESS"
        );

        // And a quote inside an ERROR JSON line must not flip a Failed job
        // into Incomplete.
        let quoted_in_error = "{\"conversation_id\":\"conv-err\",\"status\":\"ERROR\",\"error\":\"panic: the log said (\\\"terminating 1 background task(s) on exit\\\") before the process died\"}";
        assert!(
            !has_pending_background_task_signal(quoted_in_error),
            "the notice quoted inside the structured ERROR response must not false-trigger"
        );
        assert_eq!(
            determine_status_from_signals(Some(1), quoted_in_error),
            JobStatus::Failed,
            "ERROR json with a quoted notice must be Failed, not Incomplete"
        );
    }

    #[test]
    fn test_extract_final_response() {
        let log = format!(
            "line one\n{}\nnoise\n{}",
            r#"{"status":"SUCCESS","response":"first answer"}"#,
            r#"{"conversation_id":"c2","status":"SUCCESS","response":"second answer"}"#
        );
        assert_eq!(
            extract_final_response(&log).as_deref(),
            Some("second answer")
        );
        // Missing response field -> empty string (line is still recognized)
        assert_eq!(
            extract_final_response(r#"{"status":"SUCCESS"}"#).as_deref(),
            Some("")
        );
        // No recognized line -> None
        assert_eq!(extract_final_response("no json here"), None);
        // Final recognized line is ERROR -> its (absent) response, not the earlier success
        let log2 = r#"{"status":"SUCCESS","response":"ok"}
{"status":"ERROR","error":"boom"}"#;
        assert_eq!(extract_final_response(log2).as_deref(), Some(""));
        // Unrecognized status values are skipped
        assert_eq!(
            extract_final_response(
                r#"{"status":"processing"}
{"status":"SUCCESS","response":"real"}"#
            )
            .as_deref(),
            Some("real")
        );
    }

    #[test]
    fn test_extract_final_response_error_carries_response() {
        // The terminal ERROR line carries a complete `response`: it must be
        // surfaced, not discarded (the incident behind fixing BUG 1).
        let log = r##"{"conversation_id":"c1","status":"ERROR","response":"# Research Report\nfull body","error":"API error (attempt 1): UNAVAILABLE (code 503): The service is currently unavailable.","duration_seconds":397.8,"num_turns":1}
"##;
        assert_eq!(
            extract_final_response(log).as_deref(),
            Some("# Research Report\nfull body")
        );

        // A later SUCCESS line is superseded by a terminal ERROR line: the
        // final recognized line is the ERROR one, and its response wins.
        let log2 = r#"{"status":"SUCCESS","response":"earlier ok"}
{"status":"ERROR","response":"captured before the 5xx","error":"503 unavailable"}"#;
        assert_eq!(
            extract_final_response(log2).as_deref(),
            Some("captured before the 5xx")
        );

        // Empty response field on the ERROR line -> empty string (field
        // present but blank), still a recognized line.
        assert_eq!(
            extract_final_response(r#"{"status":"ERROR","response":"","error":"boom"}"#).as_deref(),
            Some("")
        );

        // Missing response field on the ERROR line -> empty string as well.
        assert_eq!(
            extract_final_response(r#"{"status":"ERROR","error":"boom"}"#).as_deref(),
            Some("")
        );
    }

    #[test]
    fn test_status_still_failed_when_error_carries_response() {
        // Carrying a complete response on a terminal ERROR line must NOT
        // promote the job to Done: the status variant is still `Failed`
        // regardless of exit code.
        let err_with_response = r#"{"conversation_id":"c1","status":"ERROR","response":"full body","error":"503 unavailable"}"#;
        assert_eq!(
            determine_status_from_signals(Some(0), err_with_response),
            JobStatus::Failed,
            "ERROR with a complete response is still Failed (exit 0)"
        );
        assert_eq!(
            determine_status_from_signals(Some(1), err_with_response),
            JobStatus::Failed,
            "ERROR with a complete response is still Failed (exit 1)"
        );
        assert_eq!(
            determine_status_from_signals(None, err_with_response),
            JobStatus::Failed,
            "ERROR with a complete response is still Failed (no exit code)"
        );
    }

    #[test]
    fn test_determine_status_no_misclassification_from_model_narrative() {
        // 1. Model text contains "Error: ..." or "failed to ..." in its analysis,
        // but the structured status is SUCCESS.
        let code_review_success = r#"
Reviewing codebase...
Line 42: Error: potential null pointer dereference found in function parse_config().
Build failed to link with libssl.
{"conversation_id":"conv-123","status":"SUCCESS","response":"Code review complete. Found 1 issue.","duration_seconds":2.5,"num_turns":1}
"#;
        assert_eq!(
            determine_status_from_signals(Some(0), code_review_success),
            JobStatus::Done,
            "Log with model output containing 'Error:' must NOT be misclassified as Failed when structured status is SUCCESS"
        );
        assert_eq!(
            determine_status_from_signals(None, code_review_success),
            JobStatus::Done,
            "Log with model output containing 'Error:' must NOT be misclassified as Failed when structured status is SUCCESS (None exit code)"
        );

        // 2. Model text contains "completed successfully" in narrative,
        // but the structured status is ERROR.
        let narrative_with_failure = r#"
Starting deployment...
Step 1 completed successfully.
Step 2 completed successfully.
{"conversation_id":"conv-456","status":"ERROR","error":"Deployment failed at step 3","duration_seconds":5.0,"num_turns":2}
"#;
        assert_eq!(
            determine_status_from_signals(Some(1), narrative_with_failure),
            JobStatus::Failed,
            "Log with model output containing 'completed successfully' must NOT be misclassified as Done when structured status is ERROR"
        );
        assert_eq!(
            determine_status_from_signals(None, narrative_with_failure),
            JobStatus::Failed,
            "Log with model output containing 'completed successfully' must NOT be misclassified as Done when structured status is ERROR (None exit code)"
        );

        // 3. Raw unstructured text with "Error:" or "completed successfully" without any structured JSON
        // should NOT be treated as structured Done or Failed.
        let unstructured_text =
            "I analyzed the repo and completed successfully without any problem.";
        assert_eq!(
            determine_status_from_signals(Some(0), unstructured_text),
            JobStatus::Incomplete,
            "Exit 0 with unstructured text should be Incomplete (clean exit, no complete SUCCESS)"
        );
        // With no exit code recorded the process outcome is unknown -> SelfTerminated
        assert_eq!(
            determine_status_from_signals(None, unstructured_text),
            JobStatus::SelfTerminated
        );
    }

    #[test]
    fn test_extract_conversation_id() {
        let log_sample = r#"
2026-09-23T10:00:00Z INFO antigravity: starting
Conversation ID: 29376801-94e5-48b6-9c02-f7a10b6d32b1
{"status":"ok"}
"#;
        assert_eq!(
            extract_conversation_id(log_sample),
            Some("29376801-94e5-48b6-9c02-f7a10b6d32b1".to_string())
        );

        let json_sample = r#"{"type":"init","conversation_id":"conv-abc-123","agent":"test"}"#;
        assert_eq!(
            extract_conversation_id(json_sample),
            Some("conv-abc-123".to_string())
        );
    }

    #[test]
    fn test_extract_conversation_id_real_antigravity_json_output() {
        // Real success JSON output from antigravity
        let success_json = r#"{"conversation_id":"9fa0bf8a-807e-4cb8-838a-f52a724e532c","status":"SUCCESS","response":"Hello there, friend!\n","duration_seconds":3.6133411730000002,"num_turns":1,"usage":{"input_tokens":11849,"output_tokens":219,"thinking_tokens":214,"cache_read_tokens":0,"total_tokens":12068}}"#;
        assert_eq!(
            extract_conversation_id(success_json),
            Some("9fa0bf8a-807e-4cb8-838a-f52a724e532c".to_string()),
            "Success line must extract the exact conversation ID"
        );

        // Real error JSON output from antigravity with empty conversation_id
        let error_json = r#"{"conversation_id":"","status":"ERROR","response":"","error":"authentication failed or timed out","duration_seconds":0,"num_turns":0,"usage":{"input_tokens":0,"output_tokens":0,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":0}}"#;
        assert_eq!(
            extract_conversation_id(error_json),
            None,
            "Error line with empty conversation_id must return None"
        );
    }

    #[test]
    fn test_extract_conversation_id_early_forwarding_line() {
        // Job killed before first turn completes produces only the early line:
        // no "Conversation ID:" and no JSON status output.
        let early_log =
            "Forwarding user message to conversation 8900031f-fe31-4dea-95e9-0f0f89ba8929\n";
        assert_eq!(
            extract_conversation_id(early_log),
            Some("8900031f-fe31-4dea-95e9-0f0f89ba8929".to_string()),
            "Early forwarding line must extract the exact conversation ID"
        );

        // Also handles variations with timestamp, brackets, punctuation, or 'conversation:'
        let early_log_prefixed = "2026-09-25T04:20:00Z INFO [antigravity] Forwarding user message to conversation 29376801-94e5-48b6-9c02-f7a10b6d32b1...\nProcess terminated with signal SIGTERM";
        assert_eq!(
            extract_conversation_id(early_log_prefixed),
            Some("29376801-94e5-48b6-9c02-f7a10b6d32b1".to_string()),
            "Prefixed early forwarding line with trailing dots must extract clean ID"
        );
    }

    #[test]
    fn test_strip_ansi_escapes() {
        assert_eq!(strip_ansi_escapes("plain text"), "plain text");
        assert_eq!(
            strip_ansi_escapes("\x1b[32mgreen text\x1b[0m"),
            "green text"
        );
        assert_eq!(
            strip_ansi_escapes("\x1b[1;31;42mbold red on green\x1b[0m"),
            "bold red on green"
        );
        assert_eq!(strip_ansi_escapes("\x1b[2K\x1b[1Acleared"), "cleared");
        assert_eq!(
            strip_ansi_escapes("\x1b]0;Title\x07window title"),
            "window title"
        );
    }

    #[test]
    fn test_extract_conversation_id_real_antigravity_wording_and_ansi() {
        // Real literal format string and line from antigravity binary / cli.log:
        // "Forwarding user message to conversation %s (items=%d, media=%d)"
        let real_line = "I0923 12:01:03.585938       1 conversation_manager.go:699] Forwarding user message to conversation 9b9e1255-014d-4eff-9db9-a2979b17e900 (items=1, media=0)\n";
        assert_eq!(
            extract_conversation_id(real_line),
            Some("9b9e1255-014d-4eff-9db9-a2979b17e900".to_string()),
            "Real antigravity log line format must extract conversation UUID"
        );

        // Line with ANSI color codes wrapping the phrase and conversation ID
        let ansi_wrapped = "\x1b[32mI0923 12:01:03.585938 1 conversation_manager.go:699]\x1b[0m \x1b[1mForwarding user message to conversation\x1b[0m \x1b[36m9b9e1255-014d-4eff-9db9-a2979b17e900\x1b[0m (items=1, media=0)\n";
        assert_eq!(
            extract_conversation_id(ansi_wrapped),
            Some("9b9e1255-014d-4eff-9db9-a2979b17e900".to_string()),
            "ANSI escape codes must be stripped before matching"
        );

        // Different phrasing: "Forwarding request to conversation"
        let request_phrasing = "2026-09-25T10:00:00Z Forwarding request to conversation 9b9e1255-014d-4eff-9db9-a2979b17e900";
        assert_eq!(
            extract_conversation_id(request_phrasing),
            Some("9b9e1255-014d-4eff-9db9-a2979b17e900".to_string()),
            "Broadened match must handle 'Forwarding request to conversation'"
        );

        // Different phrasing: "Forwarding message to conversation"
        let message_phrasing =
            "Forwarding message to conversation 9b9e1255-014d-4eff-9db9-a2979b17e900";
        assert_eq!(
            extract_conversation_id(message_phrasing),
            Some("9b9e1255-014d-4eff-9db9-a2979b17e900".to_string()),
            "Broadened match must handle 'Forwarding message to conversation'"
        );

        // Print mode log line from session.go:
        let print_mode_log = "session.go:177] Print mode: conversation=9b9e1255-014d-4eff-9db9-a2979b17e900, sending message";
        assert_eq!(
            extract_conversation_id(print_mode_log),
            Some("9b9e1255-014d-4eff-9db9-a2979b17e900".to_string()),
            "Print mode conversation assignment must extract UUID"
        );

        // Server created conversation line:
        let created_conv_log =
            "server.go:1239] Created conversation 9b9e1255-014d-4eff-9db9-a2979b17e900";
        assert_eq!(
            extract_conversation_id(created_conv_log),
            Some("9b9e1255-014d-4eff-9db9-a2979b17e900".to_string()),
            "Created conversation log line must extract UUID"
        );
    }

    #[test]
    fn test_determine_status_real_json_and_setfacl_warnings() {
        let success_json = r#"{"conversation_id":"9fa0bf8a-807e-4cb8-838a-f52a724e532c","status":"SUCCESS","response":"Hello there, friend!\n","duration_seconds":3.6133411730000002,"num_turns":1,"usage":{"input_tokens":11849,"output_tokens":219,"thinking_tokens":214,"cache_read_tokens":0,"total_tokens":12068}}"#;
        let error_json = r#"{"conversation_id":"","status":"ERROR","response":"","error":"authentication failed or timed out","duration_seconds":0,"num_turns":0,"usage":{"input_tokens":0,"output_tokens":0,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":0}}"#;

        let mut setfacl_lines = String::new();
        for i in 0..30 {
            setfacl_lines.push_str(&format!(
                "setfacl: /path/to/file_{}.txt: Operation not supported\n",
                i
            ));
        }

        let mixed_success_log = format!("{}{}\n", setfacl_lines, success_json);
        let mixed_error_log = format!("{}{}\n", setfacl_lines, error_json);

        // Success JSON with setfacl warnings -> Done
        assert_eq!(
            determine_status_from_signals(Some(0), &mixed_success_log),
            JobStatus::Done,
            "Log with setfacl warnings followed by success JSON must resolve to Done with exit code 0"
        );
        assert_eq!(
            determine_status_from_signals(None, &mixed_success_log),
            JobStatus::Done,
            "Log with setfacl warnings followed by success JSON and None exit code must resolve to Done"
        );

        // Error JSON with setfacl warnings -> Failed
        assert_eq!(
            determine_status_from_signals(Some(0), &mixed_error_log),
            JobStatus::Failed,
            "Log with setfacl warnings followed by error JSON must resolve to Failed even if exit code is 0"
        );
        assert_eq!(
            determine_status_from_signals(Some(1), &mixed_error_log),
            JobStatus::Failed,
            "Log with setfacl warnings followed by error JSON and non-zero exit code must resolve to Failed"
        );
        assert_eq!(
            determine_status_from_signals(None, &mixed_error_log),
            JobStatus::Failed,
            "Log with setfacl warnings followed by error JSON and None exit code must resolve to Failed"
        );
    }

    #[test]
    fn test_job_metadata_load_missing_job_returns_clear_error() {
        let temp_dir = tempfile::tempdir().unwrap();
        let err = JobMetadata::load(temp_dir.path(), "nonexistent123").unwrap_err();
        let msg = err.to_string();
        assert!(msg.contains("No such job found: 'nonexistent123'"));
        assert!(msg.contains("no job record in"));
    }

    #[test]
    fn test_job_metadata_load_corrupt_db_returns_clear_error() {
        let temp_dir = tempfile::tempdir().unwrap();
        // Overwrite the state database with garbage to simulate a corrupt/truncated file.
        fs::write(
            state_db_path(temp_dir.path()),
            "this is definitely not a sqlite database",
        )
        .unwrap();

        let err = JobMetadata::load(temp_dir.path(), "corruptjob1").unwrap_err();
        let msg = err.to_string();
        assert!(msg.contains("Failed to enable WAL journal mode on state database at"));
        assert!(msg.contains("state.sqlite"));
    }

    #[test]
    fn test_list_jobs_sorted_newest_first_and_filtered() {
        let temp_dir = tempfile::tempdir().unwrap();
        for (i, (id, project)) in [
            ("job-a", "proj-x"),
            ("job-b", "proj-y"),
            ("job-c", "proj-x"),
        ]
        .iter()
        .enumerate()
        {
            let base = make_test_metadata(id, project, 0);
            // Spread timestamps so ordering is unambiguous.
            let meta = JobMetadata {
                created_at: Utc::now() - chrono::Duration::seconds(i as i64 * 100),
                ..base
            };
            meta.save(temp_dir.path()).unwrap();
        }

        let all = list_jobs(temp_dir.path(), None).unwrap();
        let ids: Vec<&str> = all.iter().map(|m| m.job_id.as_str()).collect();
        assert_eq!(ids, vec!["job-a", "job-b", "job-c"]);

        let filtered = list_jobs(temp_dir.path(), Some("proj-x")).unwrap();
        let ids: Vec<&str> = filtered.iter().map(|m| m.job_id.as_str()).collect();
        assert_eq!(ids, vec!["job-a", "job-c"]);

        // A fresh state root yields an empty list, not an error.
        let fresh = tempfile::tempdir().unwrap();
        assert!(list_jobs(fresh.path(), None).unwrap().is_empty());
    }

    #[test]
    fn test_job_metadata_save_load_round_trip() {
        let temp_dir = tempfile::tempdir().unwrap();
        let meta = JobMetadata {
            job_id: "roundtrip".to_string(),
            project: "testproj".to_string(),
            prompt: "do something".to_string(),
            resolved_prompt: "do something with --config".to_string(),
            model: Some("model-x".to_string()),
            effort: Some("high".to_string()),
            sandbox: true,
            mode: "accept-edits".to_string(),
            add_dirs: vec![PathBuf::from("/data/a"), PathBuf::from("/data/b")],
            print_timeout: Some("2h".to_string()),
            created_at: Utc::now(),
            worktree_path: PathBuf::from("/workspace/wt"),
            branch: "job/roundtrip".to_string(),
            base_ref: "main".to_string(),
            conversation_id: Some("conv-123".to_string()),
            retry_count: 3,
            pid: Some(12345),
            exit_code: None,
            status: Some(JobStatus::Running),
            hindsight: Some(true),
            auto_recall: Some(false),
            auto_retain: Some(true),
            retry_prompt: None,
            read_only: true,
            external_worktree: false,
            pid_start_time: Some(67890),
            hindsight_bank: Some("custom-bank".to_string()),
            proxy: Some("http://proxy.example.com:8080".to_string()),
            max_runtime: None,
            started_at: None,
            hindsight_query: Some("remember the migration".to_string()),
            hindsight_turn_sync: None,
            compact_before_retry: None,
            sandbox_info: Some(crate::sandbox::SandboxInfo {
                backend: "gvisor".to_string(),
                runtime: "gvisor".to_string(),
                policy_path: "/tmp/roundtrip.policy.json".to_string(),
            }),
            engine: Some("claude-code".to_string()),
            finished_at: None,

            forked_from: None,
            continuation_count: 0,
            reason: None,
        };

        meta.save(temp_dir.path()).unwrap();
        assert!(state_db_path(temp_dir.path()).exists());

        let loaded = JobMetadata::load(temp_dir.path(), "roundtrip").unwrap();
        assert_eq!(loaded, meta);

        // Re-saving (as runner does when recording PID/exit code) updates the row in place.
        let updated = JobMetadata {
            exit_code: Some(0),
            status: Some(JobStatus::Done),
            ..meta.clone()
        };
        updated.save(temp_dir.path()).unwrap();
        let reloaded = JobMetadata::load(temp_dir.path(), "roundtrip").unwrap();
        assert_eq!(reloaded.exit_code, Some(0));
        assert_eq!(reloaded.status, Some(JobStatus::Done));
        assert_eq!(reloaded.job_id, "roundtrip");
        // Still exactly one row.
        assert_eq!(list_jobs(temp_dir.path(), None).unwrap().len(), 1);
    }

    #[test]
    fn test_job_reason_round_trips() {
        let temp_dir = tempfile::tempdir().unwrap();
        let mut meta = make_test_metadata("reason1", "p", 0);
        meta.status = Some(JobStatus::Failed);
        meta.exit_code = Some(1);
        meta.reason = Some("exit code 1: Model unavailable".to_string());
        meta.save(temp_dir.path()).unwrap();

        let loaded = JobMetadata::load(temp_dir.path(), "reason1").unwrap();
        assert_eq!(
            loaded.reason.as_deref(),
            Some("exit code 1: Model unavailable"),
            "the recorded cause must round-trip through the state db"
        );

        // list() carries it too (the worker job list JSON serializes it).
        let all = list_jobs(temp_dir.path(), None).unwrap();
        assert_eq!(all.len(), 1);
        assert_eq!(
            all[0].reason.as_deref(),
            Some("exit code 1: Model unavailable")
        );

        // Re-saving without a reason must NOT clobber the recorded cause
        // (save upserts the whole row; the in-memory meta carries the value).
        let mut updated = loaded.clone();
        updated.exit_code = Some(1);
        updated.save(temp_dir.path()).unwrap();
        assert_eq!(
            JobMetadata::load(temp_dir.path(), "reason1")
                .unwrap()
                .reason
                .as_deref(),
            Some("exit code 1: Model unavailable")
        );

        // A job with no recorded cause stays None.
        let bare = make_test_metadata("reason2", "p", 0);
        bare.save(temp_dir.path()).unwrap();
        assert_eq!(
            JobMetadata::load(temp_dir.path(), "reason2")
                .unwrap()
                .reason,
            None
        );
    }

    #[test]
    fn test_mark_job_killed_records_the_kill_reason() {
        let temp_dir = tempfile::tempdir().unwrap();
        let mut meta = make_test_metadata("kmkreason", "p", 0);
        meta.status = Some(JobStatus::Running);
        meta.pid = Some(999);
        meta.save(temp_dir.path()).unwrap();

        assert!(mark_job_killed(temp_dir.path(), "kmkreason", 0, Some("stopped by user")).unwrap());
        let reloaded = JobMetadata::load(temp_dir.path(), "kmkreason").unwrap();
        assert_eq!(reloaded.status, Some(JobStatus::Killed));
        assert_eq!(reloaded.exit_code, Some(137));
        assert_eq!(
            reloaded.reason.as_deref(),
            Some("stopped by user"),
            "the kill reason must be persisted on the killed row"
        );

        // A kill without a reason leaves no cause behind.
        let mut other = make_test_metadata("kmknoreason", "p", 0);
        other.status = Some(JobStatus::Running);
        other.pid = Some(998);
        other.save(temp_dir.path()).unwrap();
        assert!(mark_job_killed(temp_dir.path(), "kmknoreason", 0, None).unwrap());
        let reloaded = JobMetadata::load(temp_dir.path(), "kmknoreason").unwrap();
        assert_eq!(reloaded.status, Some(JobStatus::Killed));
        assert_eq!(reloaded.reason, None);
    }

    #[test]
    fn test_claim_retry_attempt_clears_the_recorded_reason() {
        let temp_dir = tempfile::tempdir().unwrap();
        let mut meta = make_test_metadata("retryreason", "p", 0);
        meta.status = Some(JobStatus::Failed);
        meta.exit_code = Some(1);
        meta.reason = Some("exit code 1: old attempt's error".to_string());
        meta.save(temp_dir.path()).unwrap();

        let db = crate::state::StateDb::open(temp_dir.path()).unwrap();
        db.jobs().claim_retry_attempt("retryreason", 0).unwrap();

        let reloaded = JobMetadata::load(temp_dir.path(), "retryreason").unwrap();
        assert_eq!(reloaded.retry_count, 1);
        assert_eq!(
            reloaded.reason, None,
            "a retry starts a fresh attempt: the previous attempt's cause must not leak into it"
        );

        // The cause of the ended attempt arrives late: the new one keeps clear.
        record_job_reason(temp_dir.path(), "retryreason", 0, "late").unwrap();
        let reason = |id| JobMetadata::load(temp_dir.path(), id).unwrap().reason;
        assert_eq!(reason("retryreason"), None);
        record_job_reason(temp_dir.path(), "retryreason", 1, "own").unwrap();
        assert_eq!(reason("retryreason").as_deref(), Some("own"));
    }

    #[test]
    fn test_extract_failure_cause_opencode_error_event() {
        let log = r#"{"type":"step_start"}
{"type":"error","error":{"data":{"message":"Model unavailable: provider/no-such-model"}}}
"#;
        assert_eq!(
            extract_failure_cause(Some("opencode"), log, Some(1)).as_deref(),
            Some("Model unavailable: provider/no-such-model")
        );
    }

    #[test]
    fn test_extract_failure_cause_claude_error_result() {
        let log = r#"{"type":"system","subtype":"init","session_id":"s1"}
{"type":"result","subtype":"error_during_execution","is_error":true,"error":"API Error: 404 model not found"}
"#;
        assert_eq!(
            extract_failure_cause(Some("claude-code"), log, Some(1)).as_deref(),
            Some("API Error: 404 model not found")
        );
    }

    #[test]
    fn test_extract_failure_cause_antigravity_failing_result() {
        let log = r#"{"conversation_id":"c1","status":"FAILED","response":"","error":"build broke"}
"#;
        assert_eq!(
            extract_failure_cause(Some("antigravity"), log, Some(1)).as_deref(),
            Some("build broke")
        );
    }

    #[test]
    fn test_extract_failure_cause_plain_stderr_fallback() {
        let log = "starting engine\npanic in provider: no such host\n";
        assert_eq!(
            extract_failure_cause(Some("opencode"), log, Some(101)).as_deref(),
            Some("exit code 101: panic in provider: no such host")
        );
        // Without a known exit code the bare line is the cause.
        assert_eq!(
            extract_failure_cause(None, log, None).as_deref(),
            Some("panic in provider: no such host")
        );
    }

    #[test]
    fn test_extract_failure_cause_skips_json_and_control_lines() {
        let log = "starting\n[agent-run:ctl] process started pid 123\n";
        assert_eq!(
            extract_failure_cause(None, log, Some(1)).as_deref(),
            Some("exit code 1: starting")
        );
    }

    #[test]
    fn test_extract_failure_cause_scopes_to_latest_attempt() {
        let log = r#"{"type":"error","error":{"data":{"message":"first attempt died"}}}
==================== RETRY AT 2026-12-31T00:00:00Z
====================
plain line from attempt two
"#;
        assert_eq!(
            extract_failure_cause(Some("opencode"), log, Some(1)).as_deref(),
            Some("exit code 1: plain line from attempt two")
        );
    }

    #[test]
    fn test_extract_failure_cause_redacts_secrets() {
        let log = "fatal: API_KEY=supersecretpassword123 leaked in stderr\n";
        let cause = extract_failure_cause(None, log, Some(1)).unwrap();
        assert!(
            !cause.contains("supersecretpassword123"),
            "secret values must be redacted from the recorded cause: {cause}"
        );
        assert!(
            cause.contains("exit code 1: fatal"),
            "line must survive: {cause}"
        );
    }

    #[test]
    fn test_extract_failure_cause_is_one_line_and_bounded() {
        // An engine error of several lines collapses to one line.
        let log = r#"{"type":"error","error":{"data":{"message":"multi\nline\nerror"}}}"#;
        let cause = extract_failure_cause(Some("opencode"), log, Some(3)).unwrap();
        assert_eq!(cause, "multi line error");
        // Of plain output only the last line counts.
        let cause = extract_failure_cause(None, "one\ntwo\nthree\n", Some(3)).unwrap();
        assert_eq!(cause, "exit code 3: three");

        // Long input is truncated to the bound.
        let long = "x".repeat(900);
        let cause = extract_failure_cause(None, &format!("boom {long}\n"), Some(2)).unwrap();
        assert!(
            cause.chars().count() <= FAILURE_CAUSE_MAX_LEN,
            "cause must stay within the bound, got {} chars",
            cause.chars().count()
        );

        // Nothing usable -> None.
        assert_eq!(extract_failure_cause(None, "", Some(1)), None);
        assert_eq!(extract_failure_cause(None, "\n  \n", Some(1)), None);
        let only_json = "{\"type\":\"step_start\"}\n";
        assert_eq!(extract_failure_cause(None, only_json, Some(1)), None);
    }

    #[test]
    fn test_set_job_sandbox_updates_row_and_persists() {
        let temp_dir = tempfile::tempdir().unwrap();
        let meta = make_test_metadata("sandbox01", "p", 0);
        meta.save(temp_dir.path()).unwrap();
        assert_eq!(
            JobMetadata::load(temp_dir.path(), "sandbox01")
                .unwrap()
                .sandbox_info,
            None
        );

        let info = crate::sandbox::SandboxInfo {
            backend: "gvisor".to_string(),
            runtime: "gvisor".to_string(),
            policy_path: "/tmp/sandbox01.policy.json".to_string(),
        };
        set_job_sandbox(temp_dir.path(), "sandbox01", &info).unwrap();

        let loaded = JobMetadata::load(temp_dir.path(), "sandbox01").unwrap();
        assert_eq!(loaded.sandbox_info, Some(info.clone()));

        // Re-writing on a retry replaces the record, it does not append or error.
        let retry_info = crate::sandbox::SandboxInfo {
            backend: "gvisor".to_string(),
            runtime: "gvisor".to_string(),
            policy_path: "/tmp/sandbox01-retry.policy.json".to_string(),
        };
        set_job_sandbox(temp_dir.path(), "sandbox01", &retry_info).unwrap();
        let reloaded = JobMetadata::load(temp_dir.path(), "sandbox01").unwrap();
        assert_eq!(reloaded.sandbox_info, Some(retry_info));

        // A missing job id is not an error (mirrors `save`'s upsert semantics).
        set_job_sandbox(temp_dir.path(), "missing-job", &info).unwrap();
    }

    #[test]
    fn test_job_proxy_serializes_redacted_but_db_keeps_raw() {
        let temp_dir = tempfile::tempdir().unwrap();
        let raw = "http://user:secret@proxy.example.com:8080";
        let mut meta = make_test_metadata("proxyred01", "p", 0);
        meta.proxy = Some(raw.to_string());

        // The state DB must keep the RAW value (retry re-executes through it).
        meta.save(temp_dir.path()).unwrap();
        let loaded = JobMetadata::load(temp_dir.path(), "proxyred01").unwrap();
        assert_eq!(loaded.proxy.as_deref(), Some(raw));

        // Every JSON rendering of the job must be redacted: no password, and
        // no `user:` userinfo remnant either. Mirror the two real call sites
        // (status: `to_value(&meta)`, list: `to_value(job)`).
        let value = serde_json::to_value(&meta).unwrap();
        let rendered = value.to_string();
        assert!(
            !rendered.contains("secret"),
            "JSON leaked password: {rendered}"
        );
        assert!(
            !rendered.contains("user:"),
            "JSON leaked userinfo: {rendered}"
        );
        assert_eq!(
            value.get("proxy").and_then(|v| v.as_str()),
            Some("http://***:***@proxy.example.com:8080")
        );

        // A job without a proxy still serializes `proxy: null`.
        let plain = make_test_metadata("noproxy01", "p", 0);
        let plain_value = serde_json::to_value(plain).unwrap();
        match plain_value.get("proxy") {
            None | Some(serde_json::Value::Null) => {}
            Some(other) => panic!("expected proxy null, got {other}"),
        }
    }

    #[test]
    fn test_save_final_status_unless_killed_noop_when_already_killed() {
        let temp_dir = tempfile::tempdir().unwrap();
        let mut meta = make_test_metadata("condkill01", "p", 0);
        meta.exit_code = Some(137);
        meta.status = Some(JobStatus::Killed);
        meta.conversation_id = Some("conv-old".to_string());
        meta.save(temp_dir.path()).unwrap();

        // A runner-computed status must not clobber a row already marked
        // `killed` (the kill/runner race) -- but conversation_id is NOT
        // part of that race (kill.rs never sets it) and is persisted
        // unconditionally whenever a new one is given, since clean/gc need
        // it to purge antigravity's conversation artifacts even for a killed job.
        let applied = save_final_status_unless_killed(
            temp_dir.path(),
            "condkill01",
            JobStatus::Failed,
            Some(1),
            Some("conv-new"),
            None,
        )
        .unwrap();
        assert!(
            !applied,
            "status/exit_code update must be a no-op when the row is already `killed`"
        );
        let reloaded = JobMetadata::load(temp_dir.path(), "condkill01").unwrap();
        assert_eq!(reloaded.status, Some(JobStatus::Killed));
        assert_eq!(reloaded.exit_code, Some(137));
        assert_eq!(
            reloaded.conversation_id.as_deref(),
            Some("conv-new"),
            "conversation_id must still be persisted even when the status update is skipped"
        );
    }

    #[test]
    fn test_save_final_status_applies_when_not_killed() {
        let temp_dir = tempfile::tempdir().unwrap();
        let meta = make_test_metadata("condok01", "p", 0);
        meta.save(temp_dir.path()).unwrap();

        // NULL status: the update applies (and persists the conversation ID).
        let applied = save_final_status_unless_killed(
            temp_dir.path(),
            "condok01",
            JobStatus::Done,
            Some(0),
            Some("conv-new"),
            None,
        )
        .unwrap();
        assert!(applied);
        let reloaded = JobMetadata::load(temp_dir.path(), "condok01").unwrap();
        assert_eq!(reloaded.status, Some(JobStatus::Done));
        assert_eq!(reloaded.exit_code, Some(0));
        assert_eq!(reloaded.conversation_id.as_deref(), Some("conv-new"));

        // A non-terminal stored status (e.g. `running`) is also updated.
        // Passing `None` for conversation_id skips that column entirely
        // (rather than nulling it out) -- the previously-persisted
        // "conv-new" from above must survive.
        let mut running = reloaded;
        running.status = Some(JobStatus::Running);
        running.save(temp_dir.path()).unwrap();
        let applied = save_final_status_unless_killed(
            temp_dir.path(),
            "condok01",
            JobStatus::Failed,
            Some(1),
            None,
            None,
        )
        .unwrap();
        assert!(applied);
        let reloaded = JobMetadata::load(temp_dir.path(), "condok01").unwrap();
        assert_eq!(reloaded.status, Some(JobStatus::Failed));
        assert_eq!(reloaded.exit_code, Some(1));
        assert_eq!(
            reloaded.conversation_id.as_deref(),
            Some("conv-new"),
            "conversation_id must not be nulled out when None is passed (only skipped)"
        );
    }

    #[test]
    fn test_save_final_status_skips_superseded_retry_attempt() {
        // Attempt 0's monitor finalises late, after `retry` already bumped the
        // row to retry_count 1 / status running. Its write must be a no-op.
        let temp_dir = tempfile::tempdir().unwrap();
        let mut meta = make_test_metadata("retryguard01", "p", 0);
        meta.retry_count = 1;
        meta.status = Some(JobStatus::Running);
        meta.exit_code = None;
        meta.save(temp_dir.path()).unwrap();

        let applied = save_final_status_unless_killed(
            temp_dir.path(),
            "retryguard01",
            JobStatus::Failed,
            Some(143),
            None,
            Some(0),
        )
        .unwrap();
        assert!(
            !applied,
            "a superseded attempt's final status must be skipped"
        );
        let reloaded = JobMetadata::load(temp_dir.path(), "retryguard01").unwrap();
        assert_eq!(reloaded.status, Some(JobStatus::Running));
        assert_eq!(reloaded.exit_code, None);
    }

    #[test]
    fn test_save_final_status_applies_for_current_retry_attempt() {
        // The CURRENT attempt (retry_count matches) still finalises normally,
        // including from a `running` row.
        let temp_dir = tempfile::tempdir().unwrap();
        let mut meta = make_test_metadata("retryguard02", "p", 0);
        meta.retry_count = 2;
        meta.status = Some(JobStatus::Running);
        meta.save(temp_dir.path()).unwrap();

        let applied = save_final_status_unless_killed(
            temp_dir.path(),
            "retryguard02",
            JobStatus::Done,
            Some(0),
            Some("conv-1"),
            Some(2),
        )
        .unwrap();
        assert!(applied);
        let reloaded = JobMetadata::load(temp_dir.path(), "retryguard02").unwrap();
        assert_eq!(reloaded.status, Some(JobStatus::Done));
        assert_eq!(reloaded.exit_code, Some(0));
    }

    #[test]
    fn test_save_final_status_retry_guard_still_respects_killed() {
        // Matching retry_count does not override the existing kill protection.
        let temp_dir = tempfile::tempdir().unwrap();
        let mut meta = make_test_metadata("retryguard03", "p", 0);
        meta.retry_count = 1;
        meta.status = Some(JobStatus::Killed);
        meta.exit_code = Some(137);
        meta.save(temp_dir.path()).unwrap();

        let applied = save_final_status_unless_killed(
            temp_dir.path(),
            "retryguard03",
            JobStatus::Failed,
            Some(1),
            None,
            Some(1),
        )
        .unwrap();
        assert!(!applied);
        let reloaded = JobMetadata::load(temp_dir.path(), "retryguard03").unwrap();
        assert_eq!(reloaded.status, Some(JobStatus::Killed));
        assert_eq!(reloaded.exit_code, Some(137));
    }

    #[test]
    fn test_job_metadata_concurrent_writes_no_corruption() {
        let temp_dir = tempfile::tempdir().unwrap();
        let meta = make_test_metadata("concurrent", "testproj", 0);
        meta.save(temp_dir.path()).unwrap();

        // Two processes simulating concurrent agent-run invocations: one updates
        // the same job's PID repeatedly, the other writes a different job.
        let root_a = temp_dir.path().to_path_buf();
        let handle_a = std::thread::spawn(move || {
            for i in 0..10 {
                let mut m = JobMetadata::load(&root_a, "concurrent").unwrap();
                m.pid = Some(1000 + i);
                m.save(&root_a).unwrap();
            }
        });
        let root_b = temp_dir.path().to_path_buf();
        let handle_b = std::thread::spawn(move || {
            let mut m = make_test_metadata("other-job", "otherproj", 0);
            m.exit_code = Some(1);
            m.save(&root_b).unwrap();
        });
        handle_a.join().unwrap();
        handle_b.join().unwrap();

        let a = JobMetadata::load(temp_dir.path(), "concurrent").unwrap();
        assert!(a.pid.unwrap() >= 1000);
        assert_eq!(a.project, "testproj");
        let b = JobMetadata::load(temp_dir.path(), "other-job").unwrap();
        assert_eq!(b.exit_code, Some(1));
        assert_eq!(list_jobs(temp_dir.path(), None).unwrap().len(), 2);
    }

    #[test]
    fn test_job_metadata_delete() {
        let temp_dir = tempfile::tempdir().unwrap();
        make_test_metadata("doomed", "testproj", 0)
            .save(temp_dir.path())
            .unwrap();

        JobMetadata::delete(temp_dir.path(), "doomed").unwrap();
        assert!(JobMetadata::load(temp_dir.path(), "doomed").is_err());
        // Deleting an already-gone job is a no-op, not an error.
        JobMetadata::delete(temp_dir.path(), "doomed").unwrap();
    }

    fn make_test_metadata(job_id: &str, project: &str, _age: u8) -> JobMetadata {
        JobMetadata {
            job_id: job_id.to_string(),
            project: project.to_string(),
            prompt: "do something".to_string(),
            resolved_prompt: "do something".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "accept-edits".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: Utc::now(),
            worktree_path: PathBuf::from("/workspace/wt"),
            branch: format!("job/{}", job_id),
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
            compact_before_retry: None,
            sandbox_info: None,
            finished_at: None,
            engine: None,

            forked_from: None,
            continuation_count: 0,
            reason: None,
        }
    }

    #[test]
    fn test_job_to_json_omits_worktree_and_elapsed_keys() {
        // job_to_json is shared with the list route, so it must not carry the
        // worktree git facts (a per-job git call) nor the status-only elapsed
        // seconds. finished_at is the only record-derived extra and rides along
        // via serde (omitted while unset).
        let temp = tempfile::tempdir().unwrap();
        let meta = make_test_metadata("jtj01", "p", 0);
        let value = job_to_json(&meta, JobStatus::Running, temp.path()).unwrap();
        assert!(
            value.get("elapsed_seconds").is_none(),
            "no elapsed_seconds in shared json: {value}"
        );
        assert!(
            value.get("commit").is_none(),
            "no commit in shared json: {value}"
        );
        assert!(
            value.get("commits").is_none(),
            "no commits in shared json: {value}"
        );
        assert!(
            value.get("finished_at").is_none(),
            "finished_at absent while unset: {value}"
        );

        // When the record has a finished time it is serialized (RFC3339).
        let mut meta = make_test_metadata("jtj01b", "p", 0);
        meta.finished_at = Some(Utc::now());
        let value = job_to_json(&meta, JobStatus::Done, temp.path()).unwrap();
        assert!(
            value["finished_at"].as_str().is_some(),
            "finished_at must be serialized when set: {value}"
        );
    }

    #[test]
    fn test_job_elapsed_seconds_stable_and_omitted() {
        // A running job measures up to `now`.
        let mut meta = make_test_metadata("els01", "p", 0);
        meta.created_at = Utc::now() - chrono::Duration::seconds(90);
        let now = Utc::now();
        let e = job_elapsed_seconds(&meta, JobStatus::Running, now).expect("running has elapsed");
        assert!((90..120).contains(&e), "running elapsed ~90s: {e}");

        // A finished job is measured up to finished_at, so the value is stable
        // (does not grow) no matter how long after it is polled.
        let mut done = make_test_metadata("els02", "p", 0);
        let start = Utc::now() - chrono::Duration::seconds(100);
        done.started_at = Some(start);
        done.finished_at = Some(start + chrono::Duration::seconds(40));
        let a = job_elapsed_seconds(&done, JobStatus::Done, Utc::now());
        let b = job_elapsed_seconds(
            &done,
            JobStatus::Done,
            Utc::now() + chrono::Duration::seconds(60),
        );
        assert_eq!(a, Some(40), "elapsed = finished_at - started_at: {a:?}");
        assert_eq!(
            a, b,
            "elapsed must not grow for a finished job: {a:?} vs {b:?}"
        );

        // Falls back to created_at when started_at is absent.
        let mut created_only = make_test_metadata("els03", "p", 0);
        let c0 = Utc::now() - chrono::Duration::seconds(50);
        created_only.created_at = c0;
        created_only.finished_at = Some(c0 + chrono::Duration::seconds(30));
        assert_eq!(
            job_elapsed_seconds(&created_only, JobStatus::Done, Utc::now()),
            Some(30),
            "elapsed = finished_at - created_at"
        );

        // A finished job with no finished_at (old rows) is omitted, not grown.
        let mut old = make_test_metadata("els04", "p", 0);
        old.created_at = Utc::now() - chrono::Duration::seconds(500);
        assert!(
            job_elapsed_seconds(&old, JobStatus::Done, Utc::now()).is_none(),
            "finished job with no finished_at must be omitted"
        );
    }

    #[test]
    fn test_worktree_job_commits_newest_first_omits_base() {
        // A real git repo standing in for the job worktree: a base commit, then
        // two commits the job added, so `base_ref..HEAD` has exactly two.
        fn git_in(dir: &std::path::Path, args: &[&str]) -> Option<std::process::Output> {
            let out = std::process::Command::new("git")
                .current_dir(dir)
                .args(args)
                .output()
                .ok()?;
            if out.status.success() {
                Some(out)
            } else {
                None
            }
        }
        let sha = |o: &std::process::Output| -> String {
            String::from_utf8_lossy(&o.stdout).trim().to_string()
        };
        // CI runs the whole suite in one container with many parallel threads,
        // so a git call can transiently die from resource pressure (a signal
        // kill yields an empty stderr). A mid-sequence death corrupts the repo
        // (e.g. HEAD left on the wrong branch), so `build` is retried from
        // scratch a few times before giving up.
        fn build_repo<T, F: Fn() -> std::result::Result<T, ()>>(
            dir: &std::path::Path,
            build: F,
        ) -> T {
            for attempt in 0..5 {
                let _ = fs::remove_dir_all(dir);
                fs::create_dir_all(dir).unwrap();
                std::thread::sleep(std::time::Duration::from_millis(50 * (attempt + 1)));
                if let Ok(v) = build() {
                    return v;
                }
            }
            panic!("could not build a git repo at {dir:?} after 5 attempts");
        }

        let temp = tempfile::tempdir().unwrap();
        let wt = temp.path().join("wt");

        // Build a worktree with a base commit and two job commits on top.
        let (base_sha, tip) = build_repo(&wt, || {
            git_in(&wt, &["init", "-q", "-b", "main"]).ok_or(())?;
            git_in(&wt, &["config", "user.name", "t"]).ok_or(())?;
            git_in(&wt, &["config", "user.email", "t@e.com"]).ok_or(())?;
            fs::write(wt.join("a.txt"), "a").map_err(|_| ())?;
            git_in(&wt, &["add", "a.txt"]).ok_or(())?;
            git_in(&wt, &["commit", "-q", "-m", "base"]).ok_or(())?;
            let base = sha(&git_in(&wt, &["rev-parse", "HEAD"]).ok_or(())?);
            git_in(&wt, &["checkout", "-q", "-b", "job/test"]).ok_or(())?;
            fs::write(wt.join("b.txt"), "b").map_err(|_| ())?;
            git_in(&wt, &["add", "b.txt"]).ok_or(())?;
            git_in(&wt, &["commit", "-q", "-m", "work1"]).ok_or(())?;
            fs::write(wt.join("c.txt"), "c").map_err(|_| ())?;
            git_in(&wt, &["add", "c.txt"]).ok_or(())?;
            git_in(&wt, &["commit", "-q", "-m", "work2"]).ok_or(())?;
            let tip = sha(&git_in(&wt, &["rev-parse", "HEAD"]).ok_or(())?);
            Ok((base, tip))
        });

        // Newest first; the newest (== the job's tip) is what becomes `commit`.
        let commits =
            crate::core::git::worktree_job_commits(&wt, "main", None, "job-commits-two", true);
        assert_eq!(commits.len(), 2, "two job commits: {commits:?}");
        assert_eq!(commits[0], tip, "newest commit is the tip: {commits:?}");
        // The base commit is never reported as one of the job's commits.
        assert!(
            !commits.contains(&base_sha),
            "base must not be in commits: {commits:?}"
        );

        // A job with no commits of its own (HEAD == base) reports none.
        let empty = temp.path().join("wt-empty");
        build_repo(&empty, || {
            git_in(&empty, &["init", "-q", "-b", "main"]).ok_or(())?;
            git_in(&empty, &["config", "user.name", "t"]).ok_or(())?;
            git_in(&empty, &["config", "user.email", "t@e.com"]).ok_or(())?;
            fs::write(empty.join("a.txt"), "a").map_err(|_| ())?;
            git_in(&empty, &["add", "a.txt"]).ok_or(())?;
            git_in(&empty, &["commit", "-q", "-m", "base"]).ok_or(())?;
            Ok(())
        });
        let none =
            crate::core::git::worktree_job_commits(&empty, "main", None, "job-commits-none", true);
        assert!(none.is_empty(), "no job commits -> empty: {none:?}");

        // A missing worktree and an empty base ref both yield none.
        assert!(crate::core::git::worktree_job_commits(
            &temp.path().join("nope"),
            "main",
            None,
            "job-commits-missing",
            true
        )
        .is_empty());
        assert!(
            crate::core::git::worktree_job_commits(&wt, "", None, "job-commits-nobase", true)
                .is_empty()
        );
    }

    #[test]
    fn test_finished_at_stamped_once_on_terminal_transition() {
        let temp = tempfile::tempdir().unwrap();
        let mut meta = make_test_metadata("finat01", "p", 0);
        meta.status = Some(JobStatus::Running);
        meta.save(temp.path()).unwrap();

        // Transition to terminal stamps finished_at.
        let applied = save_final_status_unless_killed(
            temp.path(),
            "finat01",
            JobStatus::Done,
            Some(0),
            None,
            None,
        )
        .unwrap();
        assert!(applied, "the terminal transition should apply");
        let stamped = JobMetadata::load(temp.path(), "finat01")
            .unwrap()
            .finished_at;
        assert!(
            stamped.is_some(),
            "finished_at must be set on the terminal transition"
        );

        // A repeated transition must NOT clobber the first stamp (COALESCE).
        let applied = save_final_status_unless_killed(
            temp.path(),
            "finat01",
            JobStatus::Done,
            Some(0),
            None,
            None,
        )
        .unwrap();
        assert!(applied);
        let again = JobMetadata::load(temp.path(), "finat01")
            .unwrap()
            .finished_at;
        assert_eq!(
            stamped, again,
            "finished_at must not be clobbered by a later transition"
        );

        // A retry clears it (the attempt restarts).
        crate::state::StateDb::open(temp.path())
            .unwrap()
            .jobs()
            .claim_retry_attempt("finat01", 0)
            .unwrap();
        let cleared = JobMetadata::load(temp.path(), "finat01")
            .unwrap()
            .finished_at;
        assert!(cleared.is_none(), "a retry must reset finished_at to NULL");
    }

    #[test]
    fn test_schema_migration_adds_new_columns_to_old_db() {
        let temp_dir = tempfile::tempdir().unwrap();
        let db_path = state_db_path(temp_dir.path());
        fs::create_dir_all(db_path.parent().unwrap()).unwrap();

        // Create a database with the OLD schema (no read_only / external_worktree / pid_start_time).
        let conn = rusqlite::Connection::open(&db_path).unwrap();
        conn.execute_batch(
            "CREATE TABLE jobs (
                job_id TEXT PRIMARY KEY, project TEXT NOT NULL, prompt TEXT NOT NULL,
                resolved_prompt TEXT NOT NULL, model TEXT, effort TEXT,
                sandbox INTEGER NOT NULL, mode TEXT NOT NULL, add_dirs TEXT NOT NULL,
                print_timeout TEXT, created_at INTEGER NOT NULL,
                worktree_path TEXT NOT NULL, branch TEXT NOT NULL, base_ref TEXT NOT NULL,
                conversation_id TEXT, retry_count INTEGER NOT NULL, pid INTEGER,
                exit_code INTEGER, status TEXT, hindsight INTEGER, auto_recall INTEGER,
                auto_retain INTEGER, retry_prompt TEXT
            );",
        )
        .unwrap();
        conn.execute(
            "INSERT INTO jobs (job_id, project, prompt, resolved_prompt, sandbox, mode, add_dirs, created_at, worktree_path, branch, base_ref, retry_count)
             VALUES ('oldjob01', 'p', 'pr', 'pr', 0, 'plan', '[]', 0, '/wt', 'b', 'main', 0)",
            [],
        )
        .unwrap();
        conn.close().unwrap();

        // Opening through agent-run must migrate the table and load the row
        // with the new fields defaulted.
        let meta = JobMetadata::load(temp_dir.path(), "oldjob01").unwrap();
        assert_eq!(meta.job_id, "oldjob01");
        assert!(!meta.read_only);
        assert!(!meta.external_worktree);
        assert_eq!(meta.pid_start_time, None);
        assert_eq!(meta.hindsight_query, None);
        assert_eq!(meta.sandbox_info, None);
        assert_eq!(meta.engine, None);

        // The migrated row can also be round-tripped through save().
        let mut meta = meta;
        meta.read_only = true;
        meta.external_worktree = true;
        meta.pid_start_time = Some(987654);
        meta.hindsight_query = Some("stored query".to_string());
        meta.sandbox_info = Some(crate::sandbox::SandboxInfo {
            backend: "runc".to_string(),
            runtime: "runc".to_string(),
            policy_path: "/tmp/migrated.policy.json".to_string(),
        });
        meta.engine = Some("claude-code".to_string());
        meta.save(temp_dir.path()).unwrap();
        let reloaded = JobMetadata::load(temp_dir.path(), "oldjob01").unwrap();
        assert!(reloaded.read_only);
        assert!(reloaded.external_worktree);
        assert_eq!(reloaded.pid_start_time, Some(987654));
        assert_eq!(reloaded.hindsight_query, Some("stored query".to_string()));
        assert_eq!(
            reloaded.sandbox_info,
            Some(crate::sandbox::SandboxInfo {
                backend: "runc".to_string(),
                runtime: "runc".to_string(),
                policy_path: "/tmp/migrated.policy.json".to_string(),
            })
        );
        assert_eq!(reloaded.engine, Some("claude-code".to_string()));
    }

    #[test]
    fn test_job_status_strings_and_terminal() {
        assert_eq!(JobStatus::Running.as_str(), "running");
        assert_eq!(JobStatus::Done.as_str(), "done");
        assert_eq!(JobStatus::Failed.as_str(), "failed");
        assert_eq!(JobStatus::SelfTerminated.as_str(), "self-terminated");
        assert_eq!(JobStatus::Killed.as_str(), "killed");
        assert_eq!(JobStatus::Incomplete.as_str(), "incomplete");
        assert_eq!(JobStatus::QuotaExhausted.as_str(), "quota-exhausted");

        assert!(!JobStatus::Running.is_terminal());
        assert!(JobStatus::Done.is_terminal());
        assert!(JobStatus::Failed.is_terminal());
        assert!(JobStatus::SelfTerminated.is_terminal());
        assert!(JobStatus::Killed.is_terminal());
        assert!(JobStatus::Incomplete.is_terminal());
        assert!(JobStatus::QuotaExhausted.is_terminal());

        // parse round-trips for the new statuses
        assert_eq!(JobStatus::parse("incomplete"), Some(JobStatus::Incomplete));
        assert_eq!(
            JobStatus::parse("quota-exhausted"),
            Some(JobStatus::QuotaExhausted)
        );
    }

    #[test]
    fn test_compute_status_killed() {
        let temp_dir = tempfile::tempdir().unwrap();
        let meta = JobMetadata {
            job_id: "testkilled".to_string(),
            project: "testproj".to_string(),
            prompt: "test".to_string(),
            resolved_prompt: "test".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "accept-edits".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: Utc::now(),
            worktree_path: PathBuf::from("/tmp/dummy"),
            branch: "job/testkilled".to_string(),
            base_ref: "main".to_string(),
            conversation_id: None,
            retry_count: 0,
            pid: None,
            exit_code: Some(137),
            status: Some(JobStatus::Killed),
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
            finished_at: None,
            hindsight_query: None,
            hindsight_turn_sync: None,
            compact_before_retry: None,
            sandbox_info: None,
            engine: None,

            forked_from: None,
            continuation_count: 0,
            reason: None,
        };

        let status = compute_status(&meta, temp_dir.path());
        assert_eq!(status, JobStatus::Killed);
    }

    #[test]
    fn test_resolve_prefix_matching() {
        let temp_dir = tempfile::tempdir().unwrap();
        // Distinct ids sharing the prefix "abc".
        make_test_metadata("abc1", "p", 0)
            .save(temp_dir.path())
            .unwrap();
        make_test_metadata("abc2", "p", 0)
            .save(temp_dir.path())
            .unwrap();
        make_test_metadata("xyz1", "p", 0)
            .save(temp_dir.path())
            .unwrap();

        // Exact match works.
        let m = JobMetadata::resolve(temp_dir.path(), "abc1").unwrap();
        assert_eq!(m.job_id, "abc1");

        // Unique prefix resolves.
        let m = JobMetadata::resolve(temp_dir.path(), "xyz").unwrap();
        assert_eq!(m.job_id, "xyz1");
        let m = JobMetadata::resolve(temp_dir.path(), "abc1").unwrap();
        assert_eq!(m.job_id, "abc1");

        // Ambiguous prefix is rejected with both matches listed.
        let err = JobMetadata::resolve(temp_dir.path(), "abc").unwrap_err();
        let msg = err.to_string();
        assert!(msg.contains("ambiguous"), "Error was: {}", msg);
        assert!(
            msg.contains("abc1") && msg.contains("abc2"),
            "Error was: {}",
            msg
        );

        // Unknown id.
        let err = JobMetadata::resolve(temp_dir.path(), "zzz").unwrap_err();
        assert!(
            err.to_string().contains("No such job"),
            "Error was: {}",
            err
        );

        // Escape characters: % and _ and \ in job IDs must not behave as wildcards
        make_test_metadata("job%1", "p", 0)
            .save(temp_dir.path())
            .unwrap();
        make_test_metadata("job_1", "p", 0)
            .save(temp_dir.path())
            .unwrap();
        make_test_metadata("jobx1", "p", 0)
            .save(temp_dir.path())
            .unwrap();

        // Querying "job%" should resolve ONLY "job%1", NOT "job_1" or "jobx1"
        let m = JobMetadata::resolve(temp_dir.path(), "job%").unwrap();
        assert_eq!(m.job_id, "job%1");

        // Querying "job_" should resolve ONLY "job_1", NOT "job%1" or "jobx1"
        let m = JobMetadata::resolve(temp_dir.path(), "job_").unwrap();
        assert_eq!(m.job_id, "job_1");
    }

    #[test]
    fn test_mark_job_killed_updates_only_status_and_exit_code() {
        let temp_dir = tempfile::tempdir().unwrap();
        // Row carrying fields a full-row save from a stale snapshot would
        // clobber (conversation_id written concurrently by the runner).
        let mut meta = make_test_metadata("kmk01", "p", 0);
        meta.retry_count = 1;
        meta.conversation_id = Some("conv-9".to_string());
        meta.pid = Some(999);
        meta.retry_prompt = Some("do it again".to_string());
        meta.save(temp_dir.path()).unwrap();

        let applied = mark_job_killed(temp_dir.path(), "kmk01", 1, None).unwrap();
        assert!(applied, "helper must apply for the expected retry_count");
        let reloaded = JobMetadata::load(temp_dir.path(), "kmk01").unwrap();
        assert_eq!(reloaded.status, Some(JobStatus::Killed));
        assert_eq!(reloaded.exit_code, Some(137));
        assert_eq!(
            reloaded.conversation_id.as_deref(),
            Some("conv-9"),
            "conversation_id must survive the targeted kill update"
        );
        assert_eq!(reloaded.pid, Some(999));
        assert_eq!(reloaded.retry_prompt.as_deref(), Some("do it again"));
        assert_eq!(reloaded.retry_count, 1);

        // A delayed kill for a superseded attempt is a no-op: the row is
        // neither re-killed nor touched at all.
        let mut other = make_test_metadata("kmk02", "p", 0);
        other.retry_count = 5;
        other.conversation_id = Some("conv-7".to_string());
        other.save(temp_dir.path()).unwrap();
        let applied = mark_job_killed(temp_dir.path(), "kmk02", 6, None).unwrap();
        assert!(!applied, "a newer retry_count must skip the kill update");
        let reloaded = JobMetadata::load(temp_dir.path(), "kmk02").unwrap();
        assert_eq!(reloaded.status, None);
        assert_eq!(reloaded.exit_code, None);
        assert_eq!(reloaded.conversation_id.as_deref(), Some("conv-7"));
    }

    #[test]
    fn test_mark_job_killed_only_protects_finished_success() {
        // (a) The done-race: the job finished SUCCESSFULLY on its own
        // between the decision to terminate it and the mark (the runner
        // recorded `done` with a clean exit code, the PID is already gone,
        // so terminate succeeded as "already dead"). Such a row must KEEP
        // its done status and exit code, never be rewritten to killed/137.
        let temp_dir = tempfile::tempdir().unwrap();
        let mut done = make_test_metadata("kmkdone", "p", 0);
        done.status = Some(JobStatus::Done);
        done.exit_code = Some(0);
        done.save(temp_dir.path()).unwrap();

        let applied = mark_job_killed(temp_dir.path(), "kmkdone", 0, None).unwrap();
        assert!(
            !applied,
            "mark_job_killed must refuse a row that is already done"
        );
        let reloaded = JobMetadata::load(temp_dir.path(), "kmkdone").unwrap();
        assert_eq!(
            reloaded.status,
            Some(JobStatus::Done),
            "a done job must not be overwritten to killed"
        );
        assert_eq!(reloaded.exit_code, Some(0));

        // (b) The SIGTERM race: WE sent the signal, the process died from
        // it, and the runner already recorded the signal-derived exit code
        // 143 -- with a status of `failed` from the error line the process
        // wrote on interrupt, or with no status stamped yet. Either way the
        // row is ours: it must become killed/137 (a job that ended on our
        // SIGTERM is a killed job, whatever the reaper wrote first).
        let mut signalled = make_test_metadata("kmksig", "p", 0);
        signalled.status = Some(JobStatus::Failed);
        signalled.exit_code = Some(143);
        signalled.save(temp_dir.path()).unwrap();
        assert!(
            mark_job_killed(temp_dir.path(), "kmksig", 0, None).unwrap(),
            "a row carrying our signal's exit 143 must become killed"
        );
        let reloaded = JobMetadata::load(temp_dir.path(), "kmksig").unwrap();
        assert_eq!(reloaded.status, Some(JobStatus::Killed));
        assert_eq!(reloaded.exit_code, Some(137));

        let mut bare = make_test_metadata("kmkbare", "p", 0);
        bare.exit_code = Some(143);
        bare.save(temp_dir.path()).unwrap();
        assert!(
            mark_job_killed(temp_dir.path(), "kmkbare", 0, None).unwrap(),
            "an exit-143 row with no status stamped must become killed"
        );
        let reloaded = JobMetadata::load(temp_dir.path(), "kmkbare").unwrap();
        assert_eq!(reloaded.status, Some(JobStatus::Killed));
        assert_eq!(reloaded.exit_code, Some(137));

        // (c) A row already marked killed is left exactly as-is.
        let mut killed = make_test_metadata("kmkdone2", "p", 0);
        killed.status = Some(JobStatus::Killed);
        killed.exit_code = Some(137);
        killed.save(temp_dir.path()).unwrap();
        assert!(!mark_job_killed(temp_dir.path(), "kmkdone2", 0, None).unwrap());
        let reloaded = JobMetadata::load(temp_dir.path(), "kmkdone2").unwrap();
        assert_eq!(reloaded.status, Some(JobStatus::Killed));
        assert_eq!(reloaded.exit_code, Some(137));

        // A running attempt with no exit code yet is still markable (the
        // normal kill path).
        let mut running = make_test_metadata("kmkrund", "p", 0);
        running.status = Some(JobStatus::Running);
        running.pid = Some(999);
        running.save(temp_dir.path()).unwrap();
        assert!(mark_job_killed(temp_dir.path(), "kmkrund", 0, None).unwrap());
        let reloaded = JobMetadata::load(temp_dir.path(), "kmkrund").unwrap();
        assert_eq!(reloaded.status, Some(JobStatus::Killed));
        assert_eq!(reloaded.exit_code, Some(137));

        // (d) A delayed kill aimed at a superseded attempt is a no-op
        // regardless of the row's state: the retry_count guard keeps it
        // exactly as the newer attempt left it.
        let mut stale = make_test_metadata("kmkstale", "p", 0);
        stale.retry_count = 3;
        stale.status = Some(JobStatus::Running);
        stale.save(temp_dir.path()).unwrap();
        assert!(
            !mark_job_killed(temp_dir.path(), "kmkstale", 2, None).unwrap(),
            "a stale retry_count must skip the kill update"
        );
        let reloaded = JobMetadata::load(temp_dir.path(), "kmkstale").unwrap();
        assert_eq!(reloaded.status, Some(JobStatus::Running));
        assert_eq!(reloaded.exit_code, None);
    }

    #[test]
    fn test_insert_new_fails_on_existing_id() {
        let temp_dir = tempfile::tempdir().unwrap();
        let meta = make_test_metadata("ins01", "p", 0);
        meta.insert_new(temp_dir.path(), None).unwrap();
        assert_eq!(
            JobMetadata::load(temp_dir.path(), "ins01").unwrap().job_id,
            "ins01"
        );

        // A second insert of the SAME id must error, not overwrite:
        // a generated-id collision (upsert via save) would silently
        // destroy the first job's row.
        let other_row = make_test_metadata("ins01", "OVERRUN", 0);
        let err = other_row.insert_new(temp_dir.path(), None).unwrap_err();
        let msg = format!("{:#}", err);
        assert!(
            msg.contains("already exists"),
            "collision must be reported, got: {}",
            msg
        );
        let untouched = JobMetadata::load(temp_dir.path(), "ins01").unwrap();
        assert_eq!(
            untouched.project, "p",
            "existing row must not be overwritten"
        );
    }

    #[test]
    fn test_find_uuid_in_line_multibyte_does_not_panic() {
        // Byte window: a 2-byte 'é' (0xC3 0xA9) followed by 7 'a's and
        // '-' at byte offsets 9/14/19/24. For i=1 the window [1..37)
        // starts INSIDE the first char: the old `&line[i..i + 36]`
        // panicked there, the range-checked `line.get` skips it.
        let mut bytes: Vec<u8> = vec![0xC3, 0xA9];
        bytes.extend(std::iter::repeat_n(b'a', 7)); // idx 2..=8
        bytes.push(b'-'); // idx 9
        bytes.extend(std::iter::repeat_n(b'a', 4)); // idx 10..=13
        bytes.push(b'-'); // idx 14
        bytes.extend(std::iter::repeat_n(b'a', 4)); // idx 15..=18
        bytes.push(b'-'); // idx 19
        bytes.extend(std::iter::repeat_n(b'a', 4)); // idx 20..=23
        bytes.push(b'-'); // idx 24
        bytes.extend(std::iter::repeat_n(b'a', 12)); // idx 25..=36
        bytes.push(b' '); // idx 37
        let line = String::from_utf8(bytes).unwrap();
        assert_eq!(line.len(), 38);
        assert!(
            !line.is_char_boundary(1),
            "test setup: byte 1 must sit inside a multibyte char"
        );
        assert_eq!(find_uuid_in_line(&line), None);

        // A well-aligned uuid right after multibyte text is still found.
        let line2 = "é 8f14e45f-ceea-467f-a96f-4208246a6a34";
        assert_eq!(
            find_uuid_in_line(line2),
            Some("8f14e45f-ceea-467f-a96f-4208246a6a34".to_string())
        );
    }

    #[test]
    fn test_compute_status_tolerates_invalid_utf8_log() {
        let temp_dir = tempfile::tempdir().unwrap();
        let mut meta = make_test_metadata("lossy01", "p", 0);
        meta.exit_code = Some(0);
        meta.save(temp_dir.path()).unwrap();

        // One invalid byte anywhere in the log used to abort the whole
        // read (unwrap_or_default -> ""), misclassifying the finished job
        // as Incomplete. Lossy decoding must keep the SUCCESS line.
        fs::create_dir_all(JobMetadata::log_dir(temp_dir.path())).unwrap();
        let mut log_bytes: Vec<u8> = vec![0xFF, 0xFE, b'\n'];
        log_bytes
            .extend_from_slice(br#"{"conversation_id":"c1","status":"SUCCESS","response":"done"}"#);
        fs::write(
            JobMetadata::log_path(temp_dir.path(), "lossy01"),
            &log_bytes,
        )
        .unwrap();

        assert_eq!(
            compute_status(&meta, temp_dir.path()),
            JobStatus::Done,
            "a log with one invalid UTF-8 byte must not be treated as empty"
        );
    }

    #[test]
    fn test_quota_exhaustion_scan_covered_by_retry_marker() {
        // `kubeadp-cli job retry` appends this banner between attempts.
        let banner = "==================== RETRY AT 2026-01-01T00:00:00+00:00 ====================";

        // A quota error in the SUPERSEDED attempt must not mark the job
        // QuotaExhausted once attempt 2 succeeds.
        let recovered = format!(
            "upstream: rate limit exceeded\n{}\n\n{{\"status\":\"SUCCESS\",\"response\":\"done\"}}\n",
            banner
        );
        assert_eq!(
            determine_status_from_signals(Some(0), &recovered),
            JobStatus::Done,
            "quota signal before the last retry marker must not win over attempt 2's SUCCESS"
        );

        // A quota signal in the LAST attempt still classifies the job.
        let quota_last = format!(
            "attempt one fine\n{}\n\nupstream error: too many requests\n",
            banner
        );
        assert_eq!(
            determine_status_from_signals(Some(1), &quota_last),
            JobStatus::QuotaExhausted,
            "quota signal after the last retry marker must still win"
        );

        // The discriminating case: attempt 1 hit the provider's quota,
        // attempt 2 ran but ended with a structured error. The quota
        // signal is in the SUPERSEDED attempt, so the job is Failed, not
        // QuotaExhausted (the old whole-log scan returned QuotaExhausted).
        let error_after_quota = format!(
            "gRPC: RESOURCE_EXHAUSTED insufficient_quota\n{}\n\n{{\"status\":\"ERROR\",\"error\":\"tool failed\"}}\n",
            banner
        );
        assert_eq!(
            determine_status_from_signals(Some(1), &error_after_quota),
            JobStatus::Failed,
            "a quota signal only in the superseded attempt must not win over the last attempt's structured error"
        );

        // No marker (single attempt): whole-log behavior unchanged.
        assert_eq!(
            determine_status_from_signals(Some(137), "request rejected: quota exceeded"),
            JobStatus::QuotaExhausted
        );
        // Unit behavior of the windowing helper.
        assert!(last_attempt_log("no markers at all rate limit").contains("rate limit"));
        let windowed = format!("old rate limit\n{}\n\nnew attempt\n", banner);
        let tail = last_attempt_log(&windowed);
        assert!(tail.contains("new attempt"));
        assert!(!tail.contains("old rate limit"));
    }

    #[test]
    fn test_status_signals_are_scoped_to_last_attempt() {
        // Banner written by `kubeadp-cli job retry` between attempts (same exact
        // shape as in `last_attempt_log` tests above).
        let banner = "==================== RETRY AT 2026-01-01T00:00:00+00:00 ====================";

        // Scenario A: attempt 1 was cut off with a pending background task,
        // attempt 2 then succeeds with a structured SUCCESS. The notice left
        // behind by the SUPERSEDED attempt must not pin the job Incomplete
        // forever (the old whole-log scan picked it up).
        let recovered_bg = format!(
            "Kicking off the long build in the background...\nterminating 1 background task(s) on exit\n{{\"status\":\"SUCCESS\",\"response\":\"will report once the build finishes\"}}\n{}\n\nRunning integration tests...\n{{\"status\":\"SUCCESS\",\"response\":\"All tests passed.\"}}\n",
            banner
        );
        assert_eq!(
            determine_status_from_signals(Some(0), &recovered_bg),
            JobStatus::Done,
            "a pending-background-task notice only in the superseded attempt must not pin the job Incomplete"
        );
        assert_eq!(
            extract_final_response(&recovered_bg).as_deref(),
            Some("All tests passed."),
            "the final response must come from the last attempt, not the old 'will wait' promise"
        );

        // Scenario B: attempt 1 ends with a structured SUCCESS, follow-up
        // attempt 2 crashes without any JSON at all. The scan must not go
        // back past the retry banner and re-report attempt 1's SUCCESS as the
        // current outcome.
        let crashed_after_success = format!(
            "{{\"status\":\"SUCCESS\",\"response\":\"first attempt done\"}}\n{}\n\nattempt two started\nsegfault (core dumped)\n",
            banner
        );
        assert_eq!(
            determine_status_from_signals(Some(137), &crashed_after_success),
            JobStatus::SelfTerminated,
            "a SUCCESS from the superseded attempt must not be re-reported once the last attempt crashed (137, no JSON)"
        );
        assert_eq!(
            determine_status_from_signals(None, &crashed_after_success),
            JobStatus::SelfTerminated,
            "a SUCCESS from the superseded attempt must not be re-reported once the last attempt crashed (no exit code)"
        );
        assert_eq!(
            extract_final_response(&crashed_after_success),
            None,
            "no structured line in the last attempt means no final response"
        );

        // Signals in the LAST attempt must still win (no over-windowing).
        let still_pending = format!(
            "plain attempt one\n{}\n\nterminating 1 background task(s) on exit\n{{\"status\":\"SUCCESS\",\"response\":\"I will wait\"}}\n",
            banner
        );
        assert_eq!(
            determine_status_from_signals(Some(0), &still_pending),
            JobStatus::Incomplete,
            "a pending-background-task notice in the LAST attempt must still force Incomplete"
        );
        assert_eq!(
            extract_final_response(&still_pending).as_deref(),
            Some("I will wait")
        );
    }

    // ---------------------------------------------------------------------
    // stream-json (`--output-format stream-json`) log handling. The fixtures
    // mirror /workspace/in/stream-success.ndjson and
    // /workspace/in/stream-error.ndjson (real antigravity stream output); only the
    // very long `tools` array in the real init event is trimmed down.
    // ---------------------------------------------------------------------
    const STREAM_SUCCESS_LOG: &str = r#"{"event":"init","conversation_id":"67b3c7c6-9bd7-48e8-8eb6-6cecf92565a8","init":{"model":"gemini-3.8-flash-low","cwd":"/tmp/sj","tools":["run_command","read_url_content","send_message"],"permission_mode":"always-proceed"}}
{"event":"step_update","step_update":{"conversation_id":"67b3c7c6-9bd7-48e8-8eb6-6cecf92565a8","step_index":0,"state":"DONE","step_type":"user_input"}}
{"event":"step_update","step_update":{"conversation_id":"67b3c7c6-9bd7-48e8-8eb6-6cecf92565a8","step_index":1,"state":"DONE","step_type":"agent_response","duration_seconds":2.6094502090000002,"usage":{"input_tokens":11757,"output_tokens":55,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":11812}}}
{"event":"step_update","step_update":{"conversation_id":"67b3c7c6-9bd7-48e8-8eb6-6cecf92565a8","step_index":2,"state":"ACTIVE","step_type":"tool","tool_name":"run_command","tool_info":{"name":"run_command","parameters":{"CommandLine":"echo hello"}}}}
{"event":"step_update","step_update":{"conversation_id":"67b3c7c6-9bd7-48e8-8eb6-6cecf92565a8","step_index":2,"state":"DONE","step_type":"tool","tool_name":"run_command","duration_seconds":0.075699115,"tool_info":{"name":"run_command","parameters":{"CommandLine":"echo hello"},"output":"hello\r\n"}}}
{"event":"step_update","step_update":{"conversation_id":"67b3c7c6-9bd7-48e8-8eb6-6cecf92565a8","step_index":3,"state":"DONE","step_type":"agent_response","text_delta":"done\n","duration_seconds":2.389726535,"usage":{"input_tokens":11889,"output_tokens":1,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":11890}}}
{"event":"result","result":{"conversation_id":"67b3c7c6-9bd7-48e8-8eb6-6cecf92565a8","status":"SUCCESS","response":"done\n","duration_seconds":5.481872132,"num_turns":1,"usage":{"input_tokens":23646,"output_tokens":56,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":23702}}}
"#;

    const STREAM_ERROR_LOG: &str = r#"{"event":"result","result":{"conversation_id":"","status":"ERROR","response":"","error":"invalid model selection (--model \"no-such-model-xyz\" --effort \"\"): model no-such-model-xyz is not recognized as a known model or custom model in settings\nAvailable models:\n  Gemini 3.8 Flash (High)\n  GPT-OSS 120B (Medium)","duration_seconds":0,"num_turns":0,"usage":{"input_tokens":0,"output_tokens":0,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":0}}}
"#;

    #[test]
    fn test_stream_json_success_log() {
        // A full `--output-format stream-json` run: an init event, several
        // step_update events, and a terminal `event:"result"` SUCCESS line.
        // The status must be derived from the NESTED `result.status`, and the
        // final response from the nested `result.response` ("done\n").
        assert_eq!(
            determine_status_from_signals(Some(0), STREAM_SUCCESS_LOG),
            JobStatus::Done,
            "a stream-json SUCCESS result line must classify the job Done"
        );
        assert_eq!(
            extract_final_response(STREAM_SUCCESS_LOG).as_deref(),
            Some("done\n"),
            "the final response must come from the nested result.response"
        );
        // The init event carries the conversation id at the TOP level (Pattern 0),
        // which the nested result line (Pattern 2) would also recover.
        assert_eq!(
            extract_conversation_id(STREAM_SUCCESS_LOG).as_deref(),
            Some("67b3c7c6-9bd7-48e8-8eb6-6cecf92565a8"),
            "the init event's top-level conversation_id must be extracted"
        );
    }

    #[test]
    fn test_stream_json_error_log() {
        // A run that dies before the first turn: a single `event:"result"`
        // line with `status:"ERROR"` and an `error` string, and an EMPTY
        // conversation_id.
        assert_eq!(
            determine_status_from_signals(Some(1), STREAM_ERROR_LOG),
            JobStatus::Failed,
            "a stream-json ERROR result line must classify the job Failed"
        );
        assert_eq!(
            determine_status_from_signals(Some(0), STREAM_ERROR_LOG),
            JobStatus::Failed,
            "a stream-json ERROR result line is Failed regardless of exit code"
        );
        // An empty conversation_id must not yield a bogus id.
        assert_eq!(
            extract_conversation_id(STREAM_ERROR_LOG),
            None,
            "an empty conversation_id in the stream result line must not yield a spurious id"
        );
    }

    #[test]
    fn test_stream_json_background_task_signal_skips_step_update() {
        // A `step_update` line whose `text_delta` QUOTES antigravity's exit notice must
        // NOT trigger the pending-background-task signal: the text is the
        // agent's own narrative inside a JSON event, not antigravity's plain-text
        // notice (the JSON line is skipped wholesale).
        let quoted_in_step = r#"{"event":"step_update","step_update":{"conversation_id":"c1","step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"The log said: terminating 1 background task(s) on exit, so the build was cut off."}}"#;
        assert!(
            !has_pending_background_task_signal(quoted_in_step),
            "a quoted notice inside a step_update text_delta must not trigger"
        );

        // But antigravity's own plain-text notice (a non-JSON line) still triggers.
        let plain_notice = "terminating 1 background task(s) on exit";
        assert!(
            has_pending_background_task_signal(plain_notice),
            "antigravity's plain-text notice must still trigger"
        );
    }

    #[test]
    fn test_stream_json_quota_signal_skips_step_update() {
        // A `step_update` line quoting rate-limit wording (the agent reading
        // docs) must NOT be a quota signal.
        let quoted_in_step = r#"{"event":"step_update","step_update":{"conversation_id":"c1","step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"Note: you will hit the rate limit if you send too many requests."}}"#;
        assert!(
            !has_quota_exhaustion_signal(quoted_in_step),
            "rate-limit wording inside a step_update must not trigger the quota signal"
        );

        // But a real `event:"result"` ERROR line carrying a quota marker does.
        let quota_result = r#"{"event":"result","result":{"conversation_id":"c1","status":"ERROR","response":"","error":"quota exceeded"}}"#;
        assert!(
            has_quota_exhaustion_signal(quota_result),
            "a quota marker in the result error text must trigger the quota signal"
        );
    }

    #[test]
    fn test_stream_json_retry_scoping() {
        let banner = "==================== RETRY AT 2026-01-01T00:00:00+00:00 ====================";

        // Attempt 1 (superseded) ends with a stream SUCCESS; attempt 2 ends
        // with a stream ERROR. Only attempt 2 counts: the job is Failed, and
        // the final response must NOT leak from the superseded attempt.
        let mixed = format!(
            "{}\n{}\n\n{}\n",
            r#"{"event":"result","result":{"conversation_id":"c1","status":"SUCCESS","response":"first attempt done"}}"#,
            banner,
            r#"{"event":"result","result":{"conversation_id":"c1","status":"ERROR","response":"","error":"tool failed"}}"#
        );
        assert_eq!(
            determine_status_from_signals(Some(1), &mixed),
            JobStatus::Failed,
            "a stream ERROR in the last attempt must win over a superseded stream SUCCESS"
        );
        assert_eq!(
            extract_final_response(&mixed).as_deref(),
            Some(""),
            "the final response must not leak from the superseded attempt"
        );

        // The reverse: a step_update quoting the pending-task notice in attempt
        // 1 must not pin the job Incomplete once attempt 2 succeeds.
        let recovered = format!(
            "{}\n{}\n\n{}\n",
            r#"{"event":"step_update","step_update":{"conversation_id":"c1","step_index":1,"state":"DONE","step_type":"agent_response","text_delta":"terminating 1 background task(s) on exit"}}"#,
            banner,
            r#"{"event":"result","result":{"conversation_id":"c1","status":"SUCCESS","response":"all good"}}"#
        );
        assert_eq!(
            determine_status_from_signals(Some(0), &recovered),
            JobStatus::Done,
            "a quoted notice in the superseded attempt must not pin the job Incomplete"
        );
        assert_eq!(
            extract_final_response(&recovered).as_deref(),
            Some("all good")
        );
    }

    #[test]
    fn test_stream_json_conversation_id_sources() {
        // With no init line present, the id nested in the result line
        // (result.conversation_id) is still recovered by Pattern 2.
        let result_only = r#"{"event":"result","result":{"conversation_id":"67b3c7c6-9bd7-48e8-8eb6-6cecf92565a8","status":"SUCCESS","response":"done"}}"#;
        assert_eq!(
            extract_conversation_id(result_only).as_deref(),
            Some("67b3c7c6-9bd7-48e8-8eb6-6cecf92565a8"),
            "the conversation id nested in the result line must still be recovered"
        );
    }

    #[test]
    fn test_extract_conversation_id_from_log_tolerates_invalid_utf8() {
        let temp_dir = tempfile::tempdir().unwrap();
        fs::create_dir_all(JobMetadata::log_dir(temp_dir.path())).unwrap();
        let log_path = JobMetadata::log_path(temp_dir.path(), "lossy02");

        // An invalid UTF-8 byte (0xFF) before the line carrying the
        // conversation id: the read must not fail and lose the id just
        // because of that one byte (compute_status decodes the same file
        // lossily; `read_to_string` used to return Err here).
        let mut bytes: Vec<u8> = vec![0xFF];
        bytes.extend_from_slice(b"noise from a crashed tool\n");
        bytes.extend_from_slice(b"Conversation ID: 12345678-1234-1234-1234-123456789abc\n");
        fs::write(&log_path, &bytes).unwrap();

        assert_eq!(
            extract_conversation_id_from_log(&log_path).as_deref(),
            Some("12345678-1234-1234-1234-123456789abc"),
            "a stray invalid byte must not make the conversation-id extraction fail"
        );

        // A missing log still yields None (no accidental panic/unwrap).
        assert_eq!(
            extract_conversation_id_from_log(&temp_dir.path().join("missing.log")),
            None
        );
    }

    #[test]
    fn test_compute_status_running_before_monitor_writes_pid() {
        // A freshly created (or freshly re-claimed) job has no pid yet -- the
        // monitor writes it only after the process starts. During that gap
        // the row must still report Running, not a terminal status derived
        // from the empty log (which made `wait` exit early and let `gc`
        // prune the starting job).
        let temp_dir = tempfile::tempdir().unwrap();

        let mut fresh = make_test_metadata("freshrun01", "p", 0);
        fresh.status = Some(JobStatus::Running);
        fresh.save(temp_dir.path()).unwrap();
        assert_eq!(
            compute_status(&fresh, temp_dir.path()),
            JobStatus::Running,
            "a fresh job with no pid recorded yet must still be Running during the pid-write gap"
        );

        // The same shape but created long ago is an orphaned row of a dead
        // server: it must still classify from the log (empty log ->
        // SelfTerminated) so `retry` can resume it and gc can consider it --
        // the freshness guard must not run forever.
        let mut orphan = make_test_metadata("orphaned01", "p", 0);
        orphan.created_at = Utc::now() - Duration::minutes(30);
        orphan.status = Some(JobStatus::Running);
        orphan.save(temp_dir.path()).unwrap();
        assert_eq!(
            compute_status(&orphan, temp_dir.path()),
            JobStatus::SelfTerminated,
            "a stale pidless 'running' row must still classify from the log"
        );
    }

    #[test]
    fn test_compute_status_pid_without_start_time_uses_cmdline_fallback() {
        use std::process::Command;

        // Rows without a recorded pid_start_time must not trust the PID
        // blindly: the process must still look like a job process.
        /// Reaps the child in `Drop` (kill + wait) so both test processes are
        /// cleaned up even when an assertion in the middle of the test panics.
        struct ChildGuard(std::process::Child);

        impl Drop for ChildGuard {
            fn drop(&mut self) {
                let _ = self.0.kill();
                let _ = self.0.wait();
            }
        }

        /// Polls `/proc/<pid>/cmdline` until it starts with `prefix` (at most
        /// `timeout`, one check every 10 ms). Returns the observed cmdline.
        fn poll_cmdline_prefix(pid: u32, prefix: &str, timeout: std::time::Duration) -> String {
            let deadline = std::time::Instant::now() + timeout;
            loop {
                if let Ok(bytes) = std::fs::read(format!("/proc/{}/cmdline", pid)) {
                    let s = String::from_utf8_lossy(&bytes).to_string();
                    if s.starts_with(prefix) {
                        return s;
                    }
                }
                if std::time::Instant::now() >= deadline {
                    panic!(
                        "timed out waiting for /proc/{}/cmdline to start with '{}'",
                        pid, prefix
                    );
                }
                std::thread::sleep(std::time::Duration::from_millis(10));
            }
        }

        //
        // `exec -a` is a bash-ism (the `sh` on this system is dash, which
        // dies immediately on it), so the renamed process must be spawned
        // with bash explicitly; the children live behind `ChildGuard`s so
        // they are killed and reaped on any early panic.
        let job_like = ChildGuard(
            Command::new("sleep")
                .arg("30")
                .spawn()
                .expect("spawn sleep"),
        );
        let not_a_job = ChildGuard(
            Command::new("bash")
                .arg("-c")
                .arg("exec -a zzz sleep 30")
                .spawn()
                .expect("spawn renamed sleep"),
        );

        let sleep_pid = job_like.0.id();
        let zzz_pid = not_a_job.0.id();

        // Wait until both children's cmdlines are actually observable
        // (bash may briefly exist before the exec replaces it).
        let sleep_cmd = poll_cmdline_prefix(sleep_pid, "sleep", std::time::Duration::from_secs(5));
        let zzz_cmd = poll_cmdline_prefix(zzz_pid, "zzz", std::time::Duration::from_secs(5));
        assert!(
            sleep_cmd.contains("sleep"),
            "test process 'sleep 30' cmdline must be observable: {:?}",
            sleep_cmd
        );
        assert!(
            zzz_cmd.starts_with("zzz"),
            "renamed process cmdline must start with 'zzz': {:?}",
            zzz_cmd
        );

        assert!(
            is_job_process_cmdline(sleep_pid),
            "test process 'sleep 30' must match the job-process pattern"
        );
        assert!(
            !is_job_process_cmdline(zzz_pid),
            "a renamed process (cmdline 'zzz 30') must not match"
        );

        let temp_dir = tempfile::tempdir().unwrap();
        let mut meta = make_test_metadata("nofbst01", "p", 0);
        meta.pid = Some(sleep_pid);
        meta.pid_start_time = None;
        meta.save(temp_dir.path()).unwrap();
        assert_eq!(
            compute_status(&meta, temp_dir.path()),
            JobStatus::Running,
            "plausible cmdline with unknown start time still counts as Running"
        );

        let mut other = make_test_metadata("nofbst02", "p", 0);
        other.pid = Some(zzz_pid);
        other.pid_start_time = None;
        other.save(temp_dir.path()).unwrap();
        assert_eq!(
            compute_status(&other, temp_dir.path()),
            JobStatus::SelfTerminated,
            "a reused PID whose cmdline no longer looks like a job must not report Running"
        );
    }

    #[test]
    fn test_max_runtime_precedence_and_deadline() {
        use chrono::Duration;
        // Parsing goes through the shared duration syntax (same as wait --timeout).
        let limit: Duration = crate::core::commands::gc::parse_duration_string("90s").unwrap();
        assert_eq!(limit, Duration::seconds(90));

        // Precedence: per-job wins over the server default; either one alone
        // is used; neither set -> no limit (the default state).
        assert_eq!(
            effective_max_runtime(Some(limit), Some(Duration::days(1))),
            Some(limit)
        );
        assert_eq!(effective_max_runtime(None, Some(limit)), Some(limit));
        assert_eq!(effective_max_runtime(None, None), None);

        let start = Utc::now();
        // With a limit and a start time: the deadline is start + limit.
        assert_eq!(
            max_runtime_deadline(Some(start), Some(limit)),
            Some(start + limit)
        );
        // No limit -> never expires, regardless of start time.
        assert_eq!(max_runtime_deadline(Some(start), None), None);
        // No recorded start time -> never expires, regardless of limit.
        assert_eq!(max_runtime_deadline(None, Some(limit)), None);

        // Not yet expired (90s limit, 45s in)...
        assert!(!max_runtime_exceeded(
            Some(start),
            Some(limit),
            start + Duration::seconds(45)
        ));
        // ...at the deadline...
        assert!(max_runtime_exceeded(
            Some(start),
            Some(limit),
            start + limit
        ));
        // ...and no limit / no start never expire.
        assert!(!max_runtime_exceeded(
            Some(start),
            None,
            start + Duration::days(3650)
        ));
        assert!(!max_runtime_exceeded(
            None,
            Some(limit),
            start + Duration::days(3650)
        ));

        // Remaining time counts down to (but never below) zero.
        assert_eq!(
            max_runtime_remaining(Some(start), Some(limit), start),
            Some(limit)
        );
        assert_eq!(
            max_runtime_remaining(Some(start), Some(limit), start + Duration::seconds(45)),
            Some(Duration::seconds(45))
        );
        assert_eq!(
            max_runtime_remaining(Some(start), Some(limit), start + limit),
            None
        );
        assert_eq!(max_runtime_remaining(Some(start), None, start), None);
        assert_eq!(max_runtime_remaining(None, Some(limit), start), None);
    }

    #[test]
    fn test_max_runtime_kill_due_decision() {
        use chrono::Duration;
        let limit = Duration::minutes(2);
        let start = Utc::now();

        // A running job with a limit, past its deadline: kill it.
        assert!(max_runtime_kill_due(
            JobStatus::Running,
            Some(start),
            Some(limit),
            start + limit
        ));
        assert!(max_runtime_kill_due(
            JobStatus::Running,
            Some(start),
            Some(limit),
            start + limit + Duration::seconds(30)
        ));

        // A running job that has NOT yet hit the deadline: no kill.
        assert!(!max_runtime_kill_due(
            JobStatus::Running,
            Some(start),
            Some(limit),
            start + Duration::seconds(30)
        ));

        // No limit (None): never killed, no matter how old -- unbounded is
        // exactly today's behavior and must never produce a kill.
        assert!(!max_runtime_kill_due(
            JobStatus::Running,
            Some(start),
            None,
            start + Duration::days(3650)
        ));

        // No recorded start time: never killed even with a limit.
        assert!(!max_runtime_kill_due(
            JobStatus::Running,
            None,
            Some(limit),
            start + Duration::days(3650)
        ));

        // A terminal / non-running job is NEVER killed, even past its deadline:
        // it already has a final status and the enforcer must not touch it.
        assert!(!max_runtime_kill_due(
            JobStatus::Killed,
            Some(start),
            Some(limit),
            start + limit + Duration::hours(1)
        ));
        assert!(!max_runtime_kill_due(
            JobStatus::Done,
            Some(start),
            Some(limit),
            start + limit + Duration::hours(1)
        ));
        assert!(!max_runtime_kill_due(
            JobStatus::Failed,
            Some(start),
            Some(limit),
            start + limit + Duration::hours(1)
        ));
    }

    #[test]
    fn test_max_runtime_metadata_roundtrip() {
        use chrono::Duration;
        let temp_dir = tempfile::tempdir().unwrap();
        let mut meta = make_test_metadata("mxbound1", "p", 0);
        meta.max_runtime = Some(Duration::minutes(5));
        meta.started_at = Some(Utc::now());
        meta.save(temp_dir.path()).unwrap();

        let reloaded = JobMetadata::load(temp_dir.path(), "mxbound1").unwrap();
        assert_eq!(reloaded.max_runtime, Some(Duration::minutes(5)));
        assert!(reloaded.started_at.is_some());

        // And unbounded fields round-trip as None (the default state).
        let mut unbounded = make_test_metadata("mxunbd01", "p", 0);
        unbounded.started_at = Some(Utc::now());
        unbounded.max_runtime = None;
        unbounded.save(temp_dir.path()).unwrap();
        let reloaded = JobMetadata::load(temp_dir.path(), "mxunbd01").unwrap();
        assert_eq!(reloaded.max_runtime, None);
        assert_eq!(
            reloaded.started_at.and_then(|t| t.timestamp_nanos_opt()),
            unbounded.started_at.and_then(|t| t.timestamp_nanos_opt())
        );
    }

    // ---------------------------------------------------------------------
    // claude engine classification (slice S1): `compute_status` on a
    // claude row goes through `determine_status_from_claude`, whose rules are
    // unit-tested here on stream-json log shapes (the black-box suite T172+
    // drives the same paths end to end through the HTTP/CLI surface).
    // ---------------------------------------------------------------------

    /// The canonical claude stream-json terminal shapes the fake harness
    /// emits (see `tests/cli/fake-claude.sh`): a non-error `result` line
    /// carries `subtype` + `result`; an error `result` carries
    /// `subtype:"error"` + `error`; a quota failure surfaces the upstream text
    /// on the error line.
    const CLAUDE_RESULT_OK: &str = r#"{"type":"result","subtype":"success","is_error":false,"result":"CLAUDE-DONE","session_id":"cl1"}"#;
    const CLAUDE_RESULT_ERR: &str =
        r#"{"type":"result","subtype":"error","is_error":true,"error":"boom","session_id":"cl1"}"#;
    const CLAUDE_SYSTEM_ERR: &str =
        r#"{"type":"system","subtype":"error","message":"boom","session_id":"cl1"}"#;
    const CLAUDE_QUOTA: &str = r#"{"type":"result","subtype":"error","is_error":true,"error":"upstream 429 resource_exhausted: rate limit exceeded","session_id":"cl1"}"#;

    #[test]
    fn test_determine_status_from_claude_done() {
        // A non-error terminal `result` is Done regardless of the exit code.
        assert_eq!(
            determine_status_from_claude(Some(0), CLAUDE_RESULT_OK),
            JobStatus::Done
        );
        assert_eq!(
            determine_status_from_claude(Some(1), CLAUDE_RESULT_OK),
            JobStatus::Done,
            "a success result line outranks a stray non-zero exit"
        );
    }

    #[test]
    fn test_determine_status_from_claude_failed() {
        // An error `result` line is Failed for any exit code, and so is a
        // `system`/error line.
        assert_eq!(
            determine_status_from_claude(Some(1), CLAUDE_RESULT_ERR),
            JobStatus::Failed
        );
        assert_eq!(
            determine_status_from_claude(Some(0), CLAUDE_RESULT_ERR),
            JobStatus::Failed,
            "an error result line is Failed regardless of exit code"
        );
        assert_eq!(
            determine_status_from_claude(None, CLAUDE_SYSTEM_ERR),
            JobStatus::Failed
        );
    }

    #[test]
    fn test_determine_status_from_claude_quota() {
        // A quota/rate-limit signal on the terminal error line wins over the
        // plain Failed classification.
        assert_eq!(
            determine_status_from_claude(Some(1), CLAUDE_QUOTA),
            JobStatus::QuotaExhausted
        );
    }

    #[test]
    fn test_determine_status_from_claude_killed() {
        // A kill (137/143) with no error line is SelfTerminated, mirroring
        // the antigravity taxonomy: `kill` marks the row Killed via mark_job_killed,
        // but the signal-based fall-through must agree.
        assert_eq!(
            determine_status_from_claude(Some(137), ""),
            JobStatus::SelfTerminated
        );
        assert_eq!(
            determine_status_from_claude(Some(143), ""),
            JobStatus::SelfTerminated
        );
        // A kill whose log DOES show an error line is Failed, not
        // SelfTerminated.
        assert_eq!(
            determine_status_from_claude(Some(137), CLAUDE_RESULT_ERR),
            JobStatus::Failed
        );
    }

    #[test]
    fn test_determine_status_from_claude_incomplete_vs_self_terminated() {
        // Exit 0 with no terminal success line is Incomplete.
        assert_eq!(
            determine_status_from_claude(Some(0), "no result line here"),
            JobStatus::Incomplete
        );
        // No exit code and no error line is SelfTerminated (cut short).
        assert_eq!(
            determine_status_from_claude(None, ""),
            JobStatus::SelfTerminated
        );
        // Non-zero exit (non-kill signal) with no error line is Failed.
        assert_eq!(determine_status_from_claude(Some(3), ""), JobStatus::Failed);
    }

    #[test]
    fn test_determine_status_from_claude_rejects_stale_attempt() {
        // A terminal `result` from a superseded attempt must not classify the
        // current one (last_attempt scoping, as in the antigravity scan).
        let stale_then_fail = format!(
            "{}\n==================== RETRY AT 2024-01-01T00:00:00Z ====================\n{}",
            CLAUDE_RESULT_OK, CLAUDE_RESULT_ERR
        );
        assert_eq!(
            determine_status_from_claude(Some(1), &stale_then_fail),
            JobStatus::Failed,
            "a stale success from a previous attempt must not win over the latest error"
        );
        let stale_err_then_ok = format!(
            "{}\n==================== RETRY AT 2024-01-01T00:00:00Z ====================\n{}",
            CLAUDE_RESULT_ERR, CLAUDE_RESULT_OK
        );
        assert_eq!(
            determine_status_from_claude(Some(0), &stale_err_then_ok),
            JobStatus::Done,
            "a stale error from a previous attempt must not override the latest success"
        );
    }

    #[test]
    fn test_claude_structured_text_success() {
        // The `result` command surfaces the text payload: a success `result`
        // line yields its `result` text as Success.
        let (status, text) = claude_structured_text(CLAUDE_RESULT_OK).unwrap();
        assert_eq!(status, StructuredStatus::Success);
        assert_eq!(text, "CLAUDE-DONE");
        assert!(
            claude_structured_text(
                r#"{"type":"assistant","content":[{"type":"text","text":"mid"}]}"#
            )
            .is_none(),
            "assistant lines are not terminal result lines"
        );
    }

    #[test]
    fn test_claude_structured_text_error() {
        // An error `result` line yields its `error` text as Error; a
        // `system`/error line yields its `message`.
        let (status, text) = claude_structured_text(CLAUDE_RESULT_ERR).unwrap();
        assert_eq!(status, StructuredStatus::Error);
        assert_eq!(text, "boom");
        let (status, text) = claude_structured_text(CLAUDE_SYSTEM_ERR).unwrap();
        assert_eq!(status, StructuredStatus::Error);
        assert_eq!(text, "boom");
    }

    #[test]
    fn test_claude_structured_text_error_carries_result_field() {
        // Defect 2 (S1): the real claude error shape carries the reason
        // in the `result` field with NO `error` field at all (an
        // authentication/session failure, e.g. "Failed to authenticate: OAuth
        // session expired ..."). The text surfacing must prefer `result` so
        // `kubeadp-cli job result` reports the reason instead of the empty string.
        let authfail = r#"{"type":"result","subtype":"error","is_error":true,"result":"Failed to authenticate: OAuth session expired and could not be refreshed","session_id":"cl1"}"#;
        let (status, text) = claude_structured_text(authfail).unwrap();
        assert_eq!(status, StructuredStatus::Error);
        assert_eq!(
            text,
            "Failed to authenticate: OAuth session expired and could not be refreshed"
        );
        assert_eq!(
            determine_status_from_claude(Some(1), authfail),
            JobStatus::Failed,
            "the auth/expired-session error shape must classify the job failed"
        );

        // An error `result` that carries BOTH fields keeps the `result` text
        // (it is the run's terminal message) over `error`.
        let both = r#"{"type":"result","subtype":"error","is_error":true,"result":"model no-such-model-xyz is not recognized","error":"x","session_id":"cl1"}"#;
        let (status, text) = claude_structured_text(both).unwrap();
        assert_eq!(status, StructuredStatus::Error);
        assert_eq!(text, "model no-such-model-xyz is not recognized");

        // A blank `result` on an error line falls back to `error` (unchanged
        // behaviour).
        let blank = r#"{"type":"result","subtype":"error","is_error":true,"result":"","error":"boom","session_id":"cl1"}"#;
        let (_, text) = claude_structured_text(blank).unwrap();
        assert_eq!(text, "boom");
    }

    #[test]
    fn test_extract_final_response_error_shapes() {
        // The full failed-claude log from the live bug: a synthetic assistant
        // message (model "<synthetic>") carrying the reason text, a
        // `[claude-code:...]` log line, and a final error `result` whose
        // `result` field holds the same text. `extract_final_response` must
        // surface that text (so `kubeadp-cli job result --json` reports it), and the
        // job must classify `failed`.
        let authfail_log = r#"[claude-code:unrecognized_model] Failed to authenticate: OAuth session expired and could not be refreshed
{"type":"assistant","message":{"role":"assistant","model":"<synthetic>","content":[{"type":"text","text":"Failed to authenticate: OAuth session expired and could not be refreshed"}]},"session_id":"cl1"}
{"type":"result","subtype":"error","is_error":true,"result":"Failed to authenticate: OAuth session expired and could not be refreshed","session_id":"cl1"}
"#;
        assert_eq!(
            extract_final_response(authfail_log).as_deref(),
            Some("Failed to authenticate: OAuth session expired and could not be refreshed"),
            "the auth-failure reason must be surfaced from the error result"
        );
        assert_eq!(
            determine_status_from_claude(Some(1), authfail_log),
            JobStatus::Failed,
            "the auth-failure log must classify the job failed"
        );

        // The unrecognized-model variant (same shape, different message).
        let model_log = r#"[claude-code:unrecognized_model] Error: model not recognized
{"type":"assistant","message":{"role":"assistant","model":"<synthetic>","content":[{"type":"text","text":"Error: model not recognized"}]},"session_id":"cl1"}
{"type":"result","subtype":"error","is_error":true,"result":"Error: model not recognized","session_id":"cl1"}
"#;
        assert_eq!(
            extract_final_response(model_log).as_deref(),
            Some("Error: model not recognized")
        );
        assert_eq!(
            determine_status_from_claude(Some(1), model_log),
            JobStatus::Failed
        );
    }

    #[test]
    fn test_claude_fallback_error_text_chain() {
        // Defect 2 fallback chain (_HL-71 S1_). When a claude job fails but
        // the log has NO terminal error `result` line, the error reason must
        // still surface: link 1 = the last synthetic `assistant` message text,
        // link 2 = the last non-JSON log line. A non-claude log must NOT match
        // (an antigravity tail of plain chatter is not an error reason).

        // Link 1: only the synthetic assistant message carries the reason; no
        // agent_error `result` line at all.
        let synthetic_only = r#"[claude-code:unrecognized_model] Failed to authenticate: OAuth session expired
{"type":"assistant","message":{"role":"assistant","model":"<synthetic>","content":[{"type":"text","text":"Failed to authenticate: OAuth session expired and could not be refreshed"}]},"session_id":"cl1"}
"#;
        assert_eq!(
            claude_fallback_error_text(synthetic_only).as_deref(),
            Some("Failed to authenticate: OAuth session expired and could not be refreshed"),
            "synthetic assistant text must be the reason fallback"
        );

        // Link 1 must pick the LAST synthetic message when several exist.
        let multi = r#"{"type":"assistant","message":{"role":"assistant","model":"<synthetic>","content":[{"type":"text","text":"first reason"}]},"session_id":"cl1"}
{"type":"assistant","message":{"role":"assistant","model":"<synthetic>","content":[{"type":"text","text":"final reason"}]},"session_id":"cl1"}
"#;
        assert_eq!(
            claude_fallback_error_text(multi).as_deref(),
            Some("final reason"),
            "the last synthetic assistant text wins"
        );

        // Link 2: claude-shaped log (a `[claude-code:...]` marker), no
        // synthetic message -> the last non-JSON line is the reason. The
        // JSON event itself is excluded.
        let marker_only = "[claude-code:unrecognized_model] Error: model not recognized\n{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"result\":\"x\",\"session_id\":\"cl1\"}\n";
        assert_eq!(
            claude_fallback_error_text(marker_only).as_deref(),
            Some("[claude-code:unrecognized_model] Error: model not recognized"),
            "the last non-JSON line is the marker text"
        );

        // A claude log whose last non-JSON line is chatter still surfaces that
        // line (no better signal; the job did fail).
        let chatter = "some plain agent chatter\n{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false,\"result\":\"ok\",\"session_id\":\"cl1\"}\n";
        assert_eq!(
            claude_fallback_error_text(chatter).as_deref(),
            Some("some plain agent chatter")
        );

        // Non-claude logs must never match: no marker and no claude JSON event
        // (an antigravity run, or pure chatter) -> None.
        let antigravity_tail = "agent chatter only\nno structured terminal line\n";
        assert_eq!(
            claude_fallback_error_text(antigravity_tail),
            None,
            "an antigravity-chatter tail must never be surfaced as a claude reason"
        );
        let antigravity_structured = r#"{"conversation_id":"c1","status":"SUCCESS","response":"done"}
"#;
        assert_eq!(
            claude_fallback_error_text(antigravity_structured),
            None,
            "an antigravity structured log must not match the claude fallback"
        );

        // The fallback respects the last-attempt boundary (a synthetic failed
        // message in a superseded attempt must not be surfaced).
        let retried = format!(
            "{}\n==================== RETRY AT 2026-01-01T00:00:00Z ====================\n",
            r#"{"type":"assistant","message":{"role":"assistant","model":"<synthetic>","content":[{"type":"text","text":"first attempt failed"}]},"session_id":"cl1"}"#
        );
        assert_eq!(
            claude_fallback_error_text(&retried),
            None,
            "a synthetic reason from a superseded attempt is not surfaced"
        );
        let retried2 = "first attempt chatter\n==================== RETRY AT 2026-01-01T00:00:00Z ====================\n[claude-code:unrecognized_model] Error: second attempt model\n".to_owned();
        assert_eq!(
            claude_fallback_error_text(&retried2).as_deref(),
            Some("[claude-code:unrecognized_model] Error: second attempt model"),
            "the last non-JSON line of the LAST attempt is the reason"
        );
    }

    #[test]
    fn test_compute_status_dispatches_on_engine_field() {
        // The recorded `engine` selects the status taxonomy whose stream the
        // job log carries (antigravity's classifier also recognises claude's
        // stream-json `result` lines via the shared `scan_final_structured`,
        // so the divergence is the OTHER direction): a claude row is
        // classified ONLY by claude terminal shapes, so an antigravity-shaped log on
        // a claude row is Incomplete, while the same log on an antigravity row is
        // Done. This proves `compute_status` dispatches on `meta.engine`.
        let temp_dir = tempfile::tempdir().unwrap();

        let antigravity_done = r#"{"conversation_id":"c1","status":"SUCCESS","response":"ok"}"#;

        let mut claude_meta = make_test_metadata("cledsp01", "proj", 0);
        claude_meta.engine = Some("claude-code".to_string());
        claude_meta.pid = None;
        claude_meta.exit_code = Some(0);
        claude_meta.status = None;
        claude_meta.save(temp_dir.path()).unwrap();
        std::fs::create_dir_all(JobMetadata::log_dir(temp_dir.path())).unwrap();
        let log_path = JobMetadata::log_path(temp_dir.path(), "cledsp01");
        std::fs::write(&log_path, antigravity_done).unwrap();
        assert_eq!(
            compute_status(&claude_meta, temp_dir.path()),
            JobStatus::Incomplete,
            "a claude row must not take the antigravity taxonomy (antigravity-shaped log -> Incomplete)"
        );

        // The same antigravity-shaped log on an antigravity row is Done (antigravity path unchanged).
        let mut antigravity_meta = make_test_metadata("agedsp01", "proj", 0);
        antigravity_meta.pid = None;
        antigravity_meta.exit_code = Some(0);
        antigravity_meta.status = None;
        antigravity_meta.save(temp_dir.path()).unwrap();
        let log_path = JobMetadata::log_path(temp_dir.path(), "agedsp01");
        std::fs::write(&log_path, antigravity_done).unwrap();
        assert_eq!(
            compute_status(&antigravity_meta, temp_dir.path()),
            JobStatus::Done,
            "an antigravity/default row keeps the antigravity taxonomy (antigravity-shaped log -> Done)"
        );

        // And the claude taxonomy's own happy path (a claude stream-json
        // success on a claude row) is Done.
        let mut claude_meta2 = make_test_metadata("cledsp02", "proj", 0);
        claude_meta2.engine = Some("claude-code".to_string());
        claude_meta2.pid = None;
        claude_meta2.exit_code = Some(0);
        claude_meta2.status = None;
        claude_meta2.save(temp_dir.path()).unwrap();
        let log_path = JobMetadata::log_path(temp_dir.path(), "cledsp02");
        std::fs::write(&log_path, CLAUDE_RESULT_OK).unwrap();
        assert_eq!(
            compute_status(&claude_meta2, temp_dir.path()),
            JobStatus::Done,
            "a claude row with a claude stream-json success is Done"
        );
    }

    #[test]
    fn concurrent_opens_of_a_fresh_state_db_all_succeed() {
        // Regression (gates): several openings of a brand-new
        // state.sqlite at the same time (parallel tests, or the worker and a
        // CLI) raced the first `PRAGMA journal_mode = WAL` on the fresh file
        // and one of them failed with "database is locked" (SQLITE_BUSY).
        // The busy timeout set BEFORE the pragma plus the bounded retry on
        // busy/locked must make every opener succeed: each open runs the
        // (idempotent) migrations on first use and returns an immediately
        // usable connection.
        let temp = tempfile::tempdir().unwrap();
        let state_root = temp.path().join("s");
        let mut handles = Vec::new();
        for _ in 0..8 {
            let root = state_root.clone();
            handles.push(std::thread::spawn(move || {
                for _ in 0..30 {
                    let conn = open_state_db(&root)
                        .expect("concurrent open of a fresh state db must succeed");
                    // The connection must be usable: migrations ran, the
                    // jobs table exists, WAL is active.
                    let wal: String = conn
                        .query_row("PRAGMA journal_mode", [], |r| r.get(0))
                        .expect("read journal_mode");
                    assert_eq!(wal, "wal", "WAL journal mode must be enabled");
                    let n: i64 = conn
                        .query_row("SELECT count(*) FROM jobs", [], |r| r.get(0))
                        .expect("jobs table must exist after a concurrent open");
                    assert_eq!(n, 0);
                }
            }));
        }
        for h in handles {
            h.join().expect("concurrent open thread panicked");
        }
    }

    // ---------------------------------------------------------------------
    // opencode engine classification: `compute_status` on an opencode
    // row goes through `determine_status_from_opencode`, whose rules are
    // unit-tested here on `run --format json` event shapes (captured live
    // from opencode 1.19.4). The black-box / conformance suites drive the
    // same paths end to end.
    // ---------------------------------------------------------------------

    /// The canonical opencode `run --format json` shapes the fake harness
    /// emits (see `tests/cli/fake-opencode.sh`): `step_start`/`text`/
    /// `tool_use`/`step_finish` (reason `stop` or `tool-calls`) and the
    /// terminal `error` event.
    const OPENCODE_STEP_START: &str = r#"{"type":"step_start","timestamp":1,"sessionID":"ses_oc","part":{"id":"p1","type":"step-start"}}"#;
    const OPENCODE_TEXT: &str = r#"{"type":"text","timestamp":2,"sessionID":"ses_oc","part":{"type":"text","text":"OPENCODE-DONE"}}"#;
    const OPENCODE_TEXT_MID: &str = r#"{"type":"text","timestamp":1,"sessionID":"ses_oc","part":{"type":"text","text":"working"}}"#;
    const OPENCODE_TOOL_USE: &str = r#"{"type":"tool_use","timestamp":3,"sessionID":"ses_oc","part":{"type":"tool","tool":"bash","state":{"input":{"command":"echo hi"}}}}"#;
    const OPENCODE_STEP_FINISH_STOP: &str = r#"{"type":"step_finish","timestamp":4,"sessionID":"ses_oc","part":{"type":"step-finish","reason":"stop"}}"#;
    const OPENCODE_STEP_FINISH_TOOL: &str = r#"{"type":"step_finish","timestamp":3,"sessionID":"ses_oc","part":{"type":"step-finish","reason":"tool-calls"}}"#;
    const OPENCODE_ERROR: &str = r#"{"type":"error","timestamp":5,"sessionID":"ses_oc","error":{"name":"UnknownError","data":{"message":"model no-such-model is not recognized"}}}"#;

    fn opencode_ok_log() -> String {
        [
            OPENCODE_STEP_START,
            OPENCODE_TEXT_MID,
            OPENCODE_TOOL_USE,
            OPENCODE_STEP_FINISH_TOOL,
            OPENCODE_STEP_START,
            OPENCODE_TEXT,
            OPENCODE_STEP_FINISH_STOP,
        ]
        .join("\n")
    }

    #[test]
    fn test_determine_status_from_opencode_done() {
        // A terminal `step_finish` reason "stop" is Done; a tool-calling turn
        // is not completion.
        assert_eq!(
            determine_status_from_opencode(Some(0), &opencode_ok_log()),
            JobStatus::Done
        );
        // Exit 0 with no terminal stop is Incomplete (the harness exited
        // cleanly but the model never completed a turn).
        let tool_only = join_oc(&[
            OPENCODE_STEP_START,
            OPENCODE_TEXT,
            OPENCODE_STEP_FINISH_TOOL,
        ]);
        assert_eq!(
            determine_status_from_opencode(Some(0), &tool_only),
            JobStatus::Incomplete
        );
    }

    #[test]
    fn test_determine_status_from_opencode_error() {
        // A terminal `error` event is Failed for any exit code.
        let err_log = join_oc(&[OPENCODE_STEP_START, OPENCODE_ERROR]);
        assert_eq!(
            determine_status_from_opencode(Some(1), &err_log),
            JobStatus::Failed
        );
        assert_eq!(
            determine_status_from_opencode(Some(0), &err_log),
            JobStatus::Failed
        );
    }

    #[test]
    fn test_determine_status_from_opencode_quota() {
        // A quota/rate-limit signal anywhere in the log wins.
        let quota_log = join_oc(&[
            OPENCODE_STEP_START,
            OPENCODE_TEXT,
            r#"{"type":"error","timestamp":9,"sessionID":"s","error":{"name":"Error","data":{"message":"API error 429: quota exceeded (resource_exhausted)"}}}"#,
        ]);
        assert_eq!(
            determine_status_from_opencode(Some(1), &quota_log),
            JobStatus::QuotaExhausted
        );
    }

    #[test]
    fn test_determine_status_from_opencode_quota_followed_by_completed_turn() {
        // An earlier quota/rate-limit error that was overcome and followed by a
        // completed turn (`step_finish` with `reason:"stop"`) is Done, not QuotaExhausted.
        let recovered_log = join_oc(&[
            OPENCODE_STEP_START,
            r#"{"type":"error","timestamp":2,"sessionID":"s","error":{"name":"APIError","data":{"message":"429 rate limit exceeded"}}}"#,
            OPENCODE_TEXT,
            OPENCODE_STEP_FINISH_STOP,
        ]);
        assert_eq!(
            determine_status_from_opencode(Some(0), &recovered_log),
            JobStatus::Done
        );
    }

    #[test]
    fn test_opencode_non_error_events_with_quota_prose_are_not_quota_exhausted() {
        let tool_with_quota = r#"{"type":"tool_use","timestamp":2,"sessionID":"ses_oc","part":{"type":"tool","tool":"read","state":{"status":"completed","output":"The dashboard shows quota exceeded and rate limit warnings"}}}"#;
        let text_with_quota = r#"{"type":"text","timestamp":3,"sessionID":"ses_oc","part":{"type":"text","text":"I verified the rate limit and quota exceeded banners."}}"#;
        let clean_log = join_oc(&[
            OPENCODE_STEP_START,
            tool_with_quota,
            text_with_quota,
            OPENCODE_STEP_FINISH_STOP,
        ]);
        assert!(!has_quota_exhaustion_signal(&clean_log));
        assert_eq!(
            determine_status_from_opencode(Some(0), &clean_log),
            JobStatus::Done
        );

        // Appending an opencode error event with a rate limit message triggers QuotaExhausted.
        let error_event = r#"{"type":"error","timestamp":9,"sessionID":"ses_oc","error":{"name":"APIError","data":{"message":"429 rate limit exceeded"}}}"#;
        let err_log = join_oc(&[
            OPENCODE_STEP_START,
            tool_with_quota,
            text_with_quota,
            error_event,
        ]);
        assert!(has_quota_exhaustion_signal(&err_log));
        assert_eq!(
            determine_status_from_opencode(Some(1), &err_log),
            JobStatus::QuotaExhausted
        );

        // Plain stderr text still triggers the quota signal.
        assert!(has_quota_exhaustion_signal("429 Too Many Requests"));
    }

    #[test]
    fn test_determine_status_from_opencode_killed() {
        // A kill (137/143) with no error line is SelfTerminated; with an
        // error line it is Failed.
        assert_eq!(
            determine_status_from_opencode(Some(137), ""),
            JobStatus::SelfTerminated
        );
        let err_log = join_oc(&[OPENCODE_ERROR]);
        assert_eq!(
            determine_status_from_opencode(Some(137), &err_log),
            JobStatus::Failed
        );
        // No exit code and no error line is SelfTerminated.
        assert_eq!(
            determine_status_from_opencode(None, ""),
            JobStatus::SelfTerminated
        );
    }

    #[test]
    fn test_determine_status_from_opencode_stale_attempt() {
        // A terminal stop from a superseded attempt must not classify the
        // current one (last_attempt scoping).
        let stale_then_error = format!(
            "{}\n==================== RETRY AT 2024-01-01T00:00:00Z ====================\n{}",
            opencode_ok_log(),
            OPENCODE_ERROR
        );
        assert_eq!(
            determine_status_from_opencode(Some(1), &stale_then_error),
            JobStatus::Failed
        );
        let stale_err_then_ok = format!(
            "{}\n==================== RETRY AT 2024-01-01T00:00:00Z ====================\n{}",
            OPENCODE_ERROR,
            opencode_ok_log()
        );
        assert_eq!(
            determine_status_from_opencode(Some(0), &stale_err_then_ok),
            JobStatus::Done
        );
    }

    #[test]
    fn test_extract_opencode_response() {
        // The response is the last turn's visible text (the `text` events),
        // joined with newlines, in order.
        let log = join_oc(&[
            OPENCODE_STEP_START,
            OPENCODE_TEXT_MID,
            OPENCODE_TOOL_USE,
            OPENCODE_STEP_FINISH_TOOL,
            OPENCODE_STEP_START,
            OPENCODE_TEXT,
            OPENCODE_STEP_FINISH_STOP,
        ]);
        assert_eq!(
            extract_opencode_response(&log).as_deref(),
            Some("working\nOPENCODE-DONE")
        );
        // No text events -> None.
        assert_eq!(extract_opencode_response(""), None);
    }

    #[test]
    fn test_extract_opencode_error() {
        let err_log = join_oc(&[OPENCODE_STEP_START, OPENCODE_ERROR]);
        assert_eq!(
            extract_opencode_error(&err_log).as_deref(),
            Some("model no-such-model is not recognized")
        );
        assert_eq!(extract_opencode_error(&opencode_ok_log()), None);
    }

    fn join_oc(lines: &[&str]) -> String {
        lines.join("\n")
    }

    #[test]
    fn test_compute_status_retried_job_older_than_2_min_stays_running_during_launch_gap() {
        let dir = tempfile::tempdir().unwrap();
        let state_root = dir.path();
        let job_id = "retry-gap-1";
        let log_path = JobMetadata::log_path(state_root, job_id);
        fs::create_dir_all(log_path.parent().unwrap()).unwrap();
        // Previous attempt left a terminal log on disk.
        fs::write(&log_path, "{\"status\":\"DONE\",\"response\":\"old\"}\n").unwrap();

        let mut meta = make_test_metadata(job_id, "project-a", 0);
        meta.created_at = Utc::now() - Duration::minutes(10);
        meta.started_at = Some(Utc::now());
        meta.status = Some(JobStatus::Running);
        meta.pid = None;
        meta.exit_code = None;

        assert_eq!(compute_status(&meta, state_root), JobStatus::Running);
    }

    #[test]
    fn test_read_log_tail_bounds_large_file() {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("big.log");
        let prefix = format!("{}\n", "A".repeat(1024));
        let suffix = "TAIL-MARKER\n";
        fs::write(&path, format!("{prefix}{suffix}")).unwrap();

        let tail = read_log_tail(&path, 64);
        assert_eq!(tail, suffix);
    }

    #[test]
    fn test_read_log_tail_small_file_kept_whole() {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("small.log");
        let content = "first line\nsecond line\n";
        fs::write(&path, content).unwrap();

        assert_eq!(read_log_tail(&path, 1024), content);
    }

    #[test]
    fn test_read_log_tail_no_newline_in_truncated_tail_returns_empty() {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("single_line.log");
        fs::write(&path, "A".repeat(256)).unwrap();

        assert_eq!(read_log_tail(&path, 64), "");
    }

    #[test]
    fn test_read_log_tail_drops_cut_json_line_with_quota_word() {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("cut_json.log");
        // Pad with a long JSON line containing UTF-8 and "quota-exhausted" so the
        // 128-byte tail starts in the middle of that JSON line.
        let long_json = format!(
            r#"{{"type":"tool_use","part":{{"output":"{} ééé quota-exhausted"}}}}"#,
            "x".repeat(200)
        );
        let log = format!("{long_json}\n{OPENCODE_STEP_FINISH_STOP}\n");
        fs::write(&path, &log).unwrap();

        let tail = read_log_tail(&path, 128);
        assert_eq!(tail, format!("{OPENCODE_STEP_FINISH_STOP}\n"));
        assert!(!has_quota_exhaustion_signal(&tail));
        assert_eq!(
            determine_status_from_opencode(Some(0), &tail),
            JobStatus::Done
        );
    }

    #[test]
    fn test_two_plane_control_vs_data_allowlist() {
        // 1. opencode, claude, antigravity data-plane lines containing quota/rate-limit
        //    words in tool output, model text, and final answer => NOT QuotaExhausted.
        let opencode_data = concat!(
            r#"{"type":"tool_use","part":{"tool":"bash","state":{"output":"quota exceeded; rate limit; too many requests"}}}"#,
            "\n",
            r#"{"type":"text","part":{"text":"We saw quota exceeded and rate limit in docs."}}"#,
            "\n",
            r#"{"status":"SUCCESS","response":"Handled quota exceeded and too many requests."}"#,
        );
        assert!(!has_quota_exhaustion_signal(opencode_data));
        assert_eq!(
            determine_status_from_signals(Some(0), opencode_data),
            JobStatus::Done
        );

        let claude_data = concat!(
            r#"{"type":"assistant","message":{"content":[{"type":"text","text":"rate limit and quota exceeded"}]}}"#,
            "\n",
            r#"{"type":"result","is_error":false,"result":"All good; discussed too many requests and quota exceeded."}"#,
        );
        assert!(!has_quota_exhaustion_signal(claude_data));

        let antigravity_data = concat!(
            r#"{"event":"step_update","text_delta":"rate limit / too many requests / quota exceeded"}"#,
            "\n",
            r#"{"event":"result","result":{"status":"SUCCESS","response":"Explained quota exceeded."}}"#,
        );
        assert!(!has_quota_exhaustion_signal(antigravity_data));
        assert_eq!(
            determine_status_from_signals(Some(0), antigravity_data),
            JobStatus::Done
        );

        // 2. Real opencode error event with 429 / "exceeded your quota" => QuotaExhausted.
        let opencode_err = r#"{"type":"error","error":{"name":"APIError","data":{"message":"You exceeded your quota","statusCode":429}}}"#;
        assert!(has_quota_exhaustion_signal(opencode_err));
        assert_eq!(
            determine_status_from_signals(Some(1), opencode_err),
            JobStatus::QuotaExhausted
        );

        // 3. Claude result: is_error=true => QuotaExhausted; is_error=false => NOT.
        let claude_err = r#"{"type":"result","is_error":true,"error":"429 rate limit exceeded","result":"ignored"}"#;
        assert!(has_quota_exhaustion_signal(claude_err));
        let claude_ok = r#"{"type":"result","is_error":false,"result":"rate limit exceeded"}"#;
        assert!(!has_quota_exhaustion_signal(claude_ok));

        // 4. Worker control line with [agent-run:ctl] prefix => QuotaExhausted.
        let worker_ctl = "[agent-run:ctl] provider returned 429 Too Many Requests";
        assert!(has_quota_exhaustion_signal(worker_ctl));
        assert_eq!(
            determine_status_from_signals(Some(1), worker_ctl),
            JobStatus::QuotaExhausted
        );

        // 5. Recovered-then-success case => Done.
        let recovered = concat!(
            "[agent-run:ctl] rate limit hit, retrying...\n",
            r#"{"event":"result","result":{"status":"SUCCESS","response":"finished"}}"#
        );
        assert_eq!(
            determine_status_from_signals(Some(0), recovered),
            JobStatus::Done
        );

        // 6. Background-task pending: Data JSON event must NOT trigger it; Control line DOES.
        let bg_data = r#"{"type":"text","part":{"text":"Model says: terminating 1 background task(s) on exit"}}"#;
        assert!(!has_pending_background_task_signal(bg_data));
        let bg_ctl = "[agent-run:ctl] terminating 1 background task(s) on exit";
        assert!(has_pending_background_task_signal(bg_ctl));
    }

    #[test]
    fn compute_and_persist_status_updates_dead_pid_and_pid_reuse() {
        let dir = tempfile::tempdir().unwrap();
        let state_root = dir.path();

        // 1. Dead PID with stored "running" -> SelfTerminated, persisted & serialized.
        let mut dead_meta = JobMetadata {
            job_id: "dead0001".to_string(),
            project: "proj".to_string(),
            prompt: "p".to_string(),
            resolved_prompt: "p".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "edit".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: Utc::now() - Duration::minutes(10),
            worktree_path: state_root.join("wt1"),
            branch: "b1".to_string(),
            base_ref: "main".to_string(),
            conversation_id: None,
            retry_count: 0,
            pid: Some(u32::MAX),
            exit_code: None,
            status: Some(JobStatus::Running),
            hindsight: None,
            auto_recall: None,
            auto_retain: None,
            retry_prompt: None,
            read_only: false,
            external_worktree: false,
            pid_start_time: Some(12345),
            hindsight_bank: None,
            proxy: None,
            max_runtime: None,
            finished_at: None,
            started_at: Some(Utc::now() - Duration::minutes(10)),
            hindsight_query: None,
            hindsight_turn_sync: None,
            compact_before_retry: None,
            sandbox_info: None,
            engine: None,

            forked_from: None,
            continuation_count: 0,
            reason: None,
        };
        dead_meta.save(state_root).unwrap();

        let status = compute_and_persist_status(&mut dead_meta, state_root);
        assert_eq!(status, JobStatus::SelfTerminated);
        let json = job_to_json(&dead_meta, status, state_root).unwrap();
        assert_eq!(json["status"], "self-terminated");
        let reloaded = JobMetadata::load(state_root, "dead0001").unwrap();
        assert_eq!(reloaded.status, Some(JobStatus::SelfTerminated));

        // 2. PID reuse: live PID with mismatched pid_start_time -> SelfTerminated & persisted.
        let mut reuse_meta = dead_meta.clone();
        reuse_meta.job_id = "reus0001".to_string();
        reuse_meta.pid = Some(std::process::id());
        reuse_meta.pid_start_time = Some(1); // cannot match current process start time
        reuse_meta.status = Some(JobStatus::Running);
        reuse_meta.save(state_root).unwrap();

        let status_reuse = compute_and_persist_status(&mut reuse_meta, state_root);
        assert_eq!(status_reuse, JobStatus::SelfTerminated);
        assert_eq!(
            JobMetadata::load(state_root, "reus0001").unwrap().status,
            Some(JobStatus::SelfTerminated)
        );

        // 3. Live process with matching pid_start_time -> stays Running.
        let mut live_meta = dead_meta.clone();
        live_meta.job_id = "live0001".to_string();
        live_meta.pid = Some(std::process::id());
        live_meta.pid_start_time = get_process_start_time(std::process::id());
        live_meta.status = Some(JobStatus::Running);
        live_meta.save(state_root).unwrap();

        let status_live = compute_and_persist_status(&mut live_meta, state_root);
        assert_eq!(status_live, JobStatus::Running);
        assert_eq!(
            JobMetadata::load(state_root, "live0001").unwrap().status,
            Some(JobStatus::Running)
        );

        // 4. Terminal stored status is never overwritten.
        let mut done_meta = dead_meta.clone();
        done_meta.job_id = "done0001".to_string();
        done_meta.pid = Some(u32::MAX);
        done_meta.status = Some(JobStatus::Done);
        done_meta.save(state_root).unwrap();

        let _ = compute_and_persist_status(&mut done_meta, state_root);
        assert_eq!(
            JobMetadata::load(state_root, "done0001").unwrap().status,
            Some(JobStatus::Done)
        );
    }

    #[test]
    fn live_info_and_startup_scan_and_boot_id() {
        let dir = tempfile::tempdir().unwrap();
        let state_root = dir.path();

        let meta = JobMetadata {
            job_id: "liveinfo1".to_string(),
            project: "proj".to_string(),
            prompt: "p".to_string(),
            resolved_prompt: "p".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "edit".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: Utc::now() - Duration::minutes(10),
            worktree_path: state_root.join("wt-liveinfo"),
            branch: "b1".to_string(),
            base_ref: "main".to_string(),
            conversation_id: None,
            retry_count: 0,
            pid: Some(std::process::id()),
            exit_code: None,
            status: Some(JobStatus::Running),
            hindsight: None,
            auto_recall: None,
            auto_retain: None,
            retry_prompt: None,
            read_only: false,
            external_worktree: false,
            pid_start_time: get_process_start_time(std::process::id()),
            hindsight_bank: None,
            proxy: None,
            max_runtime: None,
            finished_at: None,
            started_at: Some(Utc::now() - Duration::minutes(10)),
            hindsight_query: None,
            hindsight_turn_sync: None,
            compact_before_retry: None,
            sandbox_info: None,
            engine: None,

            forked_from: None,
            continuation_count: 0,
            reason: None,
        };
        meta.save(state_root).unwrap();

        // Live process -> live is Some with pid_alive = true.
        let live_json = job_to_json(&meta, JobStatus::Running, state_root).unwrap();
        assert_eq!(live_json["live"]["pid_alive"], true);
        assert_eq!(live_json["live"]["pid_start_time_match"], true);

        // Terminal status -> live is null.
        let term_json = job_to_json(&meta, JobStatus::Done, state_root).unwrap();
        assert!(term_json["live"].is_null());

        // Startup scan marks dead-PID running job as SelfTerminated.
        let mut dead = meta.clone();
        dead.job_id = "scandead".to_string();
        dead.pid = Some(u32::MAX);
        dead.save(state_root).unwrap();
        let updated = startup_scan(state_root);
        assert!(updated >= 1);
        assert_eq!(
            JobMetadata::load(state_root, "scandead").unwrap().status,
            Some(JobStatus::SelfTerminated)
        );

        // boot_id is stable within a Config instance and different across two instances.
        let c1 = crate::core::config::Config::default();
        let c2 = crate::core::config::Config::default();
        assert_eq!(c1.boot_id, c1.boot_id);
        assert_ne!(c1.boot_id, c2.boot_id);
    }

    #[test]
    fn extract_antigravity_usage_handles_both_structured_shapes() {
        use crate::engine::JobUsage;

        let legacy = r#"{"conversation_id":"c1","status":"SUCCESS","response":"done","usage":{"input_tokens":1200,"output_tokens":300,"thinking_tokens":150,"cache_read_tokens":500,"total_tokens":1700}}"#;
        let u = extract_antigravity_usage(legacy)
            .expect("legacy antigravity result should yield usage");
        assert_eq!(u.input_tokens, 1200);
        assert_eq!(u.output_tokens, 300);
        assert_eq!(u.reasoning_tokens, Some(150));
        assert_eq!(u.cache_tokens, Some(500));
        assert_eq!(u.cost, None);

        let stream = r#"{"event":"result","result":{"conversation_id":"c1","status":"SUCCESS","usage":{"input_tokens":800,"output_tokens":100,"thinking_tokens":40,"cache_read_tokens":0,"total_tokens":900}}}"#;
        let u = extract_antigravity_usage(stream)
            .expect("stream antigravity result should yield usage");
        assert_eq!(u.input_tokens, 800);
        assert_eq!(u.output_tokens, 100);
        assert_eq!(u.reasoning_tokens, Some(40));
        assert_eq!(u.cache_tokens, Some(0));

        // The LAST usage-bearing result line wins (run-total semantics, never summed).
        let multi = format!("{legacy}\n{stream}");
        let u = extract_antigravity_usage(&multi).expect("multi-line should yield usage");
        assert_eq!(u.input_tokens, 800);
        assert_eq!(u.output_tokens, 100);

        assert_eq!(extract_antigravity_usage("no structured output here"), None);
        let _ = JobUsage::default();
    }

    #[test]
    fn extract_claude_usage_reads_result_usage_and_cost() {
        let log = r#"{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"thinking"}]}}
{"type":"result","subtype":"success","is_error":false,"duration_ms":123,"total_cost_usd":0.0421,"usage":{"input_tokens":1500,"output_tokens":250,"cache_creation_input_tokens":200,"cache_read_input_tokens":300}}"#;
        let u = extract_claude_code_usage(log).expect("claude result should yield usage");
        assert_eq!(u.input_tokens, 1500);
        assert_eq!(u.output_tokens, 250);
        assert_eq!(u.cache_tokens, Some(500));
        assert_eq!(u.cost, Some(0.0421));

        // Only `type:"result"` lines are considered; assistant lines are skipped.
        let only_assistant = r#"{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"hi"}]}}"#;
        assert_eq!(extract_claude_code_usage(only_assistant), None);

        // Result line without usage yields None.
        let no_usage = r#"{"type":"result","subtype":"success","is_error":false}`"#;
        assert_eq!(extract_claude_code_usage(no_usage), None);
    }

    #[test]
    fn extract_claude_usage_takes_last_result_line() {
        let log = r#"{"type":"result","subtype":"success","total_cost_usd":0.1,"usage":{"input_tokens":100,"output_tokens":10}}
{"type":"result","subtype":"success","total_cost_usd":0.5,"usage":{"input_tokens":500,"output_tokens":50}}"#;
        let u = extract_claude_code_usage(log).expect("should yield usage");
        assert_eq!(u.input_tokens, 500);
        assert_eq!(u.output_tokens, 50);
        assert_eq!(u.cost, Some(0.5));
    }

    #[test]
    fn engine_interrupt_marker_classifies_as_interrupted_across_engines() {
        let log = "[engine interrupt] job 'j1' (PID 42) interrupted (engine emulation).\n";
        assert_eq!(
            determine_status_from_signals(Some(143), log),
            JobStatus::Interrupted
        );
        assert_eq!(
            determine_status_from_claude(Some(143), log),
            JobStatus::Interrupted
        );
        assert_eq!(
            determine_status_from_opencode(Some(143), log),
            JobStatus::Interrupted
        );
        // The interrupt status is terminal for the attempt (the process is
        // gone) but parseable back from its wire form.
        assert!(JobStatus::Interrupted.is_terminal());
        assert_eq!(JobStatus::Interrupted.as_str(), "interrupted");
        assert_eq!(
            JobStatus::parse("interrupted"),
            Some(JobStatus::Interrupted)
        );
    }

    #[test]
    fn pending_background_task_still_classifies_as_incomplete() {
        // The antigravity background-task cutoff signal (distinct from the
        // engine interrupt) stays Incomplete.
        let log = "terminating 1 background task(s) on exit\n";
        assert_eq!(
            determine_status_from_signals(Some(0), log),
            JobStatus::Incomplete
        );
    }

    /// A status request that read the record just before the process ended
    /// neither reports nor stores an end without its exit code.
    #[test]
    fn a_snapshot_from_before_the_end_does_not_hide_the_exit_code() {
        let tmp = tempfile::tempdir().expect("tempdir");
        let state_root = tmp.path();
        let log_path = JobMetadata::log_path(state_root, "job-late");
        std::fs::create_dir_all(log_path.parent().unwrap()).unwrap();
        std::fs::write(&log_path, "some work, no structured output\n").unwrap();
        let mut before = make_test_metadata("job-late", "workspace", 0);
        before.engine = Some("antigravity".into());
        before.status = Some(JobStatus::Running);
        before.pid = Some(999_998);
        before.save(state_root).unwrap();

        // The runner saves the end; the reader still holds the old record.
        save_final_status_unless_killed(
            state_root,
            "job-late",
            JobStatus::Incomplete,
            Some(0),
            None,
            Some(0),
        )
        .unwrap();

        assert_eq!(compute_status(&before, state_root), JobStatus::Incomplete);
        assert_eq!(
            compute_and_persist_status(&mut before, state_root),
            JobStatus::Incomplete
        );
        let stored = JobMetadata::load(state_root, "job-late").unwrap();
        assert_eq!(stored.status, Some(JobStatus::Incomplete));
        assert_eq!(stored.exit_code, Some(0));
    }

    #[test]
    fn compute_status_waits_for_exit_code_while_fresh_then_converges_after_restart() {
        let tmp = tempfile::tempdir().expect("tempdir");
        let state_root = tmp.path();

        for (engine, log_line) in [
            (
                "claude-code",
                "{\"type\":\"result\",\"subtype\":\"success\",\"is_error\":false}\n",
            ),
            (
                "opencode",
                "{\"type\":\"step_finish\",\"part\":{\"reason\":\"stop\"}}\n",
            ),
        ] {
            let job_id = format!("job-{engine}");
            let log_path = JobMetadata::log_path(state_root, &job_id);
            std::fs::create_dir_all(log_path.parent().unwrap()).unwrap();
            std::fs::write(&log_path, log_line).unwrap();

            // Job started an hour ago whose waiter is still tracked (child just
            // exited, exit_code not yet persisted): must stay Running.
            let fake_pid = 999_999;
            crate::core::reaper::track_child(fake_pid);
            let mut long_running = make_test_metadata(&job_id, "workspace", 0);
            long_running.created_at = Utc::now() - Duration::hours(1);
            long_running.started_at = Some(long_running.created_at);
            long_running.engine = Some(engine.to_string());
            long_running.pid = Some(fake_pid);
            long_running.status = Some(JobStatus::Running);
            long_running.exit_code = None;
            assert_eq!(
                compute_status(&long_running, state_root),
                JobStatus::Running,
                "{engine} must stay Running while waiter is tracked and exit_code is not yet recorded"
            );

            // Same job once no waiter is tracked (e.g. after a worker restart
            // where exit_code can never be known): must converge to Done.
            crate::core::reaper::untrack_child(fake_pid);
            assert_eq!(
                compute_status(&long_running, state_root),
                JobStatus::Done,
                "{engine} must converge to Done when no waiter is tracked after worker restart"
            );
        }
    }

    #[test]
    fn compute_status_reports_waiting_for_a_job_awaiting_credentials() {
        let tmp = tempfile::tempdir().unwrap();
        let state_root = tmp.path();
        let job_id = "job-await-creds";
        let log_path = JobMetadata::log_path(state_root, job_id);
        std::fs::create_dir_all(log_path.parent().unwrap()).unwrap();
        // An empty log: a dead process with no exit code would otherwise
        // classify as SelfTerminated, which the operator would read as the end.
        std::fs::write(&log_path, "").unwrap();

        let mut meta = make_test_metadata(job_id, "workspace", 0);
        meta.pid = Some(u32::MAX); // a dead pid
        meta.status = Some(JobStatus::Running);
        meta.started_at = Some(Utc::now() - Duration::minutes(5));

        assert_eq!(
            compute_status(&meta, state_root),
            JobStatus::SelfTerminated,
            "without the awaiting mark the dead process is SelfTerminated"
        );

        // Once it is waiting for its per-run credentials it is not at its end.
        crate::core::run_creds::set_job_creds_awaiting(state_root, job_id);
        assert_eq!(
            compute_status(&meta, state_root),
            JobStatus::Waiting,
            "a job awaiting its credentials reports waiting, not a terminal end"
        );
        assert!(
            !JobStatus::Waiting.is_terminal(),
            "waiting must be non-terminal so the operator keeps the job running"
        );
    }

    #[test]
    fn a_stopped_job_no_longer_waits_for_its_credentials() {
        let tmp = tempfile::tempdir().unwrap();
        let config = crate::core::config::Config {
            state_root: tmp.path().to_path_buf(),
            ..Default::default()
        };
        let mut meta = make_test_metadata("job-await-stop", "workspace", 0);
        meta.pid = Some(u32::MAX); // a dead pid
        meta.status = Some(JobStatus::Running);
        meta.started_at = Some(Utc::now() - Duration::minutes(5));
        meta.save(tmp.path()).unwrap();
        crate::core::run_creds::set_job_creds_awaiting(tmp.path(), &meta.job_id);

        let output = crate::core::commands::kill::run_exact(&config, &meta.job_id).unwrap();

        assert_eq!(output.data["terminated"], true);
        assert!(!crate::core::run_creds::is_job_creds_awaiting(
            tmp.path(),
            &meta.job_id
        ));
        let stopped = JobMetadata::load(tmp.path(), &meta.job_id).unwrap();
        assert_eq!(compute_status(&stopped, tmp.path()), JobStatus::Killed);
    }

    #[test]
    fn compute_status_ends_a_job_awaiting_credentials_past_the_bound() {
        let tmp = tempfile::tempdir().unwrap();
        let state_root = tmp.path();
        let job_id = "job-await-creds-timeout";
        let log_path = JobMetadata::log_path(state_root, job_id);
        std::fs::create_dir_all(log_path.parent().unwrap()).unwrap();
        std::fs::write(&log_path, "").unwrap();

        let mut meta = make_test_metadata(job_id, "workspace", 0);
        meta.pid = Some(u32::MAX);
        meta.status = Some(JobStatus::Running);
        meta.started_at = Some(Utc::now() - Duration::minutes(5));

        // An awaiting mark older than the bound: the wait has timed out.
        crate::core::run_creds::set_job_creds_awaiting(state_root, job_id);
        let marker = state_root.join("creds-awaiting").join("jobs").join(job_id);
        let now = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_secs() as i64;
        std::fs::write(
            &marker,
            (now - crate::core::run_creds::CREDS_AWAITING_TIMEOUT - 5).to_string(),
        )
        .unwrap();

        assert_eq!(
            compute_status(&meta, state_root),
            JobStatus::SelfTerminated,
            "a timed-out credentials wait ends the job, it does not wait forever"
        );
        assert!(
            !crate::core::run_creds::is_job_creds_awaiting(state_root, job_id),
            "the awaiting mark must be cleared so the job is not reported waiting again"
        );
    }

    #[test]
    fn compute_live_info_reports_alive_while_waiter_is_tracked() {
        let temp_dir = tempfile::tempdir().unwrap();
        let state_root = temp_dir.path();

        let job_id = "job-live-tracked-dead-pid";
        let log_path = JobMetadata::log_path(state_root, job_id);
        std::fs::create_dir_all(log_path.parent().unwrap()).unwrap();
        std::fs::write(
            &log_path,
            r#"{"type":"result","subtype":"success","is_error":false,"result":"ok"}"#,
        )
        .unwrap();

        let fake_pid = 999_998;
        crate::core::reaper::track_child(fake_pid);
        let mut meta = make_test_metadata(job_id, "workspace", 0);
        meta.engine = Some("claude-code".to_string());
        meta.pid = Some(fake_pid);
        meta.pid_start_time = Some(123_456);
        meta.status = Some(JobStatus::Running);
        meta.exit_code = None;

        let status = compute_status(&meta, state_root);
        assert_eq!(status, JobStatus::Running);
        let live = compute_live_info(&meta, status, state_root).expect("Running job has live info");
        assert!(
            live.pid_alive,
            "tracked dead pid must report pid_alive=true while waiter is still recording exit_code"
        );
        assert!(
            live.pid_start_time_match,
            "tracked dead pid must report pid_start_time_match=true while waiter is still recording exit_code"
        );

        crate::core::reaper::untrack_child(fake_pid);
        let status_after = compute_status(&meta, state_root);
        assert_eq!(status_after, JobStatus::Done);
        assert!(
            compute_live_info(&meta, status_after, state_root).is_none(),
            "terminal job must have no live info"
        );
    }

    #[test]
    fn a_job_that_is_starting_is_not_reported_dead() {
        let temp_dir = tempfile::tempdir().unwrap();
        let state_root = temp_dir.path();
        // A retry clears the PID of the run before; the engine starts later.
        let mut meta = make_test_metadata("job-starting", "workspace", 1);
        meta.engine = Some("claude-code".to_string());
        meta.pid = None;
        meta.pid_start_time = None;
        meta.exit_code = None;
        meta.status = Some(JobStatus::Running);
        meta.started_at = Some(Utc::now());

        let status = compute_status(&meta, state_root);
        assert_eq!(status, JobStatus::Running);
        let live = compute_live_info(&meta, status, state_root).unwrap();
        assert!(live.pid_alive && live.pid_start_time_match);

        // A start that never came to an engine is not running any more.
        meta.started_at = Some(Utc::now() - Duration::minutes(10));
        meta.created_at = Utc::now() - Duration::minutes(10);
        assert!(compute_status(&meta, state_root).is_terminal());
    }

    #[test]
    fn stored_engine_ids_are_canonical() {
        assert_eq!(crate::core::normalize_engine("agy"), "antigravity");
        assert_eq!(crate::core::normalize_engine("claude"), "claude-code");
        for id in ["antigravity", "claude-code", "opencode"] {
            assert_eq!(crate::core::normalize_engine(id), id);
        }
    }
}
