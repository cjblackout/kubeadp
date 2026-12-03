//! Ledger quota provider: computes sliding 5h / 7d usage against configured budgets.

use anyhow::Result;
use chrono::{DateTime, Duration, SecondsFormat, Utc};
use rusqlite::Connection;

use crate::core::quota::ledger::sum_usage_since;
use crate::core::quota::model::{
    ProviderStatus, QuotaSnapshot, QuotaSource, QuotaVia, QuotaWindow, WindowName,
};

/// Optional token and cost budgets for sliding 5-hour and 7-day windows.
#[derive(Debug, Clone, Copy, Default, PartialEq, serde::Serialize, serde::Deserialize)]
pub struct LedgerBudgets {
    pub five_hour_tokens: Option<u64>,
    pub five_hour_cost_usd: Option<f64>,
    pub weekly_tokens: Option<u64>,
    pub weekly_cost_usd: Option<f64>,
}

impl LedgerBudgets {
    pub fn has_any(&self) -> bool {
        self.five_hour_tokens.is_some()
            || self.five_hour_cost_usd.is_some()
            || self.weekly_tokens.is_some()
            || self.weekly_cost_usd.is_some()
    }
}

fn budget_used_percent(
    tokens: u64,
    cost_usd: f64,
    token_budget: Option<u64>,
    cost_budget: Option<f64>,
) -> Option<f64> {
    let mut max_pct: Option<f64> = None;
    if let Some(tb) = token_budget {
        if tb > 0 {
            let pct = (tokens as f64 / tb as f64 * 100.0).clamp(0.0, 100.0);
            max_pct = Some(max_pct.map_or(pct, |m| m.max(pct)));
        }
    }
    if let Some(cb) = cost_budget {
        if cb > 0.0 {
            let pct = (cost_usd / cb * 100.0).clamp(0.0, 100.0);
            max_pct = Some(max_pct.map_or(pct, |m| m.max(pct)));
        }
    }
    max_pct.map(|v| (v * 100.0).round() / 100.0)
}

