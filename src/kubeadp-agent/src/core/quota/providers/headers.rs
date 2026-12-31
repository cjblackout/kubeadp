//! HTTP response header and key-endpoint parsers for opencode providers.

use axum::http::HeaderMap;
use chrono::{DateTime, Duration, SecondsFormat, Utc};
use serde::{Deserialize, Serialize};

use crate::core::quota::model::{ProviderStatus, QuotaWindow, WindowName};

/// Upstream provider kind for an opencode provider entry.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum ProviderKind {
    Anthropic,
    OpenAiCompatible,
    LiteLlm,
    OpenRouter,
}

/// Normalised observation extracted from an upstream response's headers or key endpoint.
///
/// Never stores bodies or secrets; only numbers, timestamps, and model group.
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct ProviderObservation {
    pub kind: ProviderKind,
    pub windows: Vec<QuotaWindow>,
    pub model_group: Option<String>,
    pub note: Option<String>,
    pub spend: Option<f64>,
    pub max_budget: Option<f64>,
    pub response_cost: Option<f64>,
}

/// Detects the provider kind from npm package name, base URL host, and/or response headers.
pub fn detect_provider_kind(
    npm_pkg: Option<&str>,
    base_url: Option<&str>,
    headers: Option<&HeaderMap>,
) -> ProviderKind {
    if let Some(h) = headers {
        if h.keys().any(|k| k.as_str().starts_with("x-litellm-")) {
            return ProviderKind::LiteLlm;
        }
        if h.keys()
            .any(|k| k.as_str().starts_with("anthropic-ratelimit-"))
        {
            return ProviderKind::Anthropic;
        }
    }
    if let Some(pkg) = npm_pkg {
        let p = pkg.to_ascii_lowercase();
        if p.contains("anthropic") {
            return ProviderKind::Anthropic;
        }
        if p.contains("openrouter") {
            return ProviderKind::OpenRouter;
        }
    }
    if let Some(url) = base_url {
        let u = url.to_ascii_lowercase();
        if u.contains("anthropic.com") {
            return ProviderKind::Anthropic;
        }
        if u.contains("openrouter.ai") {
            return ProviderKind::OpenRouter;
        }
        if u.contains("litellm") {
            return ProviderKind::LiteLlm;
        }
    }
    ProviderKind::OpenAiCompatible
}

/// Parses a duration string (e.g. `"1s"`, `"6m0s"`, `"60"`) into whole seconds.
pub fn parse_duration_secs(s: &str) -> Option<i64> {
    let trimmed = s.trim();
    if trimmed.is_empty() {
        return None;
    }
    if let Ok(secs) = trimmed.parse::<i64>() {
        return Some(secs.max(0));
    }
    if let Ok(d) = humantime::parse_duration(trimmed) {
        return Some(d.as_secs() as i64);
    }
    None
}

fn header_str<'a>(headers: &'a HeaderMap, name: &str) -> Option<&'a str> {
    headers
        .get(name)
        .and_then(|v| v.to_str().ok())
        .map(str::trim)
}

fn header_f64(headers: &HeaderMap, name: &str) -> Option<f64> {
    header_str(headers, name).and_then(|s| s.parse::<f64>().ok())
}

fn round_pct(v: f64) -> f64 {
    (v.clamp(0.0, 100.0) * 100.0).round() / 100.0
}

fn format_reset_from_header(val: Option<&str>, now: DateTime<Utc>) -> String {
    let Some(raw) = val else {
        return String::new();
    };
    if let Ok(epoch) = raw.parse::<i64>() {
        if let Some(dt) = DateTime::<Utc>::from_timestamp(epoch, 0) {
            return dt.to_rfc3339_opts(SecondsFormat::Secs, true);
        }
    }
    if let Ok(dt) = DateTime::parse_from_rfc3339(raw) {
        return dt
            .with_timezone(&Utc)
            .to_rfc3339_opts(SecondsFormat::Secs, true);
    }
    if let Some(secs) = parse_duration_secs(raw) {
        return (now + Duration::seconds(secs)).to_rfc3339_opts(SecondsFormat::Secs, true);
    }
    String::new()
}

fn parse_status(val: Option<&str>) -> ProviderStatus {
    match val.map(|s| s.to_ascii_lowercase()).as_deref() {
        Some("allowed") | Some("ok") => ProviderStatus::Allowed,
        Some("rejected") | Some("rate_limited") | Some("throttled") => ProviderStatus::Rejected,
        _ => ProviderStatus::Unknown,
    }
}

