//! Quota policy configuration, admission evaluation, and decision history ring.

use std::collections::VecDeque;
use std::sync::Mutex;

use chrono::{DateTime, SecondsFormat, Utc};
use rusqlite::Connection;
use serde::{Deserialize, Serialize};

use crate::core::config::Config;
use crate::core::job::open_state_db;

use super::ledger::{load_all_snapshots, upsert_snapshot};
use super::model::{QuotaSnapshot, QuotaSource, QuotaWindow, WindowName};
use super::pacing::evaluate_window;
use super::providers::antigravity::{model_to_group, refresh_antigravity};
use super::providers::claude::refresh_claude;
use super::providers::ledger::{snapshot_from_ledger, LedgerBudgets};
use super::providers::opencode::refresh_opencode;

const DECISION_RING_CAP: usize = 100;

static DECISION_RING: Mutex<VecDeque<QuotaDecision>> = Mutex::new(VecDeque::new());

/// Enforcement mode for quota admission.
#[derive(Debug, Clone, Copy, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum QuotaMode {
    #[default]
    Off,
    Audit,
    Warn,
    Strict,
}

impl QuotaMode {
    pub fn from_str_lossy(s: &str) -> Option<Self> {
        match s.trim().to_ascii_lowercase().as_str() {
            "off" => Some(Self::Off),
            "audit" => Some(Self::Audit),
            "warn" => Some(Self::Warn),
            "strict" => Some(Self::Strict),
            _ => None,
        }
    }
}

/// Quota policy settings (from `[quota]` in config file and `KUBEADP_QUOTA_*` env).
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct QuotaPolicyConfig {
    pub mode: QuotaMode,
    pub five_hour_min_remaining_percent: f64,
    pub weekly_min_remaining_percent: f64,
    pub weekly_pacing: bool,
    pub five_hour_reserve_percent: f64,
    pub weekly_reserve_percent: f64,
    pub budgets: LedgerBudgets,
    pub account_key: String,
    pub min_refresh_interval_secs: u64,
    pub stale_after_secs: u64,
    pub opencode_tap: bool,
    pub probe_opencode: bool,
}

impl Default for QuotaPolicyConfig {
    fn default() -> Self {
        Self {
            mode: QuotaMode::Off,
            five_hour_min_remaining_percent: 10.0,
            weekly_min_remaining_percent: 5.0,
            weekly_pacing: false,
            five_hour_reserve_percent: 0.0,
            weekly_reserve_percent: 0.0,
            budgets: LedgerBudgets::default(),
            account_key: "default".to_string(),
            min_refresh_interval_secs: 60,
            stale_after_secs: 21_600,
            opencode_tap: true,
            probe_opencode: true,
        }
    }
}

/// Result of evaluating quota admission for an `(engine, model)` request.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct QuotaDecision {
    pub mode: QuotaMode,
    pub allowed: bool,
    pub would_deny: bool,
    pub reasons: Vec<String>,
    pub can_use_percent: f64,
    pub stale: bool,
    pub refreshed: bool,
    pub engine: String,
    pub decided_at: String,
}

fn push_decision(decision: &QuotaDecision) {
    let mut guard = DECISION_RING.lock().unwrap_or_else(|p| p.into_inner());
    if guard.len() >= DECISION_RING_CAP {
        guard.pop_front();
    }
    guard.push_back(decision.clone());
}

/// Returns up to the last 100 [`QuotaDecision`]s (oldest first).
pub fn recent_decisions() -> Vec<QuotaDecision> {
    let guard = DECISION_RING.lock().unwrap_or_else(|p| p.into_inner());
    guard.iter().cloned().collect()
}

fn is_stale(fetched_at_str: &str, now: DateTime<Utc>, threshold_secs: u64) -> bool {
    let Ok(dt) = DateTime::parse_from_rfc3339(fetched_at_str) else {
        return true;
    };
    let age = now
        .signed_duration_since(dt.with_timezone(&Utc))
        .num_seconds();
    age < 0 || age as u64 > threshold_secs
}

/// Reports whether a snapshot is stale: older than `threshold_secs` or any of
/// its windows has already passed its reset time.
pub fn snapshot_is_stale(snap: &QuotaSnapshot, now: DateTime<Utc>, threshold_secs: u64) -> bool {
    is_stale(&snap.fetched_at, now, threshold_secs)
        || snap.windows.iter().any(|w| window_reset_passed(w, now))
}

