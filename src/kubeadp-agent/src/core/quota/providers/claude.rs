//! Claude quota provider: passive `rate_limit_event` parsing and one-turn probe.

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

const PROBE_TIMEOUT: Duration = Duration::from_secs(45);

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
        enforced: true,
    })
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
        if let Some(fh) = unified.get("five_hour") {
            if let Some(w) = build_window(WindowName::FiveHour, fh) {
                windows.push(w);
            }
        }
        if let Some(sd) = unified.get("seven_day") {
            if let Some(w) = build_window(WindowName::Weekly, sd) {
                windows.push(w);
            }
        }
    }

    if windows.is_empty() {
        let name = match info.get("rateLimitType").and_then(Value::as_str) {
            Some("seven_day") | Some("weekly") => WindowName::Weekly,
            _ => WindowName::FiveHour,
        };
        let status = parse_status(info.get("status").and_then(Value::as_str));
        let resets_at = epoch_to_rfc3339(info.get("resetsAt").and_then(Value::as_i64));
        let (used, remaining) = if status == ProviderStatus::Rejected {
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
            enforced: true,
        });
    }

    Some(QuotaSnapshot {
        engine: "claude".to_string(),
        account_key: account_key.to_string(),
        source: QuotaSource::Native,
        via,
        fetched_at: now.to_rfc3339_opts(SecondsFormat::Secs, true),
        windows,
        provider: None,
        note: None,
    })
}

/// Runs a minimal one-turn probe with the `claude` binary, reads the first
/// `rate_limit_event` line, and kills the child.
pub fn refresh_claude(config: &Config, account_key: &str) -> Result<QuotaSnapshot> {
    let mut cmd = Command::new(&config.claude_path);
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
                "could not spawn claude binary '{}'",
                config.claude_path.display()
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
        if let Some(snap) =
            parse_rate_limit_event_line(&line, account_key, QuotaVia::Probe, Utc::now())
        {
            found = Some(snap);
            break;
        }
    }

    let _ = child.kill();
    let _ = child.wait();

    found.ok_or_else(|| anyhow::anyhow!("claude probe produced no rate_limit_event"))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_rate_limit_event_with_unified_windows() {
        let line = r#"{"type":"rate_limit_event","rate_limit_info":{"status":"allowed","resetsAt":1790000000,"rateLimitType":"five_hour","unifiedWindows":{"five_hour":{"utilization":0.22,"resetsAt":1790000000,"status":"allowed"},"seven_day":{"utilization":1.0,"resetsAt":1790500000,"status":"rejected"}}}}"#;
        let now = DateTime::parse_from_rfc3339("2026-10-01T00:00:00Z")
            .unwrap()
            .with_timezone(&Utc);
        let snap = parse_rate_limit_event_line(line, "default", QuotaVia::Passive, now).unwrap();
        assert_eq!(snap.engine, "claude");
        assert_eq!(snap.source, QuotaSource::Native);
        assert_eq!(snap.via, QuotaVia::Passive);
        assert_eq!(snap.windows.len(), 2);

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
    }

    #[test]
    fn refresh_claude_uses_configured_claude_path() {
        use std::os::unix::fs::PermissionsExt;

        let dir = tempfile::tempdir().unwrap();
        let script = dir.path().join("custom-claude");
        std::fs::write(
            &script,
            "#!/bin/sh\necho '{\"type\":\"rate_limit_event\",\"rate_limit_info\":{\"status\":\"allowed\",\"resetsAt\":1790000000,\"rateLimitType\":\"five_hour\",\"unifiedWindows\":{\"five_hour\":{\"utilization\":0.1,\"resetsAt\":1790000000,\"status\":\"allowed\"}}}}'\n",
        )
        .unwrap();
        let mut perms = std::fs::metadata(&script).unwrap().permissions();
        perms.set_mode(0o755);
        std::fs::set_permissions(&script, perms).unwrap();

        let mut cfg = Config::load_with_env(&std::collections::HashMap::new()).unwrap();
        cfg.claude_path = script;

        let snap = refresh_claude(&cfg, "acct").unwrap();
        assert_eq!(snap.engine, "claude");
        assert_eq!(snap.via, QuotaVia::Probe);
        assert_eq!(snap.windows.len(), 1);
    }
}