fn window_from_limit_remaining(
    name: WindowName,
    group: &str,
    limit: f64,
    remaining: f64,
    resets_at: String,
    enforced: bool,
) -> Option<QuotaWindow> {
    if limit <= 0.0 {
        return None;
    }
    let rem_pct = round_pct((remaining / limit) * 100.0);
    let used_pct = round_pct(100.0 - rem_pct);
    let provider_status = if remaining <= 0.0 {
        ProviderStatus::Rejected
    } else {
        ProviderStatus::Allowed
    };
    Some(QuotaWindow {
        name,
        group: group.to_string(),
        used_percent: used_pct,
        remaining_percent: rem_pct,
        resets_at,
        provider_status,
        enforced,
    })
}

fn parse_openai_ratelimit_windows(headers: &HeaderMap, now: DateTime<Utc>) -> Vec<QuotaWindow> {
    let mut windows = Vec::new();
    let retry_after = header_str(headers, "retry-after");

    if let (Some(lim), Some(rem)) = (
        header_f64(headers, "x-ratelimit-limit-requests"),
        header_f64(headers, "x-ratelimit-remaining-requests"),
    ) {
        let reset = format_reset_from_header(
            header_str(headers, "x-ratelimit-reset-requests").or(retry_after),
            now,
        );
        if let Some(w) = window_from_limit_remaining(
            WindowName::RequestsPerMinute,
            "requests",
            lim,
            rem,
            reset,
            false,
        ) {
            windows.push(w);
        }
    }

    if let (Some(lim), Some(rem)) = (
        header_f64(headers, "x-ratelimit-limit-tokens"),
        header_f64(headers, "x-ratelimit-remaining-tokens"),
    ) {
        let reset = format_reset_from_header(
            header_str(headers, "x-ratelimit-reset-tokens").or(retry_after),
            now,
        );
        if let Some(w) = window_from_limit_remaining(
            WindowName::TokensPerMinute,
            "tokens",
            lim,
            rem,
            reset,
            false,
        ) {
            windows.push(w);
        }
    }

    windows
}

fn parse_anthropic_headers(headers: &HeaderMap, now: DateTime<Utc>) -> Option<ProviderObservation> {
    let mut windows = Vec::new();
    let unified_status = parse_status(header_str(headers, "anthropic-ratelimit-unified-status"));

    if let Some(util) = header_f64(headers, "anthropic-ratelimit-unified-5h-utilization") {
        let used = round_pct(util * 100.0);
        let rem = round_pct(100.0 - used);
        let resets_at = format_reset_from_header(
            header_str(headers, "anthropic-ratelimit-unified-5h-reset"),
            now,
        );
        let status = if unified_status != ProviderStatus::Unknown {
            unified_status
        } else if rem <= 0.0 {
            ProviderStatus::Rejected
        } else {
            ProviderStatus::Allowed
        };
        windows.push(QuotaWindow {
            name: WindowName::FiveHour,
            group: "account".to_string(),
            used_percent: used,
            remaining_percent: rem,
            resets_at,
            provider_status: status,
            enforced: true,
        });
    }

    if let Some(util) = header_f64(headers, "anthropic-ratelimit-unified-7d-utilization") {
        let used = round_pct(util * 100.0);
        let rem = round_pct(100.0 - used);
        let resets_at = format_reset_from_header(
            header_str(headers, "anthropic-ratelimit-unified-7d-reset"),
            now,
        );
        let status = if unified_status != ProviderStatus::Unknown {
            unified_status
        } else if rem <= 0.0 {
            ProviderStatus::Rejected
        } else {
            ProviderStatus::Allowed
        };
        windows.push(QuotaWindow {
            name: WindowName::Weekly,
            group: "account".to_string(),
            used_percent: used,
            remaining_percent: rem,
            resets_at,
            provider_status: status,
            enforced: true,
        });
    }

    if let (Some(lim), Some(rem)) = (
        header_f64(headers, "anthropic-ratelimit-requests-limit"),
        header_f64(headers, "anthropic-ratelimit-requests-remaining"),
    ) {
        let reset = format_reset_from_header(
            header_str(headers, "anthropic-ratelimit-requests-reset"),
            now,
        );
        if let Some(w) = window_from_limit_remaining(
            WindowName::RequestsPerMinute,
            "requests",
            lim,
            rem,
            reset,
            false,
        ) {
            windows.push(w);
        }
    }

    if let (Some(lim), Some(rem)) = (
        header_f64(headers, "anthropic-ratelimit-tokens-limit"),
        header_f64(headers, "anthropic-ratelimit-tokens-remaining"),
    ) {
        let reset =
            format_reset_from_header(header_str(headers, "anthropic-ratelimit-tokens-reset"), now);
        if let Some(w) = window_from_limit_remaining(
            WindowName::TokensPerMinute,
            "tokens",
            lim,
            rem,
            reset,
            false,
        ) {
            windows.push(w);
        }
    }

    if windows.is_empty() {
        return None;
    }

    Some(ProviderObservation {
        kind: ProviderKind::Anthropic,
        windows,
        model_group: None,
        note: None,
        spend: None,
        max_budget: None,
        response_cost: None,
    })
}

