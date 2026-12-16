//! Claude quota provider: OAuth usage endpoint, passive `rate_limit_event` parsing, and one-turn probe.

use std::io::{BufRead, BufReader};
use std::process::{Command, Stdio};
use std::time::{Duration, Instant};

use anyhow::{Context, Result};
use chrono::{DateTime, SecondsFormat, TimeZone, Utc};
use serde_json::Value;

use crate::core::config::Config;
use crate::core::quota::model::{
    ProviderStatus, QuotaSnapshot, QuotaSource, QuotaVia, QuotaWindow, WindowName,
};
use crate::engine::claude_code::{
    claude_credentials_state, ClaudeCredentialsState, ClaudeOAuthState,
};

const PROBE_TIMEOUT: Duration = Duration::from_secs(45);
#[cfg(feature = "cli")]
const OAUTH_USAGE_URL: &str = "https://api.anthropic.com/api/oauth/usage";
#[cfg(feature = "cli")]
const OAUTH_USAGE_TIMEOUT: Duration = Duration::from_secs(15);

fn parse_status(s: Option<&str>) -> ProviderStatus {
    match s.map(|v| v.to_ascii_lowercase()).as_deref() {
        Some("allowed") => ProviderStatus::Allowed,
        Some("rejected") => ProviderStatus::Rejected,
        _ => ProviderStatus::Unknown,
    }
}

fn epoch_to_rfc3339(epoch: Option<i64>) -> String {
    match epoch.and_then(|e| Utc.timestamp_opt(e, 0).single()) {
        Some(dt) => dt.to_rfc3339_opts(SecondsFormat::Secs, true),
        None => String::new(),
    }
}

fn normalize_rfc3339(s: Option<&str>) -> String {
    let Some(raw) = s.map(str::trim).filter(|v| !v.is_empty()) else {
        return String::new();
    };
    match DateTime::parse_from_rfc3339(raw) {
        Ok(dt) => dt
            .with_timezone(&Utc)
            .to_rfc3339_opts(SecondsFormat::Secs, true),
        Err(_) => raw.to_string(),
    }
}

fn round_pct(v: f64) -> f64 {
    (v * 100.0).round() / 100.0
}

fn build_window(name: WindowName, obj: &Value) -> Option<QuotaWindow> {
    let util = obj.get("utilization").and_then(Value::as_f64)?;
    let used = round_pct((util * 100.0).clamp(0.0, 100.0));
    let remaining = round_pct((100.0 - used).clamp(0.0, 100.0));
    let resets_at = epoch_to_rfc3339(obj.get("resetsAt").and_then(Value::as_i64));
    let provider_status = parse_status(obj.get("status").and_then(Value::as_str));
    Some(QuotaWindow {
        name,
        group: "account".to_string(),
        used_percent: used,
        remaining_percent: remaining,
        resets_at,
        provider_status,
        enforced: name != WindowName::ExtraUsage,
    })
}

fn build_oauth_window(name: WindowName, obj: &Value) -> Option<QuotaWindow> {
    let map = obj.as_object()?;
    let util = map.get("utilization").and_then(Value::as_f64)?;
    let used = round_pct(util.clamp(0.0, 100.0));
    let remaining = round_pct((100.0 - used).clamp(0.0, 100.0));
    let resets_at = normalize_rfc3339(map.get("resets_at").and_then(Value::as_str));
    let provider_status = if used >= 100.0 {
        ProviderStatus::Rejected
    } else {
        ProviderStatus::Allowed
    };
    Some(QuotaWindow {
        name,
        group: "account".to_string(),
        used_percent: used,
        remaining_percent: remaining,
        resets_at,
        provider_status,
        enforced: name != WindowName::ExtraUsage,
    })
}