/// Reports whether a window's reset time has already passed. A window past its
/// reset is stale: its usage values no longer describe the current period.
pub fn window_reset_passed(w: &QuotaWindow, now: DateTime<Utc>) -> bool {
    !w.resets_at.is_empty()
        && DateTime::parse_from_rfc3339(&w.resets_at)
            .map(|rt| now > rt.with_timezone(&Utc))
            .unwrap_or(false)
}

/// Pure evaluation of `snapshots` against `policy` at `now`.
pub fn evaluate_snapshots(
    policy: &QuotaPolicyConfig,
    engine: &str,
    model: Option<&str>,
    snapshots: &[QuotaSnapshot],
    refreshed: bool,
    now: DateTime<Utc>,
) -> QuotaDecision {
    let decided_at = now.to_rfc3339_opts(SecondsFormat::Secs, true);
    if policy.mode == QuotaMode::Off {
        return QuotaDecision {
            mode: policy.mode,
            allowed: true,
            would_deny: false,
            reasons: Vec::new(),
            can_use_percent: 100.0,
            stale: false,
            refreshed,
            engine: engine.to_string(),
            decided_at,
        };
    }

    let relevant: Vec<&QuotaSnapshot> = if engine == "antigravity" {
        let antigravity_snaps: Vec<&QuotaSnapshot> = snapshots
            .iter()
            .filter(|s| s.engine == "antigravity")
            .collect();
        let owned: Vec<QuotaSnapshot> = antigravity_snaps.iter().map(|s| (*s).clone()).collect();
        if let Some(group) = model_to_group(model, &owned) {
            antigravity_snaps
                .into_iter()
                .filter(|s| s.windows.iter().any(|w| w.group == group))
                .collect()
        } else {
            antigravity_snaps
        }
    } else {
        snapshots.iter().filter(|s| s.engine == engine).collect()
    };

    // An engine with no quota source (no windows at all) has no provider
    // quota: there is nothing to read, so admission proceeds.
    if !relevant.is_empty()
        && relevant
            .iter()
            .all(|s| s.source == QuotaSource::None || s.windows.is_empty())
    {
        return QuotaDecision {
            mode: policy.mode,
            allowed: true,
            would_deny: false,
            reasons: Vec::new(),
            can_use_percent: 100.0,
            stale: false,
            refreshed,
            engine: engine.to_string(),
            decided_at,
        };
    }

    // No reading for this engine at all: the provider quota cannot be read.
    // Unreadable means no start in Strict (the same rule as the operator);
    // Audit and Warn allow with would_deny so the operator can hold the job.
    if relevant.is_empty() {
        return QuotaDecision {
            mode: policy.mode,
            allowed: policy.mode != QuotaMode::Strict,
            would_deny: true,
            reasons: vec![format!("no provider quota reading for {engine} yet")],
            can_use_percent: 100.0,
            stale: true,
            refreshed,
            engine: engine.to_string(),
            decided_at,
        };
    }

    let mut reasons = Vec::new();
    let mut min_can_use = f64::INFINITY;
    let mut any_stale = false;

    for snap in &relevant {
        if is_stale(&snap.fetched_at, now, policy.stale_after_secs)
            || snap.windows.iter().any(|w| window_reset_passed(w, now))
        {
            any_stale = true;
        }
        for w in &snap.windows {
            // A window whose reset time has already passed is stale: its usage
            // values describe a finished period. Never use it for pacing or
            // admission; the next refresh replaces it with the current period.
            if window_reset_passed(w, now) {
                continue;
            }
            if !w.enforced {
                continue;
            }
            let (min_rem, reserve) = match w.name {
                WindowName::FiveHour => (
                    policy.five_hour_min_remaining_percent,
                    policy.five_hour_reserve_percent,
                ),
                WindowName::Weekly
                | WindowName::WeeklyOpus
                | WindowName::WeeklySonnet
                | WindowName::WeeklyOauthApps => (
                    policy.weekly_min_remaining_percent,
                    policy.weekly_reserve_percent,
                ),
                WindowName::ExtraUsage
                | WindowName::RequestsPerMinute
                | WindowName::TokensPerMinute
                | WindowName::Budget => {
                    continue;
                }
            };
            let eval = evaluate_window(w, min_rem, reserve, policy.weekly_pacing, now);
            min_can_use = min_can_use.min(eval.can_use_percent);
            if let Some(r) = eval.reason {
                reasons.push(r);
            }
        }
    }

    // A stale snapshot is unreadable: it never admits a start in Strict.
    if any_stale {
        reasons.push(format!(
            "quota snapshot for {engine} is stale (> {}s)",
            policy.stale_after_secs
        ));
    }

    let can_use_percent = if min_can_use.is_finite() {
        min_can_use.max(0.0)
    } else {
        100.0
    };
    let would_deny = !reasons.is_empty();
    let allowed = match policy.mode {
        QuotaMode::Off | QuotaMode::Audit | QuotaMode::Warn => true,
        QuotaMode::Strict => !would_deny,
    };

    QuotaDecision {
        mode: policy.mode,
        allowed,
        would_deny,
        reasons,
        can_use_percent,
        stale: any_stale,
        refreshed,
        engine: engine.to_string(),
        decided_at,
    }
}