/// Computes a [`QuotaSnapshot`] from `usage_ledger` for `engine` against `budgets`.
/// Returns `source = QuotaSource::None` when no budget is configured.
pub fn snapshot_from_ledger(
    conn: &Connection,
    engine: &str,
    account_key: &str,
    budgets: &LedgerBudgets,
    now: DateTime<Utc>,
) -> Result<QuotaSnapshot> {
    let fetched_at = now.to_rfc3339_opts(SecondsFormat::Secs, true);
    if !budgets.has_any() {
        return Ok(QuotaSnapshot {
            engine: engine.to_string(),
            account_key: account_key.to_string(),
            source: QuotaSource::None,
            via: QuotaVia::Ledger,
            fetched_at,
            windows: Vec::new(),
            provider: None,
            note: None,
        });
    }

    let now_ts = now.timestamp();
    let mut windows = Vec::new();

    let fh_totals = sum_usage_since(conn, engine, now_ts - 5 * 3600)?;
    if let Some(used) = budget_used_percent(
        fh_totals.total_tokens(),
        fh_totals.cost_usd,
        budgets.five_hour_tokens,
        budgets.five_hour_cost_usd,
    ) {
        let remaining = ((100.0 - used) * 100.0).round() / 100.0;
        windows.push(QuotaWindow {
            name: WindowName::FiveHour,
            group: "account".to_string(),
            used_percent: used,
            remaining_percent: remaining,
            resets_at: (now + Duration::hours(5)).to_rfc3339_opts(SecondsFormat::Secs, true),
            provider_status: if remaining <= 0.0 {
                ProviderStatus::Rejected
            } else {
                ProviderStatus::Allowed
            },
            enforced: true,
        });
    }

    let wk_totals = sum_usage_since(conn, engine, now_ts - 7 * 86_400)?;
    if let Some(used) = budget_used_percent(
        wk_totals.total_tokens(),
        wk_totals.cost_usd,
        budgets.weekly_tokens,
        budgets.weekly_cost_usd,
    ) {
        let remaining = ((100.0 - used) * 100.0).round() / 100.0;
        windows.push(QuotaWindow {
            name: WindowName::Weekly,
            group: "account".to_string(),
            used_percent: used,
            remaining_percent: remaining,
            resets_at: (now + Duration::days(7)).to_rfc3339_opts(SecondsFormat::Secs, true),
            provider_status: if remaining <= 0.0 {
                ProviderStatus::Rejected
            } else {
                ProviderStatus::Allowed
            },
            enforced: true,
        });
    }

    let note = if fh_totals.total_tokens() == 0
        && fh_totals.cost_usd == 0.0
        && wk_totals.total_tokens() == 0
        && wk_totals.cost_usd == 0.0
    {
        Some(format!("no usage reported by engine {engine}"))
    } else {
        None
    };

    Ok(QuotaSnapshot {
        engine: engine.to_string(),
        account_key: account_key.to_string(),
        source: QuotaSource::Ledger,
        via: QuotaVia::Ledger,
        fetched_at,
        windows,
        provider: None,
        note,
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::quota::ledger::record_usage;
    use crate::core::quota::policy::{evaluate_snapshots, QuotaMode, QuotaPolicyConfig};
    use crate::state::migrations::migrate;

    #[test]
    fn no_budget_yields_source_none() {
        let conn = Connection::open_in_memory().unwrap();
        migrate(&conn).unwrap();
        let snap = snapshot_from_ledger(
            &conn,
            "opencode",
            "default",
            &LedgerBudgets::default(),
            Utc::now(),
        )
        .unwrap();
        assert_eq!(snap.source, QuotaSource::None);
        assert!(snap.windows.is_empty());
    }

    #[test]
    fn budget_computes_used_and_remaining_percent() {
        let conn = Connection::open_in_memory().unwrap();
        migrate(&conn).unwrap();
        let now = DateTime::parse_from_rfc3339("2026-10-01T12:00:00Z")
            .unwrap()
            .with_timezone(&Utc);
        record_usage(
            &conn,
            now.timestamp() - 600,
            "opencode",
            "m1",
            300,
            200,
            Some(2.5),
            Some("j1"),
            Some(0),
        )
        .unwrap();
        let budgets = LedgerBudgets {
            five_hour_tokens: Some(1000),
            five_hour_cost_usd: Some(10.0),
            weekly_tokens: None,
            weekly_cost_usd: None,
        };
        let snap = snapshot_from_ledger(&conn, "opencode", "default", &budgets, now).unwrap();
        assert_eq!(snap.source, QuotaSource::Ledger);
        assert_eq!(snap.windows.len(), 1);
        assert!((snap.windows[0].used_percent - 50.0).abs() < 1e-9);
        assert!((snap.windows[0].remaining_percent - 50.0).abs() < 1e-9);
    }

    #[test]
    fn strict_mode_denies_once_budget_used_up() {
        let conn = Connection::open_in_memory().unwrap();
        migrate(&conn).unwrap();
        let now = DateTime::parse_from_rfc3339("2026-10-01T12:00:00Z")
            .unwrap()
            .with_timezone(&Utc);
        // Exhaust a 1000-token 5h budget: 900 input + 100 output = 1000 tokens
        // yields a 100% used / 0% remaining window.
        record_usage(
            &conn,
            now.timestamp() - 60,
            "opencode",
            "m1",
            900,
            100,
            None,
            Some("j-exhaust"),
            Some(0),
        )
        .unwrap();
        let budgets = LedgerBudgets {
            five_hour_tokens: Some(1000),
            five_hour_cost_usd: None,
            weekly_tokens: None,
            weekly_cost_usd: None,
        };
        let snap = snapshot_from_ledger(&conn, "opencode", "default", &budgets, now).unwrap();
        assert_eq!(snap.windows[0].provider_status, ProviderStatus::Rejected);
        assert!((snap.windows[0].remaining_percent - 0.0).abs() < 1e-9);

        // Strict mode: the provider Rejected window denies admission.
        let policy = QuotaPolicyConfig {
            mode: QuotaMode::Strict,
            ..Default::default()
        };
        let d = evaluate_snapshots(
            &policy,
            "opencode",
            None,
            std::slice::from_ref(&snap),
            false,
            now,
        );
        assert!(!d.allowed);
        assert!(d.would_deny);
        assert!(
            d.reasons.iter().any(|r| r.contains("rejected by provider")),
            "expected a provider-rejection reason, got: {:?}",
            d.reasons
        );

        // Audit/Warn modes observe the same would_deny but still allow.
        let policy = QuotaPolicyConfig {
            mode: QuotaMode::Warn,
            ..Default::default()
        };
        let d_warn = evaluate_snapshots(
            &policy,
            "opencode",
            None,
            std::slice::from_ref(&snap),
            false,
            now,
        );
        assert!(d_warn.allowed && d_warn.would_deny);

        let policy = QuotaPolicyConfig {
            mode: QuotaMode::Audit,
            ..Default::default()
        };
        let d_audit = evaluate_snapshots(&policy, "opencode", None, &[snap], false, now);
        assert!(d_audit.allowed && d_audit.would_deny);
    }
}