fn parse_litellm_headers(headers: &HeaderMap, now: DateTime<Utc>) -> Option<ProviderObservation> {
    let spend = header_f64(headers, "x-litellm-key-spend");
    let max_budget = header_f64(headers, "x-litellm-key-max-budget");
    let response_cost = header_f64(headers, "x-litellm-response-cost");
    let model_group = header_str(headers, "x-litellm-model-group").map(str::to_string);

    let mut windows = parse_openai_ratelimit_windows(headers, now);
    let mut note = None;

    if let Some(sp) = spend {
        if let Some(max_b) = max_budget.filter(|&m| m > 0.0) {
            let used = round_pct((sp / max_b) * 100.0);
            let rem = round_pct(100.0 - used);
            windows.push(QuotaWindow {
                name: WindowName::Budget,
                group: "budget".to_string(),
                used_percent: used,
                remaining_percent: rem,
                resets_at: String::new(),
                provider_status: if rem <= 0.0 {
                    ProviderStatus::Rejected
                } else {
                    ProviderStatus::Allowed
                },
                enforced: false,
            });
        } else {
            note = Some("no upstream limit reported".to_string());
        }
    }

    if windows.is_empty() && spend.is_none() && response_cost.is_none() && model_group.is_none() {
        return None;
    }

    Some(ProviderObservation {
        kind: ProviderKind::LiteLlm,
        windows,
        model_group,
        note,
        spend,
        max_budget,
        response_cost,
    })
}

/// Parses HTTP response headers for the given [`ProviderKind`].
pub fn parse_headers(
    kind: ProviderKind,
    headers: &HeaderMap,
    now: DateTime<Utc>,
) -> Option<ProviderObservation> {
    let effective_kind = if headers.keys().any(|k| k.as_str().starts_with("x-litellm-")) {
        ProviderKind::LiteLlm
    } else {
        kind
    };

    match effective_kind {
        ProviderKind::Anthropic => parse_anthropic_headers(headers, now),
        ProviderKind::LiteLlm => parse_litellm_headers(headers, now),
        ProviderKind::OpenAiCompatible | ProviderKind::OpenRouter => {
            let windows = parse_openai_ratelimit_windows(headers, now);
            if windows.is_empty() {
                return None;
            }
            Some(ProviderObservation {
                kind: effective_kind,
                windows,
                model_group: None,
                note: None,
                spend: None,
                max_budget: None,
                response_cost: None,
            })
        }
    }
}