fn build_extra_usage_window(obj: &Value) -> Option<QuotaWindow> {
    let map = obj.as_object()?;
    if !map
        .get("is_enabled")
        .and_then(Value::as_bool)
        .unwrap_or(false)
    {
        return None;
    }
    let util = map.get("utilization").and_then(Value::as_f64).or_else(|| {
        let used = map.get("used_credits").and_then(Value::as_f64)?;
        let limit = map.get("monthly_limit").and_then(Value::as_f64)?;
        if limit > 0.0 {
            Some((used / limit) * 100.0)
        } else {
            None
        }
    })?;
    let used = round_pct(util.clamp(0.0, 100.0));
    let remaining = round_pct((100.0 - used).clamp(0.0, 100.0));
    let resets_at = normalize_rfc3339(map.get("resets_at").and_then(Value::as_str));
    let provider_status = if used >= 100.0 {
        ProviderStatus::Rejected
    } else {
        ProviderStatus::Allowed
    };
    Some(QuotaWindow {
        name: WindowName::ExtraUsage,
        group: "account".to_string(),
        used_percent: used,
        remaining_percent: remaining,
        resets_at,
        provider_status,
        enforced: false,
    })
}

const UNIFIED_WINDOW_KEYS: &[(&str, WindowName)] = &[
    ("five_hour", WindowName::FiveHour),
    ("seven_day", WindowName::Weekly),
    ("seven_day_opus", WindowName::WeeklyOpus),
    ("seven_day_sonnet", WindowName::WeeklySonnet),
    ("seven_day_oauth_apps", WindowName::WeeklyOauthApps),
    ("extra_usage", WindowName::ExtraUsage),
];

/// Parses the JSON body of `GET /api/oauth/usage` into a normalised [`QuotaSnapshot`].
pub fn parse_oauth_usage_json(
    body: &str,
    account_key: &str,
    now: DateTime<Utc>,
) -> Option<QuotaSnapshot> {
    let val: Value = serde_json::from_str(body).ok()?;
    let obj = val.as_object()?;
    let mut windows = Vec::new();

    for &(key, name) in &[
        ("five_hour", WindowName::FiveHour),
        ("seven_day", WindowName::Weekly),
        ("seven_day_opus", WindowName::WeeklyOpus),
        ("seven_day_sonnet", WindowName::WeeklySonnet),
        ("seven_day_oauth_apps", WindowName::WeeklyOauthApps),
    ] {
        if let Some(entry) = obj.get(key) {
            if let Some(w) = build_oauth_window(name, entry) {
                windows.push(w);
            }
        }
    }

    if let Some(extra) = obj.get("extra_usage") {
        if let Some(w) = build_extra_usage_window(extra) {
            windows.push(w);
        }
    }

    if windows.is_empty() {
        return None;
    }

    Some(QuotaSnapshot {
        engine: "claude-code".to_string(),
        account_key: account_key.to_string(),
        source: QuotaSource::Native,
        via: QuotaVia::Probe,
        fetched_at: now.to_rfc3339_opts(SecondsFormat::Secs, true),
        windows,
        provider: None,
        note: None,
    })
}

fn has_weekly_window(windows: &[QuotaWindow]) -> bool {
    windows.iter().any(|w| {
        matches!(
            w.name,
            WindowName::Weekly
                | WindowName::WeeklyOpus
                | WindowName::WeeklySonnet
                | WindowName::WeeklyOauthApps
        )
    })
}

/// Builds a human-readable explanation for why the OAuth usage endpoint was not
/// used or did not succeed.
pub(crate) fn oauth_unavailable_reason(
    creds: &ClaudeCredentialsState,
    fetch_err: Option<&str>,
) -> String {
    if let Some(err) = fetch_err {
        return err.to_string();
    }
    match &creds.oauth {
        ClaudeOAuthState::Valid(_) => "usage endpoint did not return quota windows".to_string(),
        ClaudeOAuthState::Expired => {
            "OAuth credentials expired (re-authenticate with OAuth for weekly windows)".to_string()
        }
        ClaudeOAuthState::Missing => {
            if creds.has_api_key() {
                "no OAuth credentials (API-key authentication has no usage windows)".to_string()
            } else {
                "no OAuth credentials in ~/.claude/.credentials.json".to_string()
            }
        }
    }
}

