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
) -> Result<()> {
    if let Some(jid) = job_id {
        let exists: bool = conn
            .query_row(
                "SELECT EXISTS(SELECT 1 FROM usage_ledger WHERE job_id = ?1)",
                params![jid],
                |row| row.get(0),
            )
            .unwrap_or(false);
        if exists {
            return Ok(());
        }
    }
    conn.execute(
        "INSERT INTO usage_ledger (ts, engine, model, input_tokens, output_tokens, cost_usd, job_id)
         VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7)",
        params![
            ts,
            engine,
            model,
            input_tokens as i64,
            output_tokens as i64,
            cost_usd,
            job_id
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
}
