//! SQLite persistence for normalised quota snapshots and usage ledger rows.

use anyhow::{Context, Result};
use rusqlite::{params, Connection, OptionalExtension};

use super::model::QuotaSnapshot;

/// Sliding window totals from `usage_ledger`.
#[derive(Debug, Clone, Copy, Default, PartialEq)]
pub struct LedgerWindowTotals {
    pub input_tokens: u64,
    pub output_tokens: u64,
    pub cost_usd: f64,
}

impl LedgerWindowTotals {
    pub fn total_tokens(&self) -> u64 {
        self.input_tokens.saturating_add(self.output_tokens)
    }
}

/// Inserts or replaces a [`QuotaSnapshot`] in `quota_snapshots`.
pub fn upsert_snapshot(
    conn: &Connection,
    snapshot: &QuotaSnapshot,
    fetched_at_ts: i64,
) -> Result<()> {
    let json = serde_json::to_string(snapshot).context("failed to serialize quota snapshot")?;
    conn.execute(
        "INSERT INTO quota_snapshots (engine, account_key, json, fetched_at)
         VALUES (?1, ?2, ?3, ?4)
         ON CONFLICT(engine, account_key) DO UPDATE SET
             json = excluded.json,
             fetched_at = excluded.fetched_at",
        params![snapshot.engine, snapshot.account_key, json, fetched_at_ts],
    )
    .context("failed to upsert quota snapshot")?;
    Ok(())
}

/// Loads one [`QuotaSnapshot`] by `(engine, account_key)`.
pub fn load_snapshot(
    conn: &Connection,
    engine: &str,
    account_key: &str,
) -> Result<Option<(QuotaSnapshot, i64)>> {
    let row: Option<(String, i64)> = conn
        .query_row(
            "SELECT json, fetched_at FROM quota_snapshots WHERE engine = ?1 AND account_key = ?2",
            params![engine, account_key],
            |r| Ok((r.get(0)?, r.get(1)?)),
        )
        .optional()
        .context("failed to query quota_snapshots")?;
    match row {
        Some((json, fetched_at)) => {
            let snap: QuotaSnapshot =
                serde_json::from_str(&json).context("failed to parse stored quota snapshot")?;
            Ok(Some((snap, fetched_at)))
        }
        None => Ok(None),
    }
}

/// Loads all stored [`QuotaSnapshot`]s ordered by `(engine, account_key)`.
pub fn load_all_snapshots(conn: &Connection) -> Result<Vec<QuotaSnapshot>> {
    let mut stmt = conn
        .prepare("SELECT json FROM quota_snapshots ORDER BY engine, account_key")
        .context("failed to prepare quota_snapshots query")?;
    let rows = stmt
        .query_map([], |r| r.get::<_, String>(0))
        .context("failed to query quota_snapshots")?;
    let mut out = Vec::new();
    for row in rows {
        let json = row?;
        if let Ok(snap) = serde_json::from_str::<QuotaSnapshot>(&json) {
            out.push(snap);
        }
    }
    Ok(out)
}

/// Appends one usage row to `usage_ledger`.
///
/// Dedup semantics: when `job_id` is `Some`, the row is keyed by the
/// `(job_id, retry_count)` pair. A repeated `record_usage` call for the SAME
/// pair (e.g. the CLI `result` path and the daemon monitor both reporting the
/// same attempt, or a `startup_scan` re-report after a daemon restart) is a
/// no-op. A RETRIED run (same `job_id`, bumped `retry_count`) records a NEW
/// row, so a retried attempt's fresh usage is never dropped by the old
/// per-`job_id` dedup.
#[allow(clippy::too_many_arguments)]
pub fn record_usage(
    conn: &Connection,
    ts: i64,
    engine: &str,
    model: &str,
    input_tokens: u64,
    output_tokens: u64,
    cost_usd: Option<f64>,
    job_id: Option<&str>,
    retry_count: Option<u32>,
) -> Result<()> {
    conn.execute(
        "INSERT OR IGNORE INTO usage_ledger (ts, engine, model, input_tokens, output_tokens, cost_usd, job_id, retry_count)
         VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8)",
        params![
            ts,
            engine,
            model,
            input_tokens as i64,
            output_tokens as i64,
            cost_usd,
            job_id,
            retry_count.map(|r| r as i64)
        ],
    )
    .context("failed to insert usage_ledger row")?;
    Ok(())
}