fn load_cached_for_engine(conn: &Connection, engine: &str) -> Vec<(QuotaSnapshot, i64)> {
    let all = load_all_snapshots(conn).unwrap_or_default();
    let now_ts = Utc::now().timestamp();
    all.into_iter()
        .filter(|s| s.engine == engine)
        .map(|s| {
            let ts = DateTime::parse_from_rfc3339(&s.fetched_at)
                .map(|d| d.timestamp())
                .unwrap_or(now_ts);
            (s, ts)
        })
        .collect()
}

/// Evaluates quota admission for `(engine, model)` using `config.quota`.
///
/// When `mode != Off`, refreshes the provider snapshot if the cached one is
/// missing or older than `min_refresh_interval_secs`. A failed refresh falls
/// back to the cache and never blocks admission.
pub fn admit(config: &Config, engine: &str, model: Option<&str>) -> QuotaDecision {
    let policy = &config.quota;
    let now = Utc::now();
    if policy.mode == QuotaMode::Off {
        let decision = evaluate_snapshots(policy, engine, model, &[], false, now);
        push_decision(&decision);
        return decision;
    }

    let conn = match open_state_db(&config.state_root) {
        Ok(c) => c,
        Err(_) => {
            let decision = evaluate_snapshots(policy, engine, model, &[], false, now);
            push_decision(&decision);
            return decision;
        }
    };

    let mut refreshed = false;
    let now_ts = now.timestamp();
    let cached = load_cached_for_engine(&conn, engine);
    let needs_refresh = cached.is_empty()
        || cached
            .iter()
            .any(|(_, ts)| now_ts.saturating_sub(*ts) as u64 >= policy.min_refresh_interval_secs);

    let snapshots: Vec<QuotaSnapshot> = if policy.budgets.has_any() {
        // Configured budgets are enforced locally from the usage ledger for every
        // engine (the ledger is recomputed live, so the native probe is bypassed
        // and would otherwise shadow the budget window).
        match snapshot_from_ledger(&conn, engine, &policy.account_key, &policy.budgets, now) {
            Ok(snap) => {
                refreshed = true;
                if let Err(e) = upsert_snapshot(&conn, &snap, now_ts) {
                    tracing::warn!(
                        component = "quota",
                        error = %e,
                        action = "degraded",
                        "failed to persist quota snapshot"
                    );
                }
                vec![snap]
            }
            Err(_) => cached.into_iter().map(|(s, _)| s).collect(),
        }
    } else if needs_refresh {
        match engine {
            "antigravity" => match refresh_antigravity(config, &policy.account_key) {
                Ok(snaps) => {
                    refreshed = true;
                    for s in &snaps {
                        if let Err(e) = upsert_snapshot(&conn, s, now_ts) {
                            tracing::warn!(
                                component = "quota",
                                error = %e,
                                action = "degraded",
                                "failed to persist quota snapshot"
                            );
                        }
                    }
                    snaps
                }
                Err(_) => cached.into_iter().map(|(s, _)| s).collect(),
            },
            "claude-code" => match refresh_claude(config, &policy.account_key) {
                Ok(snap) => {
                    refreshed = true;
                    if let Err(e) = upsert_snapshot(&conn, &snap, now_ts) {
                        tracing::warn!(
                            component = "quota",
                            error = %e,
                            action = "degraded",
                            "failed to persist quota snapshot"
                        );
                    }
                    vec![snap]
                }
                Err(_) => cached.into_iter().map(|(s, _)| s).collect(),
            },
            "opencode" => {
                if policy.probe_opencode {
                    match refresh_opencode(config, &policy.account_key) {
                        Ok(snaps) => {
                            refreshed = true;
                            for s in &snaps {
                                if let Err(e) = upsert_snapshot(&conn, s, now_ts) {
                                    tracing::warn!(
                                        component = "quota",
                                        error = %e,
                                        action = "degraded",
                                        "failed to persist quota snapshot"
                                    );
                                }
                            }
                            snaps
                        }
                        Err(_) => cached.into_iter().map(|(s, _)| s).collect(),
                    }
                } else {
                    cached.into_iter().map(|(s, _)| s).collect()
                }
            }
            _ => {
                match snapshot_from_ledger(&conn, engine, &policy.account_key, &policy.budgets, now)
                {
                    Ok(snap) => {
                        if let Err(e) = upsert_snapshot(&conn, &snap, now_ts) {
                            tracing::warn!(
                                component = "quota",
                                error = %e,
                                action = "degraded",
                                "failed to persist quota snapshot"
                            );
                        }
                        vec![snap]
                    }
                    Err(_) => cached.into_iter().map(|(s, _)| s).collect(),
                }
            }
        }
    } else {
        cached.into_iter().map(|(s, _)| s).collect()
    };

    let decision = evaluate_snapshots(policy, engine, model, &snapshots, refreshed, now);
    push_decision(&decision);
    decision
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::quota::model::{ProviderStatus, QuotaVia};

    fn dt(s: &str) -> DateTime<Utc> {
        DateTime::parse_from_rfc3339(s).unwrap().with_timezone(&Utc)
    }

    fn sample_snap(engine: &str, rem_5h: f64, fetched_at: &str) -> QuotaSnapshot {
        QuotaSnapshot {
            engine: engine.to_string(),
            account_key: "default".to_string(),
            source: QuotaSource::Native,
            via: QuotaVia::Probe,
            fetched_at: fetched_at.to_string(),
            windows: vec![QuotaWindow {
                name: WindowName::FiveHour,
                group: "account".to_string(),
                used_percent: 100.0 - rem_5h,
                remaining_percent: rem_5h,
                resets_at: "2026-10-01T17:00:00Z".to_string(),
                provider_status: ProviderStatus::Allowed,
                enforced: true,
            }],
            provider: None,
            note: None,
        }
    }

    #[test]
    fn evaluate_snapshots_matrix() {
        let now = dt("2026-10-01T12:00:00Z");
        let fresh = "2026-10-01T11:55:00Z";
        let old = "2026-10-01T00:00:00Z";

        // Off mode always allows
        let mut p = QuotaPolicyConfig::default();
        let d_off = evaluate_snapshots(
            &p,
            "claude-code",
            None,
            &[sample_snap("claude-code", 0.0, fresh)],
            false,
            now,
        );
        assert!(d_off.allowed && !d_off.would_deny);

        // Strict mode denies when below min_remaining_percent (10%)
        p.mode = QuotaMode::Strict;
        let d_strict = evaluate_snapshots(
            &p,
            "claude-code",
            None,
            &[sample_snap("claude-code", 5.0, fresh)],
            false,
            now,
        );
        assert!(!d_strict.allowed && d_strict.would_deny);

        // Warn mode allows even when would_deny is true
        p.mode = QuotaMode::Warn;
        let d_warn = evaluate_snapshots(
            &p,
            "claude-code",
            None,
            &[sample_snap("claude-code", 5.0, fresh)],
            false,
            now,
        );
        assert!(d_warn.allowed && d_warn.would_deny);

        // A stale snapshot is unreadable and denies in strict mode
        p.mode = QuotaMode::Strict;
        let d_stale = evaluate_snapshots(
            &p,
            "claude-code",
            None,
            &[sample_snap("claude-code", 50.0, old)],
            false,
            now,
        );
        assert!(d_stale.stale && !d_stale.allowed && d_stale.would_deny);
    }

    #[test]
    fn no_reading_for_engine_is_unreadable() {
        let now = dt("2026-12-22T12:00:00Z");
        let strict = QuotaPolicyConfig {
            mode: QuotaMode::Strict,
            ..QuotaPolicyConfig::default()
        };
        // No snapshot for the engine at all: the provider quota cannot be
        // read, so Strict must not start.
        let d_strict = evaluate_snapshots(&strict, "claude-code", None, &[], false, now);
        assert!(
            d_strict.stale && !d_strict.allowed && d_strict.would_deny,
            "Strict must not start on an unreadable quota (dec={d_strict:?})"
        );
        assert!(
            d_strict
                .reasons
                .iter()
                .any(|r| r.contains("no provider quota reading")),
            "the reason must name the missing reading (dec={d_strict:?})"
        );

        let warn = QuotaPolicyConfig {
            mode: QuotaMode::Warn,
            ..QuotaPolicyConfig::default()
        };
        let d_warn = evaluate_snapshots(&warn, "claude-code", None, &[], false, now);
        assert!(d_warn.allowed && d_warn.would_deny && d_warn.stale);
    }

    #[test]
    fn engine_without_provider_quota_is_not_unreadable() {
        // A snapshot without windows: the engine has no quota source. That is
        // not an unreadable quota, so admission proceeds in every mode, even
        // on an old snapshot.
        let now = dt("2026-12-22T12:00:00Z");
        let snap = QuotaSnapshot {
            engine: "claude-code".to_string(),
            account_key: "default".to_string(),
            source: QuotaSource::None,
            via: QuotaVia::Probe,
            fetched_at: "2026-12-19T00:00:00Z".to_string(),
            windows: Vec::new(),
            provider: None,
            note: None,
        };
        for mode in [QuotaMode::Audit, QuotaMode::Warn, QuotaMode::Strict] {
            let p = QuotaPolicyConfig {
                mode,
                ..QuotaPolicyConfig::default()
            };
            let d = evaluate_snapshots(
                &p,
                "claude-code",
                None,
                std::slice::from_ref(&snap),
                false,
                now,
            );
            assert!(
                d.allowed && !d.would_deny && !d.stale,
                "mode {mode:?} must allow an engine without provider quota (dec={d:?})"
            );
        }
    }

    #[test]
    fn window_reset_passed_detects_expired_windows() {
        let now = dt("2026-12-22T12:00:00Z");
        let mut w = QuotaWindow {
            name: WindowName::Weekly,
            group: "account".to_string(),
            used_percent: 73.0,
            remaining_percent: 27.0,
            resets_at: "2026-12-19T00:00:00Z".to_string(),
            provider_status: ProviderStatus::Allowed,
            enforced: true,
        };
        assert!(window_reset_passed(&w, now));
        w.resets_at = "2026-12-26T00:00:00Z".to_string();
        assert!(!window_reset_passed(&w, now));
        w.resets_at = String::new();
        assert!(!window_reset_passed(&w, now));
        w.resets_at = "not-a-time".to_string();
        assert!(!window_reset_passed(&w, now));
    }

    #[test]
    fn expired_window_is_stale_and_never_used_for_pacing_or_admission() {
        // Weekly window whose reset time passed: even a nearly exhausted
        // remaining percentage from the finished period must neither violate
        // nor pace; the decision is only marked stale.
        let now = dt("2026-12-22T12:00:00Z");
        let p = QuotaPolicyConfig {
            mode: QuotaMode::Strict,
            weekly_pacing: true,
            ..Default::default()
        };
        let snap = QuotaSnapshot {
            engine: "antigravity".to_string(),
            account_key: "default".to_string(),
            source: QuotaSource::Native,
            via: QuotaVia::Probe,
            fetched_at: "2026-12-19T00:00:00Z".to_string(),
            windows: vec![
                QuotaWindow {
                    name: WindowName::Weekly,
                    group: "Gemini Models".to_string(),
                    used_percent: 73.0,
                    remaining_percent: 27.0,
                    resets_at: "2026-12-19T00:00:00Z".to_string(),
                    provider_status: ProviderStatus::Allowed,
                    enforced: true,
                },
                QuotaWindow {
                    name: WindowName::FiveHour,
                    group: "Gemini Models".to_string(),
                    used_percent: 50.0,
                    remaining_percent: 50.0,
                    resets_at: "2026-12-22T15:00:00Z".to_string(),
                    provider_status: ProviderStatus::Allowed,
                    enforced: true,
                },
            ],
            provider: None,
            note: None,
        };
        let d = evaluate_snapshots(&p, "antigravity", None, &[snap], false, now);
        assert!(d.stale, "snapshot with a passed reset must be stale");
        // A stale snapshot never admits a start in strict mode (the same
        // rule as the operator): a fresh reading is required first.
        assert!(
            d.would_deny && !d.allowed,
            "a stale snapshot must not start in strict: {:?}",
            d.reasons
        );
        // The expired weekly window's old numbers are still never used for
        // pacing or admission: no reason names a pacing or minimum violation.
        for r in &d.reasons {
            assert!(
                !r.contains("pace") && !r.contains("minimum"),
                "the expired window must not be evaluated: {:?}",
                d.reasons
            );
        }
        // The live five-hour window (fresh, 50% remaining) still evaluates.
        assert!((d.can_use_percent - 50.0).abs() < 0.01);

        // A current (not yet reset) window that is exhausted still violates.
        let snap2 = QuotaSnapshot {
            engine: "antigravity".to_string(),
            account_key: "default".to_string(),
            source: QuotaSource::Native,
            via: QuotaVia::Probe,
            fetched_at: "2026-12-22T11:00:00Z".to_string(),
            windows: vec![QuotaWindow {
                name: WindowName::FiveHour,
                group: "Gemini Models".to_string(),
                used_percent: 95.0,
                remaining_percent: 5.0,
                resets_at: "2026-12-22T15:00:00Z".to_string(),
                provider_status: ProviderStatus::Allowed,
                enforced: true,
            }],
            provider: None,
            note: None,
        };
        let d_live = evaluate_snapshots(&p, "antigravity", None, &[snap2], false, now);
        assert!(
            d_live.would_deny && d_live.reasons.iter().any(|r| r.contains("FiveHour")),
            "current window exhaustion must still be reported"
        );

        // A stale snapshot is unreadable and still denies in strict mode.
        let snap3 = QuotaSnapshot {
            engine: "antigravity".to_string(),
            account_key: "default".to_string(),
            source: QuotaSource::Native,
            via: QuotaVia::Probe,
            fetched_at: "2026-12-19T00:00:00Z".to_string(),
            windows: vec![QuotaWindow {
                name: WindowName::Weekly,
                group: "Gemini Models".to_string(),
                used_percent: 73.0,
                remaining_percent: 27.0,
                resets_at: "2026-12-19T00:00:00Z".to_string(),
                provider_status: ProviderStatus::Allowed,
                enforced: true,
            }],
            provider: None,
            note: None,
        };
        let d_deny = evaluate_snapshots(&p, "antigravity", None, &[snap3], false, now);
        assert!(d_deny.stale && d_deny.would_deny && !d_deny.allowed);
    }

    #[test]
    fn snapshot_is_stale_matches_policy_criteria() {
        let now = dt("2026-12-22T12:00:00Z");
        let live_reset = "2026-12-23T00:00:00Z";
        let mut fresh = sample_snap("antigravity", 50.0, "2026-12-22T11:00:00Z");
        fresh.windows[0].resets_at = live_reset.to_string();
        assert!(!snapshot_is_stale(&fresh, now, 21_600));
        let mut old = sample_snap("antigravity", 50.0, "2026-12-19T00:00:00Z");
        old.windows[0].resets_at = live_reset.to_string();
        assert!(snapshot_is_stale(&old, now, 21_600));
        // Fresh fetch, but the only window already reset.
        let mut expired = sample_snap("antigravity", 50.0, "2026-12-22T11:00:00Z");
        expired.windows[0].resets_at = "2026-12-22T10:00:00Z".to_string();
        assert!(snapshot_is_stale(&expired, now, 21_600));
    }
}
