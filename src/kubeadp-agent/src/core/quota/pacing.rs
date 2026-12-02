//! Pure pacing and window evaluation math for normalised quota windows.

use chrono::{DateTime, Utc};

use super::model::{ProviderStatus, QuotaWindow, WindowName};

/// Result of computing daily pacing for a 7-day weekly window.
#[derive(Debug, Clone, Copy, PartialEq)]
pub struct WeeklyPace {
    /// 1-based day index in the 7-day window (`1..=7`).
    pub window_day: u8,
    /// Cumulative percentage of the weekly budget allowed by `window_day`:
    /// `min(100.0, window_day * 100.0 / 7.0)`.
    pub allowed_used: f64,
    /// Remaining daily-paced headroom: `max(0.0, allowed_used - used_percent)`.
    pub pace_headroom: f64,
    /// True when `used_percent >= allowed_used` (equivalently `pace_headroom == 0.0`).
    pub over_pace: bool,
}

/// Computes the daily pacing of a 7-day weekly window against `now`.
///
/// Window day `n = 1 + whole days elapsed since (resets_at - 7d)`, clamped to
/// `1..=7`. Returns `None` if `resets_at` is not valid RFC3339.
pub fn weekly_pace(used_percent: f64, resets_at: &str, now: DateTime<Utc>) -> Option<WeeklyPace> {
    let reset = DateTime::parse_from_rfc3339(resets_at)
        .ok()?
        .with_timezone(&Utc);
    let secs = reset.signed_duration_since(now).num_seconds().max(0);
    let d = secs.div_euclid(86_400);
    let window_day = (7 - d).clamp(1, 7) as u8;
    let allowed_used = (window_day as f64 * 100.0 / 7.0).min(100.0);
    let pace_headroom = (allowed_used - used_percent).max(0.0);
    Some(WeeklyPace {
        window_day,
        allowed_used,
        pace_headroom,
        over_pace: used_percent >= allowed_used,
    })
}

/// Evaluation of a single [`QuotaWindow`] against policy thresholds.
#[derive(Debug, Clone, PartialEq)]
pub struct WindowEvaluation {
    /// Usable percentage before subtracting reserve.
    pub usable_percent: f64,
    /// Usable percentage after subtracting reserve, clamped to `>= 0.0`.
    pub can_use_percent: f64,
    /// Whether this window violates the policy.
    pub violated: bool,
    /// Human-readable violation reason when `violated` is true.
    pub reason: Option<String>,
}

/// Evaluates one [`QuotaWindow`] against `min_remaining_percent`, `reserve_percent`,
/// and `pacing_enabled` at `now`.
pub fn evaluate_window(
    window: &QuotaWindow,
    min_remaining_percent: f64,
    reserve_percent: f64,
    pacing_enabled: bool,
    now: DateTime<Utc>,
) -> WindowEvaluation {
    let pace = if window.name == WindowName::Weekly && pacing_enabled {
        weekly_pace(window.used_percent, &window.resets_at, now)
    } else {
        None
    };

    let usable_percent = match pace {
        Some(p) => p.pace_headroom.min(window.remaining_percent),
        None => window.remaining_percent,
    };
    let can_use_percent = (usable_percent - reserve_percent).max(0.0);

    let mut reasons = Vec::new();
    if window.provider_status == ProviderStatus::Rejected {
        reasons.push(format!(
            "{:?} window ({}) rejected by provider (remaining {:.1}%, resets {})",
            window.name, window.group, window.remaining_percent, window.resets_at
        ));
    }
    if window.remaining_percent < min_remaining_percent {
        reasons.push(format!(
            "{:?} window ({}) remaining {:.1}% < min {:.1}% (can_use {:.1}%, resets {})",
            window.name,
            window.group,
            window.remaining_percent,
            min_remaining_percent,
            can_use_percent,
            window.resets_at
        ));
    }
    if let Some(p) = pace {
        if p.pace_headroom <= 0.0 {
            reasons.push(format!(
                "weekly window ({}) over daily pace on day {}/7 (used {:.1}% >= allowed {:.1}%, can_use {:.1}%, resets {})",
                window.group,
                p.window_day,
                window.used_percent,
                p.allowed_used,
                can_use_percent,
                window.resets_at
            ));
        }
    }

    if reserve_percent > 0.0 && can_use_percent <= 0.0 {
        reasons.push(format!(
            "{:?} window ({}) usable {:.1}% <= reserve {:.1}% (resets {})",
            window.name, window.group, usable_percent, reserve_percent, window.resets_at
        ));
    }

    let violated = !reasons.is_empty();
    let reason = if reasons.is_empty() {
        None
    } else {
        Some(reasons.join("; "))
    };

    WindowEvaluation {
        usable_percent,
        can_use_percent,
        violated,
        reason,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn dt(s: &str) -> DateTime<Utc> {
        DateTime::parse_from_rfc3339(s).unwrap().with_timezone(&Utc)
    }

    #[test]
    fn weekly_pace_day_boundaries() {
        let reset = "2026-10-08T00:00:00Z";
        // 6d 12h before reset -> d = 6 -> day 1
        let p1 = weekly_pace(10.0, reset, dt("2026-10-01T12:00:00Z")).unwrap();
        assert_eq!(p1.window_day, 1);
        assert!((p1.allowed_used - 100.0 / 7.0).abs() < 1e-6);
        assert!(!p1.over_pace);

        // 0d 12h before reset -> d = 0 -> day 7
        let p7 = weekly_pace(99.0, reset, dt("2026-10-07T12:00:00Z")).unwrap();
        assert_eq!(p7.window_day, 7);
        assert!((p7.allowed_used - 100.0).abs() < 1e-6);
        assert!((p7.pace_headroom - 1.0).abs() < 1e-6);
        assert!(!p7.over_pace);

        // Over pace on day 1
        let p_over = weekly_pace(20.0, reset, dt("2026-10-01T12:00:00Z")).unwrap();
        assert_eq!(p_over.pace_headroom, 0.0);
        assert!(p_over.over_pace);
    }

    #[test]
    fn evaluate_window_pacing_and_reserve() {
        let now = dt("2026-10-01T12:00:00Z"); // day 1 of 7 -> allowed ~14.2857%
        let w = QuotaWindow {
            name: WindowName::Weekly,
            group: "account".to_string(),
            used_percent: 10.0,
            remaining_percent: 90.0,
            resets_at: "2026-10-08T00:00:00Z".to_string(),
            provider_status: ProviderStatus::Allowed,
            enforced: true,
        };
        let eval_paced = evaluate_window(&w, 5.0, 2.0, true, now);
        assert!(!eval_paced.violated);
        assert!((eval_paced.usable_percent - (100.0 / 7.0 - 10.0)).abs() < 1e-6);
        assert!((eval_paced.can_use_percent - (100.0 / 7.0 - 12.0)).abs() < 1e-6);

        let eval_unpaced = evaluate_window(&w, 5.0, 2.0, false, now);
        assert!(!eval_unpaced.violated);
        assert!((eval_unpaced.usable_percent - 90.0).abs() < 1e-6);
        assert!((eval_unpaced.can_use_percent - 88.0).abs() < 1e-6);
    }
}
