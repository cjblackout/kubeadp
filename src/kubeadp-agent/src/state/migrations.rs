//! Numbered, additive schema migrations of the shared per-pod state database
//! (`<state_root>/state.sqlite`).
//!
//! This module is the ONE place where the database schema evolves: every
//! table owner appends its migration to [`MIGRATIONS`] and [`migrate`] brings
//! any database up to the highest declared version, exactly once per
//! database (tracked by `PRAGMA user_version`), one migration at a time.
//! Current table owners:
//! - the `jobs` table (the agent-run job store, version 1),
//! - the orchestrator's `supervisor_state` / `session_state` tables
//!   (versions 2 and 4),
//! - the per-run A2A inbox (`a2a_message` / `a2a_expiry`,
//!   version 3). The inbox is the shared per-pod SQLite-backed store (
//!   phase 3): the pod's own process (the A2A sink and the escalation ladder)
//!   writes and reads it directly; a SANDBOXED run reaches it only through
//!   the pod's local HTTP API, never the database file,
//! - the run metadata table (`run_meta`, version 5: paused flag, compact record,
//!   fork lineage, updated_at).
//!
//! Rules for a new migration:
//! - additive only (new tables, new columns; never drop or rename),
//! - strictly ascending `version`, appended at the end of [`MIGRATIONS`],
//! - `apply` must be idempotent against databases created before the
//!   migration framework existed (they reach the first framework version
//!   with the old ad-hoc layout already in place).

use anyhow::{Context, Result};
use rusqlite::Connection;

/// One additive schema migration. `apply` runs at most once per database --
/// when the database's `user_version` is still below `version` -- and brings
/// the database to exactly that version.
pub struct Migration {
    /// The schema version the database reaches when this migration is
    /// applied. Migrations are declared in strictly ascending order.
    pub version: i64,
    /// Human-readable name for logs and error messages.
    pub name: &'static str,
    /// The migration body. Must be idempotent against pre-framework
    /// databases (see the module docs).
    pub apply: fn(&Connection) -> Result<()>,
}

/// The persistent per-session event log (`session_events`, migration 19): one
/// row per structured session event, as a JSON line, so the session log
/// survives an agent restart and stays bounded. The supervisor appends events
/// as they happen; the sessions REST API serves a tail ordered by the
/// autoincrement `id`. Rows are pruned per session to a cap on append.
fn session_events_v19(conn: &Connection) -> Result<()> {
    conn.execute_batch(SESSION_EVENTS_V19_SQL)
        .context("Failed to initialize the session_events table")
}

const SESSION_EVENTS_V19_SQL: &str = "
CREATE TABLE IF NOT EXISTS session_events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    session_name TEXT NOT NULL,
    ts INTEGER NOT NULL,
    event_json TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS session_events_session_idx
    ON session_events (session_name, id);
";

/// The `jobs` table: the original agent-run job store (pre-framework layout,
/// kept as migration 1 so an old database migrates in place), followed by
/// the column upgrades that the old ad-hoc `open_state_db` code applied on
/// every open (CREATE TABLE IF NOT EXISTS never alters an existing table).
fn jobs_table_v1(conn: &Connection) -> Result<()> {
    conn.execute_batch(JOBS_TABLE_V1_SQL)
        .context("Failed to initialize jobs table")?;
    // Column upgrades for databases created before the columns existed. Each
    // missing column is added with an idempotent table_info check first; a
    // concurrent process may add the same column between the check and the
    // ALTER (that error is benign).
    let columns: Vec<String> = {
        let mut stmt = conn
            .prepare("PRAGMA table_info(jobs)")
            .context("Failed to inspect the jobs table")?;
        let rows = stmt
            .query_map([], |row| row.get::<_, String>(1))
            .context("Failed to read the jobs table columns")?;
        rows.filter_map(|r| r.ok()).collect()
    };
    for (col, decl) in JOBS_V1_COLUMNS {
        if !columns.iter().any(|c| c == *col) {
            if let Err(e) =
                conn.execute_batch(&format!("ALTER TABLE jobs ADD COLUMN {col} {decl};"))
            {
                if !e.to_string().contains("duplicate column") {
                    return Err(e).context(format!(
                        "Failed to migrate the jobs table (missing column '{col}')"
                    ));
                }
            }
        }
    }
    Ok(())
}

/// The original `jobs` table schema. `created_at` is stored as integer epoch
/// nanoseconds so ordering is exact; booleans as 0/1.
const JOBS_TABLE_V1_SQL: &str = "
CREATE TABLE IF NOT EXISTS jobs (
    job_id TEXT PRIMARY KEY,
    project TEXT NOT NULL,
    prompt TEXT NOT NULL,
    resolved_prompt TEXT NOT NULL,
    model TEXT,
    effort TEXT,
    sandbox INTEGER NOT NULL,
    mode TEXT NOT NULL,
    add_dirs TEXT NOT NULL,
    print_timeout TEXT,
    created_at INTEGER NOT NULL,
    worktree_path TEXT NOT NULL,
    branch TEXT NOT NULL,
    base_ref TEXT NOT NULL,
    conversation_id TEXT,
    retry_count INTEGER NOT NULL,
    pid INTEGER,
    exit_code INTEGER,
    status TEXT,
    hindsight INTEGER,
    auto_recall INTEGER,
    auto_retain INTEGER,
    retry_prompt TEXT
)
";

/// The column upgrades applied on top of [`JOBS_TABLE_V1_SQL`]: `(name, column
/// declaration)` pairs, added with a table_info check first so pre-framework
/// databases (which already carry some of them) migrate in place.
const JOBS_V1_COLUMNS: &[(&str, &str)] = &[
    ("read_only", "INTEGER NOT NULL DEFAULT 0"),
    ("external_worktree", "INTEGER NOT NULL DEFAULT 0"),
    ("pid_start_time", "INTEGER"),
    ("hindsight_bank", "TEXT"),
    ("proxy", "TEXT"),
    ("max_runtime", "INTEGER"),
    ("started_at", "INTEGER"),
    ("hindsight_query", "TEXT"),
    ("sandbox_info", "TEXT"),
    // Engine selection (E5): an optional TEXT column defaulting to
    // NULL. NULL rows are the historical antigravity jobs (the antigravity engine was the
    // only driver before engine selection existed) -- `engine` resolves to
    // the configured/role default at read time, so NULL never changes
    // status/retry behaviour.
    ("engine", "TEXT"),
    // Wall-clock time the job first reached a terminal state. Stored as
    // epoch nanoseconds (like `created_at`/`started_at`) so ordering is
    // exact. NULL for rows that never reached a terminal state, and for
    // pre-migration rows (treated as unknown, never fabricated).
    ("finished_at", "INTEGER"),
    // The job this one was forked from (its job id). NULL for every job that
    // was not created by a fork. A fork row has no conversation of its own:
    // it is a finished, idle copy of the source worktree, and a follow-up
    // retry on it starts a FRESH conversation whose first prompt is the
    // compact summary of the source (SPEC 3.6).
    ("forked_from", "TEXT"),
];

