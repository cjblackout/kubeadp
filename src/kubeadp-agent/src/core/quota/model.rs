//! Normalised quota model shared across all engines and enforcement.

use serde::{Deserialize, Serialize};

/// Origin of a [`QuotaSnapshot`].
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum QuotaSource {
    Native,
    Ledger,
    None,
}

/// How the snapshot was obtained.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum QuotaVia {
    Probe,
    Passive,
    Ledger,
}

/// Standardised quota window name.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum WindowName {
    FiveHour,
    Weekly,
    WeeklyOpus,
    WeeklySonnet,
    WeeklyOauthApps,
    ExtraUsage,
    RequestsPerMinute,
    TokensPerMinute,
    Budget,
}

fn default_enforced() -> bool {
    true
}

/// Provider-reported status for a window.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum ProviderStatus {
    Allowed,
    Rejected,
    Unknown,
}

/// One normalised usage window inside a [`QuotaSnapshot`].
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct QuotaWindow {
    pub name: WindowName,
    pub group: String,
    pub used_percent: f64,
    pub remaining_percent: f64,
    pub resets_at: String,
    pub provider_status: ProviderStatus,
    #[serde(default = "default_enforced")]
    pub enforced: bool,
}

/// Normalised quota snapshot for an `(engine, account_key)` pair.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct QuotaSnapshot {
    pub engine: String,
    pub account_key: String,
    pub source: QuotaSource,
    pub via: QuotaVia,
    pub fetched_at: String,
    pub windows: Vec<QuotaWindow>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub provider: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub note: Option<String>,
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn snapshot_serde_snake_case_round_trip() {
        let snap = QuotaSnapshot {
            engine: "claude-code".to_string(),
            account_key: "default".to_string(),
            source: QuotaSource::Native,
            via: QuotaVia::Passive,
            fetched_at: "2026-10-01T12:00:00Z".to_string(),
            windows: vec![
                QuotaWindow {
                    name: WindowName::FiveHour,
                    group: "account".to_string(),
                    used_percent: 22.0,
                    remaining_percent: 78.0,
                    resets_at: "2026-10-01T17:00:00Z".to_string(),
                    provider_status: ProviderStatus::Allowed,
                    enforced: true,
                },
                QuotaWindow {
                    name: WindowName::Weekly,
                    group: "account".to_string(),
                    used_percent: 100.0,
                    remaining_percent: 0.0,
                    resets_at: "2026-10-07T00:00:00Z".to_string(),
                    provider_status: ProviderStatus::Rejected,
                    enforced: true,
                },
            ],
            provider: None,
            note: None,
        };
        let v = serde_json::to_value(&snap).unwrap();
        assert_eq!(v["source"], "native");
        assert_eq!(v["via"], "passive");
        assert_eq!(v["windows"][0]["name"], "five_hour");
        assert_eq!(v["windows"][0]["provider_status"], "allowed");
        assert_eq!(v["windows"][1]["name"], "weekly");
        assert_eq!(v["windows"][1]["provider_status"], "rejected");

        let back: QuotaSnapshot = serde_json::from_value(v).unwrap();
        assert_eq!(back, snap);
    }
}