/// Sums `input_tokens`, `output_tokens`, and `cost_usd` for `engine` since
/// `since_ts` (inclusive).
pub fn sum_usage_since(
    conn: &Connection,
    engine: &str,
    since_ts: i64,
) -> Result<LedgerWindowTotals> {
    let (inp, out, cost): (i64, i64, f64) = conn
        .query_row(
            "SELECT COALESCE(SUM(input_tokens), 0),
                    COALESCE(SUM(output_tokens), 0),
                    COALESCE(SUM(cost_usd), 0.0)
             FROM usage_ledger
             WHERE engine = ?1 AND ts >= ?2",
            params![engine, since_ts],
            |r| Ok((r.get(0)?, r.get(1)?, r.get(2)?)),
        )
        .context("failed to sum usage_ledger")?;
    Ok(LedgerWindowTotals {
        input_tokens: inp.max(0) as u64,
        output_tokens: out.max(0) as u64,
        cost_usd: cost.max(0.0),
    })
}

/// Records a job's terminal usage into the ledger for a given job, opening
/// the shared state database by `state_root`. Best-effort: any error is
/// reported to `stderr` and swallowed, so usage recording can never break a
/// job's result path. Dedup is per `(job_id, retry_count)` inside
/// [`record_usage`], so a retried attempt records its own row.
pub fn record_usage_for_job(
    state_root: &std::path::Path,
    job_id: &str,
    engine: &str,
    model: &str,
    retry_count: u32,
    usage: &crate::engine::JobUsage,
) {
    if crate::state::StateDb::open(state_root).is_ok() {
        if let Ok(conn) = rusqlite::Connection::open(crate::state::StateDb::db_path(state_root)) {
            if let Err(e) = record_usage(
                &conn,
                chrono::Utc::now().timestamp(),
                engine,
                model,
                usage.input_tokens,
                usage.output_tokens,
                usage.cost,
                Some(job_id),
                Some(retry_count),
            ) {
                tracing::warn!(component = "quota", job = %job_id, error = %e, action = "degraded", "failed to record usage in ledger");
            }
        } else {
            tracing::warn!(component = "quota", job = %job_id, error = "state database unavailable", action = "degraded", "failed to open state database for usage recording");
        }
    } else {
        tracing::warn!(component = "quota", job = %job_id, error = "state store unavailable", action = "degraded", "failed to open state store for usage recording");
    }
}

/// Resolves the job's engine and extracts its usage from the job log tail,
/// recording into the ledger for the `(job_id, retry_count)` attempt.
///
/// Used by the terminal-transition path (`compute_and_persist_status`) that
/// `startup_scan` and the CLI status/list/wait surfaces share; the daemon
/// monitor (`run_internal_runner`) records through [`record_usage_for_job`]
/// directly. Best-effort: any failure (engine resolution, log read, ledger
/// write) is silently tolerated, and the per-attempt dedup in [`record_usage`]
/// guarantees exact-once even if the same attempt is reported twice.
pub fn record_terminal_job_usage(
    state_root: &std::path::Path,
    meta: &crate::state::jobs::JobMetadata,
    log_path: &std::path::Path,
) {
    let log = crate::core::job::read_log_tail_pub(log_path);
    let engine_name = meta.engine.as_deref().unwrap_or("unknown");
    let Ok(engine) = crate::core::job::cached_status_engine_registry_pub().for_job(meta) else {
        return;
    };
    let Some(usage) = engine.extract_usage(&log) else {
        return;
    };
    record_usage_for_job(
        state_root,
        &meta.job_id,
        engine_name,
        meta.model.as_deref().unwrap_or(""),
        meta.retry_count,
        &usage,
    );
}

