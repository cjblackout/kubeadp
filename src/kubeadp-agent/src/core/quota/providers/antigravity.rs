//! antigravity quota provider: maps `antigravity -p "/usage"` buckets into normalised snapshots.

use std::collections::BTreeMap;

use anyhow::Result;
use chrono::{DateTime, SecondsFormat, Utc};

use crate::core::commands::quota::{fetch_quota, QuotaBucket, ANTIGRAVITY_TIMEOUT};
use crate::core::config::Config;
use crate::core::quota::model::{
    ProviderStatus, QuotaSnapshot, QuotaSource, QuotaVia, QuotaWindow, WindowName,
};

/// Maps antigravity [`QuotaBucket`]s into normalised [`QuotaSnapshot`]s, one snapshot per group.
pub fn buckets_to_snapshots(
    buckets: &[QuotaBucket],
    fetched_at: DateTime<Utc>,
    account_key: &str,
) -> Vec<QuotaSnapshot> {
    let fetched_at_str = fetched_at.to_rfc3339_opts(SecondsFormat::Secs, true);
    let mut by_group: BTreeMap<String, Vec<QuotaWindow>> = BTreeMap::new();

    for b in buckets {
        let name = if b.limit.to_ascii_lowercase().contains("weekly") {
            WindowName::Weekly
        } else {
            WindowName::FiveHour
        };
        let remaining = b.remaining_percent as f64;
        let used = (100u8.saturating_sub(b.remaining_percent)) as f64;
        let provider_status = if b.remaining_percent == 0 {
            ProviderStatus::Rejected
        } else {
            ProviderStatus::Allowed
        };
        by_group
            .entry(b.group.clone())
            .or_default()
            .push(QuotaWindow {
                name,
                group: b.group.clone(),
                used_percent: used,
                remaining_percent: remaining,
                resets_at: b.resets_at.clone(),
                provider_status,
                enforced: true,
            });
    }

    by_group
        .into_iter()
        .map(|(group, windows)| QuotaSnapshot {
            engine: "antigravity".to_string(),
            account_key: format!("{account_key}:{group}"),
            source: QuotaSource::Native,
            via: QuotaVia::Probe,
            fetched_at: fetched_at_str.clone(),
            windows,
            provider: None,
            note: None,
        })
        .collect()
}

/// Refreshes antigravity quota by running `antigravity -p "/usage"`.
pub fn refresh_antigravity(config: &Config, account_key: &str) -> Result<Vec<QuotaSnapshot>> {
    let (fetched_at, buckets) = fetch_quota(config, ANTIGRAVITY_TIMEOUT)?;
    Ok(buckets_to_snapshots(&buckets, fetched_at, account_key))
}

/// Maps an antigravity model name to its quota group name using the group names
/// present in `snapshots`.
///
/// Fallback heuristic (since `models.rs` does not carry quota group metadata):
/// - If `model` contains `"claude"` or `"gpt"` (case-insensitive), prefer a
///   group whose name contains `"claude"` or `"gpt"`.
/// - If `model` contains `"gemini"` (case-insensitive), prefer a group whose
///   name contains `"gemini"`.
/// - Otherwise, return `None` (caller evaluates all antigravity groups).
pub fn model_to_group<'a>(model: Option<&str>, snapshots: &'a [QuotaSnapshot]) -> Option<&'a str> {
    let model_lower = model?.to_ascii_lowercase();
    let groups: Vec<&str> = snapshots
        .iter()
        .flat_map(|s| s.windows.iter().map(|w| w.group.as_str()))
        .collect();

    if model_lower.contains("claude") || model_lower.contains("gpt") {
        return groups.into_iter().find(|g| {
            let gl = g.to_ascii_lowercase();
            gl.contains("claude") || gl.contains("gpt")
        });
    }
    if model_lower.contains("gemini") {
        return groups
            .into_iter()
            .find(|g| g.to_ascii_lowercase().contains("gemini"));
    }
    None
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::commands::quota::parse_usage;

    const SAMPLE_USAGE: &str = "Gemini Models\tWeekly Limit Remaining\t5%\t2026-09-30T17:45:53Z\nGemini Models\tFive Hour Limit Remaining\t100%\t2026-09-30T21:31:52Z\nClaude and GPT models\tWeekly Limit Remaining\t100%\t2026-10-07T16:52:58Z\nClaude and GPT models\tFive Hour Limit Remaining\t100%\t2026-09-30T21:52:58Z\n";

    #[test]
    fn sample_usage_maps_to_one_snapshot_per_group() {
        let buckets = parse_usage(SAMPLE_USAGE);
        let fetched_at = DateTime::parse_from_rfc3339("2026-09-30T16:00:00Z")
            .unwrap()
            .with_timezone(&Utc);
        let snaps = buckets_to_snapshots(&buckets, fetched_at, "default");
        assert_eq!(snaps.len(), 2);
        assert_eq!(snaps[0].engine, "antigravity");
        assert_eq!(snaps[0].source, QuotaSource::Native);
        assert_eq!(snaps[0].via, QuotaVia::Probe);
        assert_eq!(snaps[0].windows.len(), 2);
        assert_eq!(
            model_to_group(Some("claude-sonnet-4"), &snaps),
            Some("Claude and GPT models")
        );
        assert_eq!(
            model_to_group(Some("gemini-2.5-pro"), &snaps),
            Some("Gemini Models")
        );
    }
}