/// Attaches a clear status note to a CLI-probe snapshot explaining the source
/// and why weekly windows are missing (when applicable).
pub(crate) fn annotate_cli_probe_snapshot(snap: &mut QuotaSnapshot, oauth_reason: &str) {
    if !has_weekly_window(&snap.windows) {
        snap.note = Some(format!(
            "Showing 5-hour limit only (source=cli_probe): weekly windows unavailable — {oauth_reason}"
        ));
    } else {
        snap.note = Some(format!(
            "source=cli_probe (OAuth usage unavailable: {oauth_reason})"
        ));
    }
}

#[cfg(feature = "cli")]
fn fetch_oauth_usage(token: &str, account_key: &str) -> Result<QuotaSnapshot, String> {
    let agent = ureq::AgentBuilder::new()
        .timeout(OAUTH_USAGE_TIMEOUT)
        .build();
    let resp = match agent
        .get(OAUTH_USAGE_URL)
        .set("Authorization", &format!("Bearer {token}"))
        .set("anthropic-beta", "oauth-2025-04-20")
        .set("Accept", "application/json")
        .call()
    {
        Ok(r) => r,
        Err(ureq::Error::Status(code, _)) => {
            return Err(format!("usage endpoint returned {code}"));
        }
        Err(ureq::Error::Transport(t)) => {
            let msg = t.to_string();
            if msg.to_ascii_lowercase().contains("timed out")
                || msg.to_ascii_lowercase().contains("timeout")
            {
                return Err("usage endpoint returned timeout".to_string());
            }
            return Err(format!("usage endpoint failed: {msg}"));
        }
    };
    let body = resp
        .into_string()
        .map_err(|e| format!("failed to read usage endpoint body: {e}"))?;
    let mut snap = parse_oauth_usage_json(&body, account_key, Utc::now())
        .ok_or_else(|| "usage endpoint returned no quota windows".to_string())?;
    if !has_weekly_window(&snap.windows) {
        snap.note = Some(
            "Showing 5-hour limit only (source=oauth_usage): provider returned no weekly windows"
                .to_string(),
        );
    }
    Ok(snap)
}

#[cfg(not(feature = "cli"))]
fn fetch_oauth_usage(_token: &str, _account_key: &str) -> Result<QuotaSnapshot, String> {
    Err("oauth usage fetch requires the cli feature".to_string())
}

/// Parses one claude `stream-json` line for a `rate_limit_event` and returns
/// a normalised [`QuotaSnapshot`].
pub fn parse_rate_limit_event_line(
    line: &str,
    account_key: &str,
    via: QuotaVia,
    now: DateTime<Utc>,
) -> Option<QuotaSnapshot> {
    let trimmed = line.trim();
    if trimmed.is_empty() || !trimmed.starts_with('{') {
        return None;
    }
    let val: Value = serde_json::from_str(trimmed).ok()?;
    if val.get("type").and_then(Value::as_str) != Some("rate_limit_event") {
        return None;
    }
    let info = val.get("rate_limit_info")?;
    let mut windows = Vec::new();

    if let Some(unified) = info.get("unifiedWindows").and_then(Value::as_object) {
        for &(key, name) in UNIFIED_WINDOW_KEYS {
            if let Some(entry) = unified.get(key) {
                if let Some(w) = build_window(name, entry) {
                    windows.push(w);
                }
            }
        }
    }

    if windows.is_empty() {
        let name = match info.get("rateLimitType").and_then(Value::as_str) {
            Some("seven_day") | Some("weekly") => WindowName::Weekly,
            Some("seven_day_opus") => WindowName::WeeklyOpus,
            Some("seven_day_sonnet") => WindowName::WeeklySonnet,
            Some("seven_day_oauth_apps") => WindowName::WeeklyOauthApps,
            Some("extra_usage") => WindowName::ExtraUsage,
            _ => WindowName::FiveHour,
        };
        let status = parse_status(info.get("status").and_then(Value::as_str));
        let resets_at = epoch_to_rfc3339(info.get("resetsAt").and_then(Value::as_i64));
        let (used, remaining) = if let Some(util) = info.get("utilization").and_then(Value::as_f64)
        {
            let u = round_pct((util * 100.0).clamp(0.0, 100.0));
            (u, round_pct((100.0 - u).clamp(0.0, 100.0)))
        } else if status == ProviderStatus::Rejected {
            (100.0, 0.0)
        } else {
            (0.0, 100.0)
        };
        windows.push(QuotaWindow {
            name,
            group: "account".to_string(),
            used_percent: used,
            remaining_percent: remaining,
            resets_at,
            provider_status: status,
            enforced: name != WindowName::ExtraUsage,
        });
    }

    Some(QuotaSnapshot {
        engine: "claude-code".to_string(),
        account_key: account_key.to_string(),
        source: QuotaSource::Native,
        via,
        fetched_at: now.to_rfc3339_opts(SecondsFormat::Secs, true),
        windows,
        provider: None,
        note: None,
    })
}