/// The orchestrator's supervisor and per-session state tables (one
/// `supervisor_state` row, one `session_state` row per session). Only the
/// supervisor process writes them; readers use read-only connections.
fn supervisor_session_state_v2(conn: &Connection) -> Result<()> {
    conn.execute_batch(SUPERVISOR_SESSION_STATE_V2_SQL)
        .context("Failed to initialize supervisor/session state tables")
}

const SUPERVISOR_SESSION_STATE_V2_SQL: &str = "
CREATE TABLE IF NOT EXISTS supervisor_state (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    supervisor_pid INTEGER NOT NULL,
    started TEXT NOT NULL,
    heartbeat TEXT NOT NULL,
    heartbeat_epoch INTEGER NOT NULL,
    status TEXT NOT NULL,
    version INTEGER NOT NULL DEFAULT 1,
    updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS session_state (
    name TEXT PRIMARY KEY,
    pid INTEGER,
    start_time TEXT,
    start_time_epoch INTEGER,
    uptime_secs REAL,
    restart_count INTEGER NOT NULL DEFAULT 0,
    last_exit_reason TEXT,
    status TEXT NOT NULL,
    last_health_result TEXT,
    engine TEXT,
    updated_at INTEGER NOT NULL
);
";

/// The per-run A2A inbox (§7.14, phase 3): one shared SQLite store
/// (`<state_root>/state.sqlite`) replaces the phase-1/2 per-run directory
/// (`<state_root>/a2a-inbox/<run>/`).
///
/// - `a2a_message` holds every message ever accepted for a run, in states
///   `queued` -> `injected` (the phase-1 injection marker maps to the
///   `injected_at`/`channel` columns of the SAME row; the durable dedupe
///   store is the row itself, keyed by (run_id, message_id)). Injected rows
///   are kept (the acknowledgement is permanent, exactly like the phase-1
///   markers); expired uninjected rows are pruned by the host's next enqueue.
///   The bounded-queue drop note (design §7.14: `MAX_QUEUED_MSGS` /
///   `MAX_QUEUED_BYTES`, oldest dropped, durable note) is inserted as an
///   ordinary `a2a_message` row (sender `inbox`, the note text), exactly like
///   the phase-1 note message -- so the injecting side sees and consumes it.
/// - `a2a_expiry` replaces the phase-2 `expired/` marker directory: the
///   durable record that fails the sender's task after the TTL.
///
/// A `fake` flag exists for the parity/black-box tests that keep using the
/// in-memory/custom-rooted `Inbox` (any run whose messages were written with
/// `fake=1` is served from in-memory tables and never collides with the real
/// per-pod db). Only the pod's own process uses the module directly; a
/// sandboxed run reaches the inbox through the local HTTP API with a per-run
/// token, never this database.
fn a2a_inbox_v3(conn: &Connection) -> Result<()> {
    conn.execute_batch(A2A_INBOX_V3_SQL)
        .context("Failed to initialize the A2A inbox tables")
}

const A2A_INBOX_V3_SQL: &str = "
CREATE TABLE IF NOT EXISTS a2a_message (
    run_id TEXT NOT NULL,
    message_id TEXT NOT NULL,
    fake INTEGER NOT NULL DEFAULT 0,
    sender TEXT NOT NULL,
    hop INTEGER NOT NULL,
    context_id TEXT,
    task_id TEXT,
    framed TEXT NOT NULL,
    queued_at INTEGER NOT NULL,
    claimed_at INTEGER,
    injected_at INTEGER,
    channel TEXT,
    PRIMARY KEY (run_id, message_id)
);
CREATE INDEX IF NOT EXISTS a2a_message_pending_idx ON a2a_message (run_id, injected_at, claimed_at, queued_at)
    WHERE fake = 0;
CREATE TABLE IF NOT EXISTS a2a_expiry (
    run_id TEXT NOT NULL,
    fake INTEGER NOT NULL DEFAULT 0,
    message_id TEXT NOT NULL,
    reason TEXT NOT NULL,
    expired_at INTEGER NOT NULL,
    expired_at_ns INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (run_id, message_id)
);
CREATE INDEX IF NOT EXISTS a2a_expiry_run_idx ON a2a_expiry (run_id)
    WHERE fake = 0;
";

/// The supervisor heartbeat with sub-second precision (migration 4): the
/// heartbeat epoch in MILLISECONDS (`heartbeat_epoch_ms`). The whole-second
/// `heartbeat_epoch` column is kept in sync so readers of older binaries
/// keep working; rows written before this column existed read 0 and fall
/// back to the whole-second epoch at read time. Whole-second truncation on
/// both ends of the age computation loses up to two seconds and made a
/// strict `age > threshold` stale check miss its threshold (T13 flake).
fn supervisor_heartbeat_ms_v4(conn: &Connection) -> Result<()> {
    let columns: Vec<String> = {
        let mut stmt = conn
            .prepare("PRAGMA table_info(supervisor_state)")
            .context("Failed to inspect the supervisor_state table")?;
        let rows = stmt
            .query_map([], |row| row.get::<_, String>(1))
            .context("Failed to read the supervisor_state table columns")?;
        rows.filter_map(|r| r.ok()).collect()
    };
    if !columns.iter().any(|c| c == "heartbeat_epoch_ms") {
        if let Err(e) = conn.execute_batch(
            "ALTER TABLE supervisor_state ADD COLUMN heartbeat_epoch_ms INTEGER NOT NULL DEFAULT 0;",
        ) {
            if !e.to_string().contains("duplicate column") {
                return Err(e).context(
                    "Failed to migrate the supervisor_state table (missing column 'heartbeat_epoch_ms')",
                );
            }
        }
    }
    Ok(())
}

/// The `run_meta` table (migration 5, §2.3 / B3): stores per-run
/// metadata (paused flag, compact summary, compaction timestamp, fork lineage)
/// that supplements the authoritative `jobs` and `session_state` rows.
fn run_meta_v5(conn: &Connection) -> Result<()> {
    conn.execute_batch(RUN_META_V5_SQL)
        .context("Failed to initialize run_meta table")
}

const RUN_META_V5_SQL: &str = "
CREATE TABLE IF NOT EXISTS run_meta (
    run_id TEXT PRIMARY KEY,
    kind TEXT NOT NULL,
    paused INTEGER NOT NULL DEFAULT 0,
    compact_summary TEXT,
    compacted_at INTEGER,
    forked_from TEXT,
    updated_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS run_meta_kind_idx ON run_meta (kind);
";

/// The `jobset` / `jobset_member` tables (migration 6, Stream 3 C1,
/// SPEC §2.3 / §7.2). Rows hold ids and epochs only -- never a secret, a
/// proof or the root key. In addition to the plain schema this migration
/// performs the ONE-TIME idempotent import of the legacy file-based
/// membership store (`jobsets.json` + the `job-jobsets/` directory) into
/// these tables. Imported jobsets carry creator `''` and cannot gain members
/// without a creator; they keep working for their existing members.
fn jobset_tables_v6(conn: &Connection) -> Result<()> {
    conn.execute_batch(JOBSET_TABLES_V6_SQL)
        .context("Failed to initialize jobset tables")?;
    Ok(())
}

const JOBSET_TABLES_V6_SQL: &str = "
CREATE TABLE IF NOT EXISTS jobset (
    jobset_id TEXT PRIMARY KEY,
    creator_agent_id TEXT NOT NULL,
    epoch INTEGER NOT NULL,
    ended INTEGER NOT NULL DEFAULT 0,
    created_at INTEGER NOT NULL,
    ended_at INTEGER
);
CREATE TABLE IF NOT EXISTS jobset_member (
    jobset_id TEXT NOT NULL,
    agent_id TEXT NOT NULL,
    joined_at INTEGER NOT NULL,
    PRIMARY KEY (jobset_id, agent_id)
);
CREATE INDEX IF NOT EXISTS jobset_member_agent_idx ON jobset_member (agent_id);
";

// Historical note: migration 6 previously imported legacy `jobsets.json` and
// `job-jobsets/` files into the `jobset` / `jobset_member` tables.

/// The A2A audit table (`a2a_audit`, migration 7, stream 3 C2; SPEC
/// §2.3/§7.15). One METADATA-ONLY row per delivered message: from/to, the
/// jobset, the message id, the message size, the delivery channel, the
/// delivery outcome and the timestamps. Message TEXT never lands here -- it
/// exists only in `a2a_message.framed`, which is set `NULL` 60 s after
/// injection and at once on expire/drop. Rows are deleted 14 days after their
/// timestamp by the purge pass (startup + at least hourly).
///
/// Migration 7 also drops the `NOT NULL` on `a2a_message.framed` (SPEC §7.15:
/// message text is set `NULL` 60 s after injection, so the column must accept
/// `NULL`). SQLite cannot relax `NOT NULL` in place, so the table is rebuilt
/// idempotently: the rebuild runs only when the column still says
/// `NOT NULL` (i.e. once), copies every existing row verbatim, re-creates the
/// partial `pending` index, and never touches another table or column. The
/// relax is a pure loosening -- existing rows and their meaning are
/// unchanged, which keeps it compatible with the additive-migration rule.
///
/// Note on numbering: the sibling stream-3 step C1 (JobsetStore) uses
/// migration version 6 for its `jobset`/`jobset_member` tables. This step
/// appends version 7, so the two additive migrations can land in any order on
/// the same crate without renumbering.
fn a2a_audit_v7(conn: &Connection) -> Result<()> {
    a2a_message_framed_nullable(conn)?;
    conn.execute_batch(A2A_AUDIT_V7_SQL)
        .context("Failed to initialize the A2A audit table")
}

/// Relaxes `a2a_message.framed` from `NOT NULL` to nullable, idempotently.
/// Runs at most once per database (guarded by a `PRAGMA table_info` check);
/// a concurrent process that already relaxed it is tolerated.
fn a2a_message_framed_nullable(conn: &Connection) -> Result<()> {
    let framed_not_null = {
        let mut stmt = conn
            .prepare("PRAGMA table_info(a2a_message)")
            .context("Failed to inspect the a2a_message table")?;
        let cols: Vec<(String, i64)> = stmt
            .query_map([], |row| {
                let name: String = row.get(1)?;
                let notnull: i64 = row.get(3)?;
                Ok((name, notnull))
            })
            .context("Failed to read the a2a_message table columns")?
            .filter_map(|r| r.ok())
            .collect();
        cols.iter()
            .find(|(name, _)| name == "framed")
            .map(|(_, notnull)| *notnull != 0)
            // The a2a_message table does not exist (a fresh pre-v3 schema or a
            // partial state): nothing to relax, migration 3 creates it later if
            // at all.
            .unwrap_or(false)
    };
    if !framed_not_null {
        return Ok(());
    }
    // The table rebuild must be atomic: a failure must not leave a partial
    // `a2a_message_new` behind (which would break the idempotent re-run from
    // the guard). Use a SAVEPOINT so this works both inside `migrate()`'s outer
    // `BEGIN IMMEDIATE` transaction and when invoked standalone in tests.
    let res = conn.execute_batch(
        "SAVEPOINT a2a_message_rebuild;
        CREATE TABLE a2a_message_new (
            run_id TEXT NOT NULL,
            message_id TEXT NOT NULL,
            fake INTEGER NOT NULL DEFAULT 0,
            sender TEXT NOT NULL,
            hop INTEGER NOT NULL,
            context_id TEXT,
            task_id TEXT,
            framed TEXT,
            queued_at INTEGER NOT NULL,
            claimed_at INTEGER,
            injected_at INTEGER,
            channel TEXT,
            PRIMARY KEY (run_id, message_id)
        );
        INSERT INTO a2a_message_new
            (run_id, message_id, fake, sender, hop, context_id, task_id,
             framed, queued_at, claimed_at, injected_at, channel)
            SELECT run_id, message_id, fake, sender, hop, context_id, task_id,
                   framed, queued_at, claimed_at, injected_at, channel
            FROM a2a_message;
        DROP TABLE a2a_message;
        ALTER TABLE a2a_message_new RENAME TO a2a_message;
        CREATE INDEX IF NOT EXISTS a2a_message_pending_idx
            ON a2a_message (run_id, injected_at, claimed_at, queued_at) WHERE fake = 0;
        RELEASE SAVEPOINT a2a_message_rebuild;",
    );
    if let Err(e) = res {
        let _ = conn.execute_batch(
            "ROLLBACK TO SAVEPOINT a2a_message_rebuild; RELEASE SAVEPOINT a2a_message_rebuild;",
        );
        return Err(anyhow::anyhow!(e))
            .context("Failed to relax a2a_message.framed to NULL (table rebuild)");
    }
    Ok(())
}

const A2A_AUDIT_V7_SQL: &str = "
CREATE TABLE IF NOT EXISTS a2a_audit (
    run_id TEXT NOT NULL,
    message_id TEXT NOT NULL,
    from_agent_id TEXT NOT NULL,
    to_agent_id TEXT NOT NULL,
    jobset_id TEXT,
    message_size INTEGER NOT NULL,
    channel TEXT,
    delivered_at INTEGER,
    injected_at INTEGER,
    outcome TEXT NOT NULL,
    timestamp INTEGER NOT NULL,
    PRIMARY KEY (run_id, message_id, outcome)
);
CREATE INDEX IF NOT EXISTS a2a_audit_timestamp_idx ON a2a_audit (timestamp) WHERE outcome IS NOT NULL;
CREATE INDEX IF NOT EXISTS a2a_audit_run_idx ON a2a_audit (run_id);
";

fn applied_sessions_v8(conn: &Connection) -> Result<()> {
    conn.execute_batch(APPLIED_SESSIONS_V8_SQL)
        .context("Failed to initialize applied_sessions table")?;
    Ok(())
}

const APPLIED_SESSIONS_V8_SQL: &str = "
CREATE TABLE IF NOT EXISTS applied_sessions (
    name TEXT PRIMARY KEY,
    config_json TEXT NOT NULL,
    config_hash TEXT NOT NULL,
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
);
";

fn quota_tables_v9(conn: &Connection) -> Result<()> {
    conn.execute_batch(QUOTA_TABLES_V9_SQL)
        .context("Failed to initialize quota_snapshots and usage_ledger tables")?;
    Ok(())
}

const QUOTA_TABLES_V9_SQL: &str = "
CREATE TABLE IF NOT EXISTS quota_snapshots (
    engine TEXT NOT NULL,
    account_key TEXT NOT NULL,
    json TEXT NOT NULL,
    fetched_at INTEGER NOT NULL,
    PRIMARY KEY (engine, account_key)
);
CREATE TABLE IF NOT EXISTS usage_ledger (
    id INTEGER PRIMARY KEY,
    ts INTEGER NOT NULL,
    engine TEXT NOT NULL,
    model TEXT NOT NULL,
    input_tokens INTEGER NOT NULL,
    output_tokens INTEGER NOT NULL,
    cost_usd REAL,
    job_id TEXT
);
CREATE INDEX IF NOT EXISTS usage_ledger_ts_idx ON usage_ledger (ts);
";

/// Adds the `retry_count` column to `usage_ledger` (idempotent), so a
/// retried run (same `job_id`, bumped `retry_count`) can record its own
/// usage row instead of being dropped by the per-`job_id` dedup. Also adds a
/// `job_id` index so the dedup lookup and sliding-window queries stay cheap.
fn usage_ledger_retry_count_v10(conn: &Connection) -> Result<()> {
    let columns: Vec<String> = {
        let mut stmt = conn
            .prepare("PRAGMA table_info(usage_ledger)")
            .context("Failed to inspect the usage_ledger table")?;
        let rows = stmt
            .query_map([], |row| row.get::<_, String>(1))
            .context("Failed to read the usage_ledger table columns")?;
        rows.filter_map(|r| r.ok()).collect()
    };
    if !columns.iter().any(|c| c == "retry_count") {
        if let Err(e) =
            conn.execute_batch("ALTER TABLE usage_ledger ADD COLUMN retry_count INTEGER;")
        {
            if !e.to_string().contains("duplicate column") {
                return Err(e).context("Failed to add usage_ledger.retry_count column");
            }
        }
    }
    conn.execute_batch("CREATE INDEX IF NOT EXISTS usage_ledger_job_idx ON usage_ledger (job_id);")
        .context("Failed to create the usage_ledger job index")?;
    Ok(())
}

/// Adds `paused_at` to `run_meta` (migration 14) so resume can exclude the
/// paused duration from a job's `max_runtime` clock.
fn session_remote_control_v17(conn: &Connection) -> Result<()> {
    let columns: Vec<String> = {
        let mut stmt = conn
            .prepare("PRAGMA table_info(session_state)")
            .context("Failed to inspect the session_state table")?;
        let rows = stmt
            .query_map([], |row| row.get::<_, String>(1))
            .context("Failed to read the session_state table columns")?;
        rows.filter_map(|r| r.ok()).collect()
    };
    if !columns.iter().any(|c| c == "remote_control") {
        if let Err(e) =
            conn.execute_batch("ALTER TABLE session_state ADD COLUMN remote_control TEXT;")
        {
            if !e.to_string().contains("duplicate column") {
                return Err(e).context("Failed to add session_state.remote_control column");
            }
        }
    }
    Ok(())
}

/// Adds `repo_note` to `session_state` (migration 21): the note the
/// session-clone init container left next to the session workdir (the kept
/// folder of a changed repository address, or a blocked ref change). The
/// supervisor re-reads it at every session start; `None` (an absent column
/// reads empty) when the workdir has no note.
fn session_repo_note_v21(conn: &Connection) -> Result<()> {
    let columns: Vec<String> = {
        let mut stmt = conn
            .prepare("PRAGMA table_info(session_state)")
            .context("Failed to inspect the session_state table")?;
        let rows = stmt
            .query_map([], |row| row.get::<_, String>(1))
            .context("Failed to read the session_state table columns")?;
        rows.filter_map(|r| r.ok()).collect()
    };
    if !columns.iter().any(|c| c == "repo_note") {
        if let Err(e) = conn.execute_batch("ALTER TABLE session_state ADD COLUMN repo_note TEXT;") {
            if !e.to_string().contains("duplicate column") {
                return Err(e).context("Failed to add session_state.repo_note column");
            }
        }
    }
    Ok(())
}

fn run_meta_paused_at_v15(conn: &Connection) -> Result<()> {
    let columns: Vec<String> = {
        let mut stmt = conn
            .prepare("PRAGMA table_info(run_meta)")
            .context("Failed to inspect the run_meta table")?;
        let rows = stmt
            .query_map([], |row| row.get::<_, String>(1))
            .context("Failed to read the run_meta table columns")?;
        rows.filter_map(|r| r.ok()).collect()
    };
    if !columns.iter().any(|c| c == "paused_at") {
        if let Err(e) = conn.execute_batch("ALTER TABLE run_meta ADD COLUMN paused_at INTEGER;") {
            if !e.to_string().contains("duplicate column") {
                return Err(e).context("Failed to add run_meta.paused_at column");
            }
        }
    }
    Ok(())
}

/// Adds compaction status columns (`compact_cause`, `compact_tokens_before`,
/// `compact_tokens_after`) to `run_meta` (migration 16) so a job or session can
/// report its last compaction: when it happened, why (automatic / action /
/// retry), and the token counts the engine reported when it provides them.
fn run_meta_compact_status_v16(conn: &Connection) -> Result<()> {
    let columns: Vec<String> = {
        let mut stmt = conn
            .prepare("PRAGMA table_info(run_meta)")
            .context("Failed to inspect the run_meta table")?;
        let rows = stmt
            .query_map([], |row| row.get::<_, String>(1))
            .context("Failed to read the run_meta table columns")?;
        rows.filter_map(|r| r.ok()).collect()
    };
    let add = |column: &str, sql: &str| -> Result<()> {
        if columns.iter().any(|c| c == column) {
            return Ok(());
        }
        if let Err(e) = conn.execute_batch(sql) {
            if !e.to_string().contains("duplicate column") {
                return Err(e).context(format!("Failed to add run_meta.{column} column"));
            }
        }
        Ok(())
    };
    add(
        "compact_cause",
        "ALTER TABLE run_meta ADD COLUMN compact_cause TEXT;",
    )?;
    add(
        "compact_tokens_before",
        "ALTER TABLE run_meta ADD COLUMN compact_tokens_before INTEGER;",
    )?;
    add(
        "compact_tokens_after",
        "ALTER TABLE run_meta ADD COLUMN compact_tokens_after INTEGER;",
    )?;
    Ok(())
}

/// Every declared migration, in application order. Append new migrations at
/// the end (additive, ascending version); see the module docs.
pub const MIGRATIONS: &[Migration] = &[
    Migration {
        version: 1,
        name: "jobs table",
        apply: jobs_table_v1,
    },
    Migration {
        version: 2,
        name: "supervisor and session state tables",
        apply: supervisor_session_state_v2,
    },
    Migration {
        version: 3,
        name: "A2A inbox tables",
        apply: a2a_inbox_v3,
    },
    Migration {
        version: 4,
        name: "supervisor heartbeat milliseconds",
        apply: supervisor_heartbeat_ms_v4,
    },
    Migration {
        version: 5,
        name: "run_meta table",
        apply: run_meta_v5,
    },
    Migration {
        version: 6,
        name: "jobset and jobset_member tables",
        apply: jobset_tables_v6,
    },
    Migration {
        version: 7,
        name: "A2A audit table",
        apply: a2a_audit_v7,
    },
    Migration {
        version: 8,
        name: "applied_sessions table",
        apply: applied_sessions_v8,
    },
    Migration {
        version: 9,
        name: "quota_snapshots and usage_ledger tables",
        apply: quota_tables_v9,
    },
    Migration {
        version: 10,
        name: "usage_ledger retry_count column",
        apply: usage_ledger_retry_count_v10,
    },
    Migration {
        version: 11,
        name: "jobs idempotency_key column",
        apply: jobs_idempotency_key_v11,
    },
    Migration {
        version: 12,
        name: "drop jobset and jobset_member tables",
        apply: drop_jobset_tables_v12,
    },
    Migration {
        version: 13,
        name: "jobs continuation_count column",
        apply: jobs_continuation_count_v13,
    },
    Migration {
        version: 14,
        name: "usage_ledger attempt-unique index",
        apply: usage_ledger_attempt_unique_v14,
    },
    Migration {
        version: 15,
        name: "run_meta paused_at column",
        apply: run_meta_paused_at_v15,
    },
    Migration {
        version: 16,
        name: "run_meta compaction status columns",
        apply: run_meta_compact_status_v16,
    },
    Migration {
        version: 17,
        name: "session_state remote_control column",
        apply: session_remote_control_v17,
    },
    Migration {
        version: 18,
        name: "jobs compact_before_retry column",
        apply: jobs_compact_before_retry_v18,
    },
    Migration {
        version: 19,
        name: "session_events table",
        apply: session_events_v19,
    },
    Migration {
        version: 20,
        name: "jobs reason column",
        apply: jobs_reason_v20,
    },
    Migration {
        version: 21,
        name: "session_state repo_note column",
        apply: session_repo_note_v21,
    },
];

/// One usage row per (job, retry attempt) so that concurrent recorders of the
/// same attempt cannot double-record: duplicates that already exist are
/// collapsed to the earliest row, then a partial unique index enforces it.
fn usage_ledger_attempt_unique_v14(conn: &Connection) -> Result<()> {
    conn.execute_batch(
        "DELETE FROM usage_ledger
         WHERE job_id IS NOT NULL
           AND id NOT IN (
               SELECT MIN(id) FROM usage_ledger
               WHERE job_id IS NOT NULL
               GROUP BY job_id, COALESCE(retry_count, -1)
           );
         CREATE UNIQUE INDEX IF NOT EXISTS usage_ledger_attempt_unique
             ON usage_ledger (job_id, COALESCE(retry_count, -1))
             WHERE job_id IS NOT NULL;",
    )
    .context("Failed to make the usage ledger attempt-unique")
}

/// How many times a job was continued after a worker restart interrupted it.
fn jobs_continuation_count_v13(conn: &Connection) -> Result<()> {
    if job_columns(conn)?.iter().any(|c| c == "continuation_count") {
        return Ok(());
    }
    conn.execute_batch("ALTER TABLE jobs ADD COLUMN continuation_count INTEGER NOT NULL DEFAULT 0;")
        .context("Failed to add jobs.continuation_count column")
}

/// Whether the job was started with compaction before a retry (nullable 0/1
/// INTEGER, NULL = unset/not stored). Deliberately its own migration and not
/// part of the migration-1 column list: a live database whose `user_version`
/// is already at or above 1 never re-runs the migration-1 column upgrades, so
/// the column has to arrive as a later, dedicated migration for existing
/// databases to pick it up.
fn jobs_compact_before_retry_v18(conn: &Connection) -> Result<()> {
    if job_columns(conn)?
        .iter()
        .any(|c| c == "compact_before_retry")
    {
        return Ok(());
    }
    conn.execute_batch("ALTER TABLE jobs ADD COLUMN compact_before_retry INTEGER;")
        .context("Failed to add jobs.compact_before_retry column")
}

/// The recorded cause of a job's non-done terminal outcome (nullable TEXT,
/// NULL = never set): the engine's error text, or `exit code N: last line`
/// for plain process failures, or the kill reason for stopped/timed-out
/// jobs. Redacted, one line, at most 500 characters.
fn jobs_reason_v20(conn: &Connection) -> Result<()> {
    if job_columns(conn)?.iter().any(|c| c == "reason") {
        return Ok(());
    }
    conn.execute_batch("ALTER TABLE jobs ADD COLUMN reason TEXT;")
        .context("Failed to add jobs.reason column")
}

fn job_columns(conn: &Connection) -> Result<Vec<String>> {
    let mut stmt = conn
        .prepare("PRAGMA table_info(jobs)")
        .context("Failed to inspect the jobs table")?;
    let rows = stmt
        .query_map([], |row| row.get::<_, String>(1))
        .context("Failed to read the jobs table columns")?;
    Ok(rows.filter_map(|r| r.ok()).collect())
}

fn drop_jobset_tables_v12(conn: &Connection) -> Result<()> {
    conn.execute_batch(
        "DROP TABLE IF EXISTS jobset_member;
         DROP TABLE IF EXISTS jobset;",
    )
    .context("Failed to drop jobset tables")
}

fn jobs_idempotency_key_v11(conn: &Connection) -> Result<()> {
    let columns = job_columns(conn)?;
    if !columns.iter().any(|c| c == "idempotency_key") {
        if let Err(e) = conn.execute_batch("ALTER TABLE jobs ADD COLUMN idempotency_key TEXT;") {
            if !e.to_string().contains("duplicate column") {
                return Err(e).context("Failed to add jobs.idempotency_key column");
            }
        }
    }
    conn.execute_batch(
        "CREATE UNIQUE INDEX IF NOT EXISTS idx_jobs_idempotency_key ON jobs(idempotency_key) WHERE idempotency_key IS NOT NULL;",
    )
    .context("Failed to create idx_jobs_idempotency_key")?;
    Ok(())
}

/// The highest declared migration version (the schema version a fully
/// migrated database carries).
pub fn current_version() -> i64 {
    MIGRATIONS.last().map(|m| m.version).unwrap_or(0)
}

/// Brings the database up to [`current_version`]: applies every declared
/// migration above the database's `PRAGMA user_version`, in order, and
/// leaves the version recorded. Re-running on an up-to-date database is a
/// no-op; two concurrent processes migrating the same database are safe
/// (migrations are additive and idempotent). Refuses a database whose
/// `user_version` exceeds [`current_version`] (created by a newer binary).
pub fn migrate(conn: &Connection) -> Result<i64> {
    let max_known = current_version();
    // Fast path: already at the latest version without taking a write lock.
    let initial: i64 = conn.query_row("PRAGMA user_version", [], |row| row.get(0))?;
    if initial > max_known {
        anyhow::bail!(
            "state database schema user_version ({initial}) is newer than the highest migration known to this binary ({max_known})"
        );
    }
    if initial == max_known {
        return Ok(initial);
    }

    // Serialize concurrent openers (e.g. migration 6 creating tables and
    // migration 12 dropping them) with an exclusive write transaction.
    conn.execute_batch("BEGIN IMMEDIATE")
        .context("failed to begin migration transaction")?;
    let res = (|| -> Result<i64> {
        let mut version: i64 = conn.query_row("PRAGMA user_version", [], |row| row.get(0))?;
        if version > max_known {
            anyhow::bail!(
                "state database schema user_version ({version}) is newer than the highest migration known to this binary ({max_known})"
            );
        }
        for migration in MIGRATIONS {
            if migration.version <= version {
                continue;
            }
            (migration.apply)(conn).with_context(|| {
                format!(
                    "migration {} ({}) failed",
                    migration.version, migration.name
                )
            })?;
            conn.pragma_update(None, "user_version", migration.version)
                .with_context(|| {
                    format!("failed to record schema version {}", migration.version)
                })?;
            version = migration.version;
        }
        Ok(version)
    })();

    match res {
        Ok(v) => {
            conn.execute_batch("COMMIT")
                .context("failed to commit migration transaction")?;
            Ok(v)
        }
        Err(e) => {
            let _ = conn.execute_batch("ROLLBACK");
            Err(e)
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use rusqlite::params;

    #[test]
    fn migrations_are_ascending() {
        for w in MIGRATIONS.windows(2) {
            assert!(
                w[0].version < w[1].version,
                "migrations must be declared in strictly ascending order"
            );
        }
        let mut seen = std::collections::BTreeSet::new();
        for m in MIGRATIONS {
            assert!(
                seen.insert(m.version),
                "duplicate migration version {}",
                m.version
            );
        }
    }

    #[test]
    fn an_older_jobs_table_gets_the_continuation_count() {
        let conn = Connection::open_in_memory().unwrap();
        conn.execute_batch("CREATE TABLE jobs (job_id TEXT PRIMARY KEY);")
            .unwrap();
        jobs_continuation_count_v13(&conn).unwrap();
        jobs_continuation_count_v13(&conn).unwrap();
        conn.execute("INSERT INTO jobs (job_id) VALUES ('old')", [])
            .unwrap();
        let count: i64 = conn
            .query_row("SELECT continuation_count FROM jobs", [], |row| row.get(0))
            .unwrap();
        assert_eq!(count, 0);
    }

    #[test]
    fn migrate_creates_all_tables_on_a_fresh_database() {
        let conn = Connection::open_in_memory().unwrap();
        let version = migrate(&conn).unwrap();
        assert_eq!(version, current_version());

        for table in [
            "jobs",
            "supervisor_state",
            "session_state",
            "a2a_message",
            "a2a_expiry",
            "run_meta",
            "a2a_audit",
            "applied_sessions",
            "session_events",
        ] {
            let exists: bool = conn
                .query_row(
                    "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type = 'table' AND name = ?1)",
                    params![table],
                    |row| row.get(0),
                )
                .unwrap();
            assert!(exists, "table {table} must exist after migrate");
        }
    }

    #[test]
    fn migrate_upgrades_a_v16_database_adds_compact_before_retry() -> Result<()> {
        let conn = Connection::open_in_memory().unwrap();
        // Build a database exactly at version 16, as a live deployment that
        // migrated before the compaction column existed would have. It must
        // NOT carry compact_before_retry yet.
        for m in MIGRATIONS.iter().filter(|m| m.version <= 16) {
            (m.apply)(&conn).unwrap();
            conn.pragma_update(None, "user_version", m.version).unwrap();
        }
        assert_eq!(
            conn.query_row("PRAGMA user_version", [], |r| r.get::<_, i64>(0))
                .unwrap(),
            16
        );
        assert!(
            !job_columns(&conn)?
                .iter()
                .any(|c| c == "compact_before_retry"),
            "a version 16 database must not have the column yet"
        );

        // An existing job row survives the upgrade.
        conn.execute(
            "INSERT INTO jobs (job_id, project, prompt, resolved_prompt, sandbox, mode, add_dirs, created_at, worktree_path, branch, base_ref, retry_count)
             VALUES ('v16job', 'p', 'pr', 'pr', 0, 'plan', '[]', 0, '/wt', 'b', 'main', 0)",
            [],
        )
        .unwrap();

        let version = migrate(&conn).unwrap();
        assert_eq!(version, current_version());

        assert!(
            job_columns(&conn)?
                .iter()
                .any(|c| c == "compact_before_retry"),
            "the upgrade must add the compact_before_retry column"
        );
        // The column is NULL (unset) for the pre-existing row.
        let val: Option<i64> = conn
            .query_row(
                "SELECT compact_before_retry FROM jobs WHERE job_id = 'v16job'",
                [],
                |r| r.get(0),
            )
            .unwrap();
        assert_eq!(val, None);

        // Idempotent: a second migrate is a no-op and keeps the column.
        let again = migrate(&conn).unwrap();
        assert_eq!(again, current_version());
        Ok(())
    }

    #[test]
    fn migrate_upgrades_a_v19_database_adds_jobs_reason() -> Result<()> {
        let conn = Connection::open_in_memory().unwrap();
        // Build a database exactly at version 19, as a live deployment that
        // migrated before the reason column existed would have.
        for m in MIGRATIONS.iter().filter(|m| m.version <= 19) {
            (m.apply)(&conn).unwrap();
            conn.pragma_update(None, "user_version", m.version).unwrap();
        }
        assert!(
            !job_columns(&conn)?.iter().any(|c| c == "reason"),
            "a version 19 database must not have the column yet"
        );

        // An existing job row survives the upgrade with no recorded cause.
        conn.execute(
            "INSERT INTO jobs (job_id, project, prompt, resolved_prompt, sandbox, mode, add_dirs, created_at, worktree_path, branch, base_ref, retry_count)
             VALUES ('v19job', 'p', 'pr', 'pr', 0, 'plan', '[]', 0, '/wt', 'b', 'main', 0)",
            [],
        )
        .unwrap();

        let version = migrate(&conn).unwrap();
        assert_eq!(version, current_version());

        assert!(
            job_columns(&conn)?.iter().any(|c| c == "reason"),
            "the upgrade must add the jobs.reason column"
        );
        // The column is NULL (unset) for the pre-existing row.
        let val: Option<String> = conn
            .query_row("SELECT reason FROM jobs WHERE job_id = 'v19job'", [], |r| {
                r.get(0)
            })
            .unwrap();
        assert_eq!(val, None);

        // Idempotent: a second migrate is a no-op and keeps the column.
        let again = migrate(&conn).unwrap();
        assert_eq!(again, current_version());
        Ok(())
    }

    #[test]
    fn migrate_is_idempotent() {
        let conn = Connection::open_in_memory().unwrap();
        let first = migrate(&conn).unwrap();
        let second = migrate(&conn).unwrap();
        assert_eq!(first, second);
        assert_eq!(second, current_version());
    }

    #[test]
    fn migrate_upgrades_a_pre_framework_jobs_database() {
        let conn = Connection::open_in_memory().unwrap();
        // The OLD jobs schema (before read_only / engine et al existed),
        // written before the migration framework: user_version stays 0.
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
            );
            INSERT INTO jobs (job_id, project, prompt, resolved_prompt, sandbox, mode, add_dirs, created_at, worktree_path, branch, base_ref, retry_count)
            VALUES ('oldjob01', 'p', 'pr', 'pr', 0, 'plan', '[]', 0, '/wt', 'b', 'main', 0);",
        )
        .unwrap();

        migrate(&conn).unwrap();

        let engine: Option<String> = conn
            .query_row(
                "SELECT engine FROM jobs WHERE job_id = 'oldjob01'",
                [],
                |r| r.get(0),
            )
            .unwrap();
        assert_eq!(engine, None, "the legacy column must be added and NULL");
        let read_only: i64 = conn
            .query_row(
                "SELECT read_only FROM jobs WHERE job_id = 'oldjob01'",
                [],
                |r| r.get(0),
            )
            .unwrap();
        assert_eq!(read_only, 0);
        let version: i64 = conn
            .query_row("PRAGMA user_version", [], |r| r.get(0))
            .unwrap();
        assert_eq!(version, current_version());
    }

    #[test]
    fn migrate_1_to_5_with_sample_rows_then_7() {
        let conn = Connection::open_in_memory().unwrap();
        // Apply the lower migrations explicitly (1 through 5; version 6 is
        // owned by the parallel C1 JobsetStore step and not present here).
        for m in MIGRATIONS.iter().filter(|m| m.version <= 5) {
            (m.apply)(&conn).unwrap();
            conn.pragma_update(None, "user_version", m.version).unwrap();
        }
        assert_eq!(
            conn.query_row("PRAGMA user_version", [], |r| r.get::<_, i64>(0))
                .unwrap(),
            5
        );

        // Insert sample job and session row
        conn.execute(
            "INSERT INTO jobs (job_id, project, prompt, resolved_prompt, sandbox, mode, add_dirs, created_at, worktree_path, branch, base_ref, retry_count)
             VALUES ('sample-job-1', 'test', 'do work', 'do work', 0, 'plan', '[]', 0, '/tmp/wt', 'main', 'main', 0)",
            [],
        ).unwrap();
        conn.execute(
            "INSERT INTO session_state (name, status, updated_at) VALUES ('sample-session-1', 'running', 123456)",
            [],
        ).unwrap();

        // Now run migrate(&conn), which applies migrations 5 and 6
        let version = migrate(&conn).unwrap();
        assert_eq!(version, current_version());
        assert!(
            version >= 6,
            "the jobset tables migration must have applied"
        );

        // Verify run_meta exists and accepts rows
        conn.execute(
            "INSERT INTO run_meta (run_id, kind, paused, compact_summary, compacted_at, forked_from, updated_at)
             VALUES ('sample-job-1', 'job', 1, 'compacted', 123, NULL, 456)",
            [],
        ).unwrap();

        let paused: i64 = conn
            .query_row(
                "SELECT paused FROM run_meta WHERE run_id = 'sample-job-1'",
                [],
                |r| r.get(0),
            )
            .unwrap();
        assert_eq!(paused, 1);

        // The audit table accepts a metadata-only row.
        conn.execute(
            "INSERT INTO a2a_audit (run_id, message_id, from_agent_id, to_agent_id, jobset_id, message_size, channel, delivered_at, injected_at, outcome, timestamp)
             VALUES ('sample-job-1', 'm1', 'a', 'b', 'js', 42, 'hook', NULL, NULL, 'queued', 123)",
            [],
        ).unwrap();
        let outcome: String = conn
            .query_row(
                "SELECT outcome FROM a2a_audit WHERE run_id = 'sample-job-1' AND message_id = 'm1'",
                [],
                |r| r.get(0),
            )
            .unwrap();
        assert_eq!(outcome, "queued");
    }

    #[test]
    fn migrate_usage_ledger_attempt_unique_collapses_existing_duplicates() {
        let conn = Connection::open_in_memory().unwrap();
        // Build a v13 database (before the attempt-unique index) that already
        // holds a double-recorded attempt.
        for m in MIGRATIONS.iter().filter(|m| m.version <= 13) {
            (m.apply)(&conn).unwrap();
            conn.pragma_update(None, "user_version", m.version).unwrap();
        }
        conn.execute(
            "INSERT INTO usage_ledger (ts, engine, model, input_tokens, output_tokens, job_id, retry_count)
             VALUES (1, 'opencode', 'm1', 10, 1, 'j-dup', 0)",
            [],
        )
        .unwrap();
        conn.execute(
            "INSERT INTO usage_ledger (ts, engine, model, input_tokens, output_tokens, job_id, retry_count)
             VALUES (2, 'opencode', 'm1', 10, 1, 'j-dup', 0)",
            [],
        )
        .unwrap();
        // Rows without a job_id never participate in the uniqueness.
        conn.execute(
            "INSERT INTO usage_ledger (ts, engine, model, input_tokens, output_tokens, job_id, retry_count)
             VALUES (3, 'opencode', 'm1', 10, 1, NULL, 0)",
            [],
        )
        .unwrap();
        conn.execute(
            "INSERT INTO usage_ledger (ts, engine, model, input_tokens, output_tokens, job_id, retry_count)
             VALUES (4, 'opencode', 'm1', 10, 1, NULL, 0)",
            [],
        )
        .unwrap();

        let version = migrate(&conn).unwrap();
        assert_eq!(version, current_version());

        // The double-recorded attempt is collapsed to its earliest row, the
        // job-less rows are kept, and raw duplicates are now rejected.
        let rows: i64 = conn
            .query_row(
                "SELECT COUNT(*) FROM usage_ledger WHERE job_id = 'j-dup'",
                [],
                |r| r.get(0),
            )
            .unwrap();
        assert_eq!(rows, 1);
        let nulls: i64 = conn
            .query_row(
                "SELECT COUNT(*) FROM usage_ledger WHERE job_id IS NULL",
                [],
                |r| r.get(0),
            )
            .unwrap();
        assert_eq!(nulls, 2);
        let dup = conn.execute(
            "INSERT INTO usage_ledger (ts, engine, model, input_tokens, output_tokens, job_id, retry_count)
             VALUES (5, 'opencode', 'm1', 10, 1, 'j-dup', 0)",
            [],
        );
        assert!(dup.is_err(), "the index must reject a duplicate attempt");
    }

    #[test]
    fn migrate_refuses_future_user_version() {
        let conn = Connection::open_in_memory().unwrap();
        let future = current_version() + 5;
        conn.pragma_update(None, "user_version", future).unwrap();
        let err = migrate(&conn).unwrap_err().to_string();
        assert!(
            err.contains(&future.to_string()) && err.contains(&current_version().to_string()),
            "error must name both the database user_version and known max version, got: {err}"
        );
    }
}