/// Parses OpenRouter's `GET /api/v1/key` JSON response into a [`ProviderObservation`].
pub fn parse_openrouter_key_json(val: &serde_json::Value) -> Option<ProviderObservation> {
    let data = val.get("data")?;
    let limit = data.get("limit").and_then(|v| v.as_f64());
    let usage = data.get("usage").and_then(|v| v.as_f64());
    let limit_remaining = data.get("limit_remaining").and_then(|v| v.as_f64());

    let mut windows = Vec::new();
    let mut note = None;

    if let Some(lim) = limit.filter(|&l| l > 0.0) {
        let used_val = usage.unwrap_or_else(|| (lim - limit_remaining.unwrap_or(lim)).max(0.0));
        let used = round_pct((used_val / lim) * 100.0);
        let rem = round_pct(100.0 - used);
        windows.push(QuotaWindow {
            name: WindowName::Budget,
            group: "budget".to_string(),
            used_percent: used,
            remaining_percent: rem,
            resets_at: String::new(),
            provider_status: if rem <= 0.0 {
                ProviderStatus::Rejected
            } else {
                ProviderStatus::Allowed
            },
            enforced: false,
        });
    } else if usage.is_some() {
        note = Some("no upstream limit reported".to_string());
    }

    if windows.is_empty() && note.is_none() {
        return None;
    }

    Some(ProviderObservation {
        kind: ProviderKind::OpenRouter,
        windows,
        model_group: None,
        note,
        spend: usage,
        max_budget: limit,
        response_cost: None,
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use axum::http::HeaderValue;

    fn dt(s: &str) -> DateTime<Utc> {
        DateTime::parse_from_rfc3339(s).unwrap().with_timezone(&Utc)
    }

    #[test]
    fn duration_parsing_handles_seconds_and_humantime() {
        assert_eq!(parse_duration_secs("1s"), Some(1));
        assert_eq!(parse_duration_secs("6m0s"), Some(360));
        assert_eq!(parse_duration_secs("60"), Some(60));
        assert_eq!(parse_duration_secs(""), None);
    }

    #[test]
    fn parse_litellm_spend_only_headers() {
        let now = dt("2026-10-01T12:00:00Z");
        let mut h = HeaderMap::new();
        h.insert("x-litellm-key-spend", HeaderValue::from_static("1.2345"));
        h.insert(
            "x-litellm-response-cost",
            HeaderValue::from_static("0.00003"),
        );
        h.insert(
            "x-litellm-model-group",
            HeaderValue::from_static("qwen3-coder"),
        );

        let kind =
            detect_provider_kind(None, Some("https://chat.litellm.example.com/v1"), Some(&h));
        assert_eq!(kind, ProviderKind::LiteLlm);

        let obs = parse_headers(kind, &h, now).expect("observation");
        assert_eq!(obs.kind, ProviderKind::LiteLlm);
        assert_eq!(obs.spend, Some(1.2345));
        assert_eq!(obs.max_budget, None);
        assert_eq!(obs.model_group.as_deref(), Some("qwen3-coder"));
        assert_eq!(obs.note.as_deref(), Some("no upstream limit reported"));
        assert!(obs.windows.is_empty());
    }

    #[test]
    fn parse_anthropic_unified_five_hour_and_weekly() {
        let now = dt("2026-10-01T12:00:00Z");
        let mut h = HeaderMap::new();
        h.insert(
            "anthropic-ratelimit-unified-5h-utilization",
            HeaderValue::from_static("0.22"),
        );
        h.insert(
            "anthropic-ratelimit-unified-5h-reset",
            HeaderValue::from_static("1790874000"),
        );
        h.insert(
            "anthropic-ratelimit-unified-status",
            HeaderValue::from_static("allowed"),
        );

        let obs = parse_headers(ProviderKind::Anthropic, &h, now).expect("observation");
        assert_eq!(obs.windows.len(), 1);
        let w = &obs.windows[0];
        assert_eq!(w.name, WindowName::FiveHour);
        assert_eq!(w.used_percent, 22.0);
        assert_eq!(w.remaining_percent, 78.0);
        assert!(w.enforced);
        assert_eq!(w.provider_status, ProviderStatus::Allowed);
    }

    #[test]
    fn parse_openai_ratelimit_headers_with_durations() {
        let now = dt("2026-10-01T12:00:00Z");
        let mut h = HeaderMap::new();
        h.insert(
            "x-ratelimit-limit-requests",
            HeaderValue::from_static("100"),
        );
        h.insert(
            "x-ratelimit-remaining-requests",
            HeaderValue::from_static("75"),
        );
        h.insert(
            "x-ratelimit-reset-requests",
            HeaderValue::from_static("6m0s"),
        );
        h.insert(
            "x-ratelimit-limit-tokens",
            HeaderValue::from_static("10000"),
        );
        h.insert(
            "x-ratelimit-remaining-tokens",
            HeaderValue::from_static("8000"),
        );
        h.insert("x-ratelimit-reset-tokens", HeaderValue::from_static("1s"));

        let obs = parse_headers(ProviderKind::OpenAiCompatible, &h, now).expect("observation");
        assert_eq!(obs.windows.len(), 2);
        assert_eq!(obs.windows[0].name, WindowName::RequestsPerMinute);
        assert!(!obs.windows[0].enforced);
        assert_eq!(obs.windows[0].used_percent, 25.0);
        assert_eq!(obs.windows[0].remaining_percent, 75.0);
        assert_eq!(obs.windows[1].name, WindowName::TokensPerMinute);
        assert!(!obs.windows[1].enforced);
    }

    #[test]
    fn parse_openrouter_key_json_with_and_without_limit() {
        let with_lim = serde_json::json!({
            "data": { "limit": 10.0, "usage": 2.5, "limit_remaining": 7.5 }
        });
        let obs = parse_openrouter_key_json(&with_lim).unwrap();
        assert_eq!(obs.windows.len(), 1);
        assert_eq!(obs.windows[0].name, WindowName::Budget);
        assert_eq!(obs.windows[0].used_percent, 25.0);
        assert!(!obs.windows[0].enforced);

        let no_lim = serde_json::json!({
            "data": { "limit": null, "usage": 1.25 }
        });
        let obs2 = parse_openrouter_key_json(&no_lim).unwrap();
        assert_eq!(obs2.note.as_deref(), Some("no upstream limit reported"));
    }
}