/// Refreshes Claude Code quota. Prefers the OAuth usage endpoint when OAuth
/// credentials are available (returns all windows with zero token cost), and
/// falls back to a minimal one-turn probe with the `claude` binary, recording
/// an explicit reason in `QuotaSnapshot.note` whenever weekly windows are
/// unavailable.
pub fn refresh_claude(config: &Config, account_key: &str) -> Result<QuotaSnapshot> {
    let creds = claude_credentials_state();
    let mut fetch_err: Option<String> = None;
    if let Some(token) = creds.oauth_token() {
        match fetch_oauth_usage(token, account_key) {
            Ok(snap) => return Ok(snap),
            Err(err) => {
                fetch_err = Some(err);
            }
        }
    }
    let oauth_reason = oauth_unavailable_reason(&creds, fetch_err.as_deref());

    let mut cmd = Command::new(&config.claude_code_path);
    cmd.args([
        "-p",
        "ok",
        "--max-turns",
        "1",
        "--output-format",
        "stream-json",
        "--verbose",
        "--dangerously-skip-permissions",
    ])
    .current_dir(&config.workspace_root)
    .stdin(Stdio::null())
    .stdout(Stdio::piped())
    .stderr(Stdio::null());
    crate::core::proxy::apply_proxy(&mut cmd, Some(config), None);

    let mut child = crate::core::spawn::spawn_command_tracked(&mut cmd, "claude-quota-probe")
        .with_context(|| {
            format!(
                "could not spawn claude binary '{}' (source=none: {oauth_reason})",
                config.claude_code_path.display()
            )
        })?;
    let stdout = child
        .stdout
        .take()
        .context("claude probe child missing stdout")?;
    let reader = BufReader::new(stdout);
    let started = Instant::now();
    let mut found = None;

    for line in reader.lines() {
        if started.elapsed() >= PROBE_TIMEOUT {
            break;
        }
        let Ok(line) = line else {
            break;
        };
        if let Some(mut snap) =
            parse_rate_limit_event_line(&line, account_key, QuotaVia::Probe, Utc::now())
        {
            annotate_cli_probe_snapshot(&mut snap, &oauth_reason);
            found = Some(snap);
            break;
        }
    }

    let _ = child.kill();
    let _ = child.wait();

    found.ok_or_else(|| {
        anyhow::anyhow!(
            "claude quota refresh failed (source=none): {oauth_reason}; CLI probe produced no rate_limit_event"
        )
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_rate_limit_event_with_unified_windows() {
        let line = r#"{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1790000000,"rateLimitType":"five_hour","unifiedWindows":{"five_hour":{"utilization":0.22,"resetsAt":1790000000,"status":"allowed"},"seven_day":{"utilization":1.0,"resetsAt":1790500000,"status":"rejected"},"seven_day_opus":{"utilization":0.15,"resetsAt":1790500000,"status":"allowed"},"seven_day_sonnet":{"utilization":0.40,"resetsAt":1790500000,"status":"allowed"}}}}"#;
        let now = DateTime::parse_from_rfc3339("2026-10-01T00:00:00Z")
            .unwrap()
            .with_timezone(&Utc);
        let snap = parse_rate_limit_event_line(line, "default", QuotaVia::Passive, now).unwrap();
        assert_eq!(snap.engine, "claude-code");
        assert_eq!(snap.source, QuotaSource::Native);
        assert_eq!(snap.via, QuotaVia::Passive);
        assert_eq!(snap.windows.len(), 4);

        let fh = &snap.windows[0];
        assert_eq!(fh.name, WindowName::FiveHour);
        assert!((fh.used_percent - 22.0).abs() < 1e-9);
        assert!((fh.remaining_percent - 78.0).abs() < 1e-9);
        assert_eq!(fh.provider_status, ProviderStatus::Allowed);

        let wk = &snap.windows[1];
        assert_eq!(wk.name, WindowName::Weekly);
        assert!((wk.used_percent - 100.0).abs() < 1e-9);
        assert!((wk.remaining_percent - 0.0).abs() < 1e-9);
        assert_eq!(wk.provider_status, ProviderStatus::Rejected);

        let opus = &snap.windows[2];
        assert_eq!(opus.name, WindowName::WeeklyOpus);
        assert!((opus.used_percent - 15.0).abs() < 1e-9);

        let sonnet = &snap.windows[3];
        assert_eq!(sonnet.name, WindowName::WeeklySonnet);
        assert!((sonnet.used_percent - 40.0).abs() < 1e-9);
    }

    #[test]
    fn parses_oauth_usage_json_with_all_windows_and_extra_usage() {
        let body = r#"{
            "five_hour": {"utilization": 12.5, "resets_at": "2026-10-01T17:00:00+00:00"},
            "seven_day": {"utilization": 34.0, "resets_at": "2026-10-07T00:00:00+00:00"},
            "seven_day_opus": {"utilization": 5.0, "resets_at": "2026-10-07T00:00:00+00:00"},
            "seven_day_sonnet": {"utilization": 20.0, "resets_at": "2026-10-07T00:00:00+00:00"},
            "seven_day_oauth_apps": null,
            "extra_usage": {"is_enabled": true, "monthly_limit": 5000, "used_credits": 1250, "utilization": 25.0}
        }"#;
        let now = DateTime::parse_from_rfc3339("2026-10-01T12:00:00Z")
            .unwrap()
            .with_timezone(&Utc);
        let snap = parse_oauth_usage_json(body, "default", now).unwrap();
        assert_eq!(snap.engine, "claude-code");
        assert_eq!(snap.source, QuotaSource::Native);
        assert_eq!(snap.via, QuotaVia::Probe);
        assert_eq!(snap.windows.len(), 5);

        assert_eq!(snap.windows[0].name, WindowName::FiveHour);
        assert!((snap.windows[0].used_percent - 12.5).abs() < 1e-9);
        assert_eq!(snap.windows[0].resets_at, "2026-10-01T17:00:00Z");

        assert_eq!(snap.windows[1].name, WindowName::Weekly);
        assert!((snap.windows[1].used_percent - 34.0).abs() < 1e-9);

        assert_eq!(snap.windows[2].name, WindowName::WeeklyOpus);
        assert!((snap.windows[2].used_percent - 5.0).abs() < 1e-9);

        assert_eq!(snap.windows[3].name, WindowName::WeeklySonnet);
        assert!((snap.windows[3].used_percent - 20.0).abs() < 1e-9);

        assert_eq!(snap.windows[4].name, WindowName::ExtraUsage);
        assert!((snap.windows[4].used_percent - 25.0).abs() < 1e-9);
        assert!(!snap.windows[4].enforced);
    }

    #[test]
    fn parses_oauth_usage_json_skips_disabled_extra_usage() {
        let body = r#"{
            "five_hour": {"utilization": 10.0, "resets_at": "2026-10-01T17:00:00Z"},
            "extra_usage": {"is_enabled": false, "monthly_limit": 5000, "used_credits": 0, "utilization": 0.0}
        }"#;
        let now = DateTime::parse_from_rfc3339("2026-10-01T12:00:00Z")
            .unwrap()
            .with_timezone(&Utc);
        let snap = parse_oauth_usage_json(body, "default", now).unwrap();
        assert_eq!(snap.windows.len(), 1);
        assert_eq!(snap.windows[0].name, WindowName::FiveHour);
    }

    #[test]
    fn credentials_state_combinations_and_quota_reasons() {
        use crate::engine::claude_code::{
            claude_credentials_state_at, ClaudeApiKeyState, ClaudeOAuthState,
        };

        let tmp = tempfile::tempdir().unwrap();
        let home = tmp.path();
        let creds_path = home.join(".claude").join(".credentials.json");
        let api_key_path = home.join(".claude").join("api-key");
        std::fs::create_dir_all(home.join(".claude")).unwrap();
        let now_ms = 1_790_000_000_000_i64;

        // 1. Neither OAuth nor API key
        let st = claude_credentials_state_at(Some(&creds_path), Some(home), now_ms);
        assert_eq!(st.oauth, ClaudeOAuthState::Missing);
        assert_eq!(st.api_key, ClaudeApiKeyState::Missing);
        assert!(!st.is_authenticated_from_files());
        assert!(oauth_unavailable_reason(&st, None).contains("no OAuth credentials"));

        // 2. API key only -> authenticated, but weekly windows unavailable
        std::fs::write(&api_key_path, "sk-ant-api03-test\n").unwrap();
        let st = claude_credentials_state_at(Some(&creds_path), Some(home), now_ms);
        assert_eq!(st.oauth, ClaudeOAuthState::Missing);
        assert_eq!(st.api_key, ClaudeApiKeyState::Present);
        assert!(st.is_authenticated_from_files());
        assert!(oauth_unavailable_reason(&st, None).contains("API-key authentication"));

        // 3. Expired OAuth token
        std::fs::write(
            &creds_path,
            r#"{"claudeAiOauth":{"accessToken":"sk-ant-oat-old","expiresAt":1780000000000}}"#,
        )
        .unwrap();
        let st = claude_credentials_state_at(Some(&creds_path), Some(home), now_ms);
        assert_eq!(st.oauth, ClaudeOAuthState::Expired);
        assert!(st.oauth_token().is_none());
        assert!(oauth_unavailable_reason(&st, None).contains("expired"));

        // 4. Valid OAuth token -> authenticated, token returned, explicit fetch error preserved
        std::fs::write(
            &creds_path,
            r#"{"claudeAiOauth":{"accessToken":"sk-ant-oat-fresh","expiresAt":1800000000000}}"#,
        )
        .unwrap();
        let st = claude_credentials_state_at(Some(&creds_path), Some(home), now_ms);
        assert_eq!(st.oauth_token(), Some("sk-ant-oat-fresh"));
        assert!(st.has_valid_oauth());
        assert!(st.is_authenticated_from_files());
        assert_eq!(
            oauth_unavailable_reason(&st, Some("usage endpoint returned 401")),
            "usage endpoint returned 401"
        );
    }

    #[test]
    fn annotate_cli_probe_snapshot_sets_clear_note() {
        let now = DateTime::parse_from_rfc3339("2026-10-01T12:00:00Z")
            .unwrap()
            .with_timezone(&Utc);
        let five_only_line = r#"{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1790000000,"rateLimitType":"five_hour","utilization":0.2}}"#;
        let mut snap =
            parse_rate_limit_event_line(five_only_line, "default", QuotaVia::Probe, now).unwrap();
        annotate_cli_probe_snapshot(
            &mut snap,
            "no OAuth credentials (API-key authentication has no usage windows)",
        );
        let note = snap.note.as_deref().unwrap();
        assert!(note.contains("Showing 5-hour limit only"));
        assert!(note.contains("source=cli_probe"));
        assert!(note.contains("API-key authentication"));
    }
}