/// Records a SESSION run's usage into the ledger, keyed by the session name.
///
/// Sessions are long-lived interactive processes whose output is kept in an
/// in-memory ring only (no durable log file), so the recording surfaces are
/// the live termination points (e.g. the session supervision loop observing a
/// child exit). Each spawn-to-exit run is keyed on
/// `(job_id = session_name, retry_count = run_index)` exactly like a job
/// attempt, so each run's usage is recorded exactly once; a retried/re-started
/// run (bumped `run_index`) records its own row rather than being dropped by
/// the per-`job_id` dedup. Best-effort like [`record_usage_for_job`]: failures
/// are reported to `stderr` and swallowed.
pub fn record_usage_for_session(
    state_root: &std::path::Path,
    session_name: &str,
    engine: &str,
    model: &str,
    run_index: u32,
    usage: &crate::engine::JobUsage,
) {
    if crate::state::StateDb::open(state_root).is_ok() {
        if let Ok(conn) = rusqlite::Connection::open(crate::state::StateDb::db_path(state_root)) {
            if let Err(e) = record_usage(
                &conn,
                chrono::Utc::now().timestamp(),
                engine,
                model,
                usage.input_tokens,
                usage.output_tokens,
                usage.cost,
                Some(session_name),
                Some(run_index),
            ) {
                tracing::warn!(
                    component = "quota",
                    session = %session_name,
                    error = %e,
                    action = "degraded",
                    "failed to record usage in ledger"
                );
            }
        } else {
            tracing::warn!(
                component = "quota",
                session = %session_name,
                error = "state database unavailable",
                action = "degraded",
                "failed to open state database for usage recording"
            );
        }
    } else {
        tracing::warn!(
            component = "quota",
            session = %session_name,
            error = "state store unavailable",
            action = "degraded",
            "failed to open state store for usage recording"
        );
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::state::migrations::migrate;

    fn test_conn() -> Connection {
        let conn = Connection::open_in_memory().unwrap();
        migrate(&conn).unwrap();
        conn
    }

    #[test]
    fn ledger_sums_sliding_windows() {
        let conn = test_conn();
        let now = 1_700_000_000i64;
        // 8 days ago -> outside 7d
        record_usage(
            &conn,
            now - 8 * 86_400,
            "opencode",
            "m1",
            1000,
            500,
            Some(1.0),
            Some("j0"),
            Some(0),
        )
        .unwrap();
        // 2 days ago -> inside 7d, outside 5h
        record_usage(
            &conn,
            now - 2 * 86_400,
            "opencode",
            "m1",
            200,
            100,
            Some(0.5),
            Some("j1"),
            Some(0),
        )
        .unwrap();
        // 1 hour ago -> inside 5h and 7d
        record_usage(
            &conn,
            now - 3600,
            "opencode",
            "m1",
            50,
            25,
            Some(0.25),
            Some("j2"),
            Some(0),
        )
        .unwrap();

        let five_h = sum_usage_since(&conn, "opencode", now - 5 * 3600).unwrap();
        assert_eq!(five_h.input_tokens, 50);
        assert_eq!(five_h.output_tokens, 25);
        assert!((five_h.cost_usd - 0.25).abs() < 1e-9);

        let weekly = sum_usage_since(&conn, "opencode", now - 7 * 86_400).unwrap();
        assert_eq!(weekly.input_tokens, 250);
        assert_eq!(weekly.output_tokens, 125);
        assert!((weekly.cost_usd - 0.75).abs() < 1e-9);
    }

    #[test]
    fn record_usage_dedups_by_job_and_retry_count() {
        let conn = test_conn();
        let now = 1_700_000_001i64;

        // A repeated report of the SAME attempt (job_id + retry_count) is a
        // no-op: only the first row is kept.
        record_usage(
            &conn,
            now,
            "antigravity",
            "m1",
            100,
            10,
            Some(0.1),
            Some("j-retry"),
            Some(0),
        )
        .unwrap();
        record_usage(
            &conn,
            now + 1,
            "antigravity",
            "m1",
            999,
            999,
            Some(9.9),
            Some("j-retry"),
            Some(0),
        )
        .unwrap();
        let total = sum_usage_since(&conn, "antigravity", now).unwrap();
        assert_eq!(total.input_tokens, 100);
        assert_eq!(total.output_tokens, 10);

        // A RETRIED run (same job_id, bumped retry_count) records a NEW row:
        // its fresh usage must NOT be dropped by the job_id dedup.
        record_usage(
            &conn,
            now,
            "antigravity",
            "m1",
            100,
            10,
            Some(0.1),
            Some("j-retry"),
            Some(1),
        )
        .unwrap();
        let total = sum_usage_since(&conn, "antigravity", now).unwrap();
        assert_eq!(total.input_tokens, 200);
        assert_eq!(total.output_tokens, 20);

        // A row recorded without a retry_count (NULL) does not collide with
        // an explicit attempt-0 row, and NULL rows dedup among themselves.
        record_usage(
            &conn,
            now,
            "antigravity",
            "m1",
            50,
            5,
            Some(0.05),
            Some("j-null"),
            None,
        )
        .unwrap();
        record_usage(
            &conn,
            now,
            "antigravity",
            "m1",
            50,
            5,
            Some(0.05),
            Some("j-null"),
            None,
        )
        .unwrap();
        let total = sum_usage_since(&conn, "antigravity", now).unwrap();
        assert_eq!(total.input_tokens, 250);
        assert_eq!(total.output_tokens, 25);
    }

    #[test]
    fn usage_ledger_index_rejects_duplicate_attempts() {
        let conn = test_conn();
        // The uniqueness is enforced by the database itself, not only by the
        // record_usage caller: a raw duplicate for the same attempt fails.
        conn.execute(
            "INSERT INTO usage_ledger (ts, engine, model, input_tokens, output_tokens, job_id, retry_count)
             VALUES (1, 'opencode', 'm1', 10, 1, 'j-dup', 0)",
            [],
        )
        .unwrap();
        let again = conn.execute(
            "INSERT INTO usage_ledger (ts, engine, model, input_tokens, output_tokens, job_id, retry_count)
             VALUES (2, 'opencode', 'm1', 10, 1, 'j-dup', 0)",
            [],
        );
        assert!(
            again.is_err(),
            "a second row for the same (job_id, retry_count) attempt must be rejected"
        );
    }
}
