//! Generic exponential-backoff helpers shared across the agent.
//!
//! These are pure, allocation-free functions used by retry loops that poll an
//! external process (for example the cached-models refresh). They take the base
//! interval, the number of consecutive failures and a cap, and return the delay
//! to wait before the next attempt.

use std::time::Duration;

/// Pure backoff calculation with exponential backoff capped at `max_interval`.
///
/// The first attempt (zero consecutive failures) waits `base_interval`; every
/// subsequent failure doubles the delay until it reaches `max_interval`.
pub fn calculate_backoff(
    base_interval: Duration,
    consecutive_failures: u32,
    max_interval: Duration,
) -> Duration {
    if consecutive_failures == 0 {
        return base_interval;
    }
    let factor = 1u64
        .checked_shl(consecutive_failures.saturating_sub(1))
        .unwrap_or(u64::MAX);
    let backoff_secs = base_interval.as_secs().saturating_mul(factor);
    Duration::from_secs(backoff_secs).min(max_interval)
}

/// Exponential backoff capped at `max_interval` with bounded jitter.
///
/// Adds up to +20% of the computed backoff, derived from the current time, so
/// that several agents retrying the same resource do not thunder-herd. The result
/// never exceeds `max_interval`.
pub fn calculate_backoff_with_jitter(
    base_interval: Duration,
    consecutive_failures: u32,
    max_interval: Duration,
) -> Duration {
    let base = calculate_backoff(base_interval, consecutive_failures, max_interval);
    if consecutive_failures == 0 || base.is_zero() {
        return base;
    }
    let nanos = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.subsec_nanos() as u64)
        .unwrap_or(0);
    // Jitter in [0, 20%] of `base`.
    let max_jitter_ms = (base.as_millis() as u64) / 5;
    let jitter_ms = if max_jitter_ms > 0 {
        nanos % (max_jitter_ms + 1)
    } else {
        0
    };
    base.saturating_add(Duration::from_millis(jitter_ms))
        .min(max_interval)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn backoff_grows_then_caps() {
        let base = Duration::from_secs(60);
        let max = Duration::from_secs(300);
        assert_eq!(calculate_backoff(base, 0, max), Duration::from_secs(60));
        assert_eq!(calculate_backoff(base, 1, max), Duration::from_secs(60));
        assert_eq!(calculate_backoff(base, 2, max), Duration::from_secs(120));
        assert_eq!(calculate_backoff(base, 3, max), Duration::from_secs(240));
        assert_eq!(calculate_backoff(base, 4, max), Duration::from_secs(300));
        assert_eq!(calculate_backoff(base, 20, max), Duration::from_secs(300));
        assert_eq!(calculate_backoff(base, 100, max), Duration::from_secs(300));
    }

    #[test]
    fn jitter_stays_within_cap() {
        let base = Duration::from_secs(60);
        let max = Duration::from_secs(300);
        for failures in 0..=6 {
            let v = calculate_backoff_with_jitter(base, failures, max);
            assert!(v <= max);
        }
    }
}
