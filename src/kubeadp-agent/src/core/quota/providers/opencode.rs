//! OpenCode provider adapter: config discovery, explicit probe, and snapshot mapping.

#[cfg(any(feature = "cli", test))]
use std::collections::HashMap;
use std::path::PathBuf;
#[cfg(any(feature = "cli", test))]
use std::sync::{LazyLock, Mutex};
#[cfg(feature = "cli")]
use std::time::Duration;

use anyhow::Result;
#[cfg(feature = "cli")]
use axum::http::{HeaderMap, HeaderName, HeaderValue};
use chrono::{DateTime, SecondsFormat, Utc};
#[cfg(feature = "cli")]
use serde_json::json;
use serde_json::Value;

use crate::core::config::Config;
use crate::core::quota::model::{QuotaSnapshot, QuotaSource, QuotaVia};

use super::headers::{detect_provider_kind, ProviderKind, ProviderObservation};
#[cfg(feature = "cli")]
use super::headers::{parse_headers, parse_openrouter_key_json};

#[cfg(feature = "cli")]
const PROBE_TIMEOUT_SECS: u64 = 10;
#[cfg(any(feature = "cli", test))]
const PROBE_SKIP_TTL_SECS: i64 = 21_600; // 6 hours

#[cfg(any(feature = "cli", test))]
static PROBE_SKIP_CACHE: LazyLock<Mutex<HashMap<String, i64>>> =
    LazyLock::new(|| Mutex::new(HashMap::new()));

/// One provider entry extracted from `opencode.json`.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct OpenCodeProviderEntry {
    pub id: String,
    pub npm: Option<String>,
    pub base_url: String,
    pub api_key_ref: Option<String>,
    pub default_model: Option<String>,
    pub kind: ProviderKind,
}

/// Converts a [`ProviderObservation`] into a [`QuotaSnapshot`] for `engine = "opencode"`.
pub fn observation_to_snapshot(
    provider_id: &str,
    account_key: &str,
    obs: &ProviderObservation,
    via: QuotaVia,
    now: DateTime<Utc>,
) -> QuotaSnapshot {
    QuotaSnapshot {
        engine: "opencode".to_string(),
        account_key: format!("{account_key}:{provider_id}"),
        source: QuotaSource::Native,
        via,
        fetched_at: now.to_rfc3339_opts(SecondsFormat::Secs, true),
        windows: obs.windows.clone(),
        provider: Some(provider_id.to_string()),
        note: obs.note.clone(),
    }
}

/// Resolves `{env:NAME}` references from the worker's own environment.
/// Never logs the resolved value.
pub fn resolve_api_key(raw: &str) -> Option<String> {
    let trimmed = raw.trim();
    if let Some(inner) = trimmed
        .strip_prefix("{env:")
        .and_then(|s| s.strip_suffix('}'))
    {
        std::env::var(inner.trim()).ok().filter(|v| !v.is_empty())
    } else if trimmed.is_empty() {
        None
    } else {
        Some(trimmed.to_string())
    }
}

/// Extracts provider entries from a parsed `opencode.json`.
pub fn parse_opencode_providers(config_json: &Value) -> Vec<OpenCodeProviderEntry> {
    let Some(providers) = config_json.get("provider").and_then(Value::as_object) else {
        return Vec::new();
    };
    let top_model = config_json.get("model").and_then(Value::as_str);

    let mut out = Vec::new();
    for (id, entry) in providers {
        let Some(options) = entry.get("options").and_then(Value::as_object) else {
            continue;
        };
        let Some(base_url) = options.get("baseURL").and_then(Value::as_str) else {
            continue;
        };
        if base_url.trim().is_empty() {
            continue;
        }
        let npm = entry.get("npm").and_then(Value::as_str).map(str::to_string);
        let api_key_ref = options
            .get("apiKey")
            .and_then(Value::as_str)
            .map(str::to_string);

        let default_model = top_model
            .and_then(|m| m.strip_prefix(&format!("{id}/")))
            .map(str::to_string)
            .or_else(|| {
                entry
                    .get("models")
                    .and_then(Value::as_object)
                    .and_then(|m| m.keys().next().cloned())
            });

        let kind = detect_provider_kind(npm.as_deref(), Some(base_url), None);
        out.push(OpenCodeProviderEntry {
            id: id.clone(),
            npm,
            base_url: base_url.trim_end_matches('/').to_string(),
            api_key_ref,
            default_model,
            kind,
        });
    }
    out
}

#[cfg(any(feature = "cli", test))]
pub fn should_skip_probe(cache_key: &str, now_ts: i64) -> bool {
    let mut guard = PROBE_SKIP_CACHE.lock().unwrap_or_else(|p| p.into_inner());
    if let Some(&until_ts) = guard.get(cache_key) {
        if now_ts < until_ts {
            return true;
        }
        guard.remove(cache_key);
    }
    false
}

#[cfg(any(feature = "cli", test))]
pub fn record_probe_failure(cache_key: &str, now_ts: i64) {
    let mut guard = PROBE_SKIP_CACHE.lock().unwrap_or_else(|p| p.into_inner());
    guard.insert(cache_key.to_string(), now_ts + PROBE_SKIP_TTL_SECS);
}

#[cfg(test)]
pub fn clear_probe_skip_cache() {
    let mut guard = PROBE_SKIP_CACHE.lock().unwrap_or_else(|p| p.into_inner());
    guard.clear();
}

#[cfg(feature = "cli")]
fn probe_endpoint_for(entry: &OpenCodeProviderEntry) -> (String, &'static str) {
    match entry.kind {
        ProviderKind::OpenRouter => {
            let root = entry
                .base_url
                .strip_suffix("/api/v1")
                .or_else(|| entry.base_url.strip_suffix("/v1"))
                .unwrap_or(&entry.base_url);
            (format!("{root}/api/v1/key"), "GET")
        }
        ProviderKind::Anthropic => {
            let url = if entry.base_url.ends_with("/v1") {
                format!("{}/messages", entry.base_url)
            } else {
                format!("{}/v1/messages", entry.base_url)
            };
            (url, "POST")
        }
        ProviderKind::LiteLlm | ProviderKind::OpenAiCompatible => {
            (format!("{}/chat/completions", entry.base_url), "POST")
        }
    }
}

#[cfg(feature = "cli")]
fn collect_ureq_headers(resp: &ureq::Response) -> HeaderMap {
    let mut map = HeaderMap::new();
    for name in resp.headers_names() {
        if let Some(val) = resp.header(&name) {
            if let (Ok(hn), Ok(hv)) = (
                HeaderName::from_bytes(name.as_bytes()),
                HeaderValue::from_str(val),
            ) {
                map.insert(hn, hv);
            }
        }
    }
    map
}

/// Probes a single opencode provider for quota/rate-limit headers or key info.
#[cfg(feature = "cli")]
pub fn probe_provider(
    entry: &OpenCodeProviderEntry,
    now: DateTime<Utc>,
) -> Result<Option<ProviderObservation>> {
    let (endpoint, method) = probe_endpoint_for(entry);
    let cache_key = format!("{}:{}", entry.id, endpoint);
    let now_ts = now.timestamp();
    if should_skip_probe(&cache_key, now_ts) {
        return Ok(None);
    }

    let api_key = entry.api_key_ref.as_deref().and_then(resolve_api_key);

    let agent = ureq::AgentBuilder::new()
        .timeout(Duration::from_secs(PROBE_TIMEOUT_SECS))
        .build();

    let mut req = if method == "GET" {
        agent.get(&endpoint)
    } else {
        agent.post(&endpoint)
    };

    if let Some(ref key) = api_key {
        match entry.kind {
            ProviderKind::Anthropic => {
                req = req
                    .set("x-api-key", key)
                    .set("anthropic-version", "2023-06-01");
            }
            _ => {
                req = req.set("Authorization", &format!("Bearer {key}"));
            }
        }
    }

    let resp_res = if method == "GET" {
        req.call()
    } else {
        let model = entry.default_model.as_deref().unwrap_or("gpt-4o-mini");
        let body = match entry.kind {
            ProviderKind::Anthropic => json!({
                "model": model,
                "max_tokens": 1,
                "messages": [{"role": "user", "content": "hi"}]
            }),
            _ => json!({
                "model": model,
                "max_tokens": 1,
                "messages": [{"role": "user", "content": "hi"}]
            }),
        };
        req.send_json(body)
    };

    match resp_res {
        Ok(resp) => {
            let headers = collect_ureq_headers(&resp);
            if entry.kind == ProviderKind::OpenRouter && method == "GET" {
                if let Ok(val) = resp.into_json::<Value>() {
                    if let Some(obs) = parse_openrouter_key_json(&val) {
                        return Ok(Some(obs));
                    }
                }
            }
            Ok(parse_headers(entry.kind, &headers, now))
        }
        Err(ureq::Error::Status(status, resp)) => {
            if matches!(status, 401 | 403 | 404) {
                record_probe_failure(&cache_key, now_ts);
                return Ok(None);
            }
            let headers = collect_ureq_headers(&resp);
            Ok(parse_headers(entry.kind, &headers, now))
        }
        Err(_) => Ok(None),
    }
}

#[cfg(not(feature = "cli"))]
pub fn probe_provider(
    _entry: &OpenCodeProviderEntry,
    _now: DateTime<Utc>,
) -> Result<Option<ProviderObservation>> {
    Ok(None)
}

/// Resolves the opencode configuration file(s) the way `opencode` itself does.
///
/// - `OPENCODE_CONFIG` (when set to a non-empty value) points at the Agent's
///   own opencode config file -- the worker runs with this set, so configured
///   providers/models would otherwise never be read. It takes precedence.
/// - The global config at `$XDG_CONFIG_HOME/opencode/opencode.json` (default
///   `~/.config/opencode/opencode.json`) is always included after it.
///
/// Callers merge the models/providers of every returned file, de-duplicating
/// by id.
pub fn opencode_config_paths() -> Vec<PathBuf> {
    let mut paths = Vec::new();
    if let Ok(cfg) = std::env::var("OPENCODE_CONFIG") {
        if !cfg.trim().is_empty() {
            paths.push(PathBuf::from(cfg));
        }
    }
    if let Ok(xdg) = std::env::var("XDG_CONFIG_HOME") {
        if !xdg.trim().is_empty() {
            paths.push(PathBuf::from(xdg).join("opencode").join("opencode.json"));
            return paths;
        }
    }
    if let Ok(home) = std::env::var("HOME") {
        if !home.trim().is_empty() {
            paths.push(
                PathBuf::from(home)
                    .join(".config")
                    .join("opencode")
                    .join("opencode.json"),
            );
        }
    }
    paths
}

/// Probes all configured opencode providers (at most once per provider).
pub fn refresh_opencode(_config: &Config, account_key: &str) -> Result<Vec<QuotaSnapshot>> {
    let now = Utc::now();
    let mut snapshots = Vec::new();

    for path in opencode_config_paths() {
        let Ok(raw) = std::fs::read_to_string(&path) else {
            continue;
        };
        let Ok(val) = serde_json::from_str::<Value>(&raw) else {
            continue;
        };
        for entry in parse_opencode_providers(&val) {
            if let Ok(Some(obs)) = probe_provider(&entry, now) {
                snapshots.push(observation_to_snapshot(
                    &entry.id,
                    account_key,
                    &obs,
                    QuotaVia::Probe,
                    now,
                ));
            }
        }
    }

    Ok(snapshots)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::quota::policy::{evaluate_snapshots, QuotaMode, QuotaPolicyConfig};

    #[test]
    fn spend_only_snapshot_never_violates_policy() {
        let now = Utc::now();
        let obs = ProviderObservation {
            kind: ProviderKind::LiteLlm,
            windows: Vec::new(),
            model_group: Some("qwen3-coder".to_string()),
            note: Some("no upstream limit reported".to_string()),
            spend: Some(1.5),
            max_budget: None,
            response_cost: Some(0.0001),
        };
        let snap =
            observation_to_snapshot("chat-provider", "default", &obs, QuotaVia::Passive, now);
        assert_eq!(snap.source, QuotaSource::Native);
        assert_eq!(snap.provider.as_deref(), Some("chat-provider"));
        assert_eq!(snap.note.as_deref(), Some("no upstream limit reported"));

        let policy = QuotaPolicyConfig {
            mode: QuotaMode::Strict,
            ..Default::default()
        };
        let decision = evaluate_snapshots(&policy, "opencode", None, &[snap], false, now);
        assert!(decision.allowed);
        assert!(!decision.would_deny);
    }

    #[test]
    fn probe_403_is_remembered_for_six_hours() {
        clear_probe_skip_cache();
        let now_ts = 1_700_000_000;
        let key = "chat-provider:http://127.0.0.1:9999/v1/chat/completions";
        assert!(!should_skip_probe(key, now_ts));
        record_probe_failure(key, now_ts);
        assert!(should_skip_probe(key, now_ts + 100));
        assert!(!should_skip_probe(key, now_ts + PROBE_SKIP_TTL_SECS + 1));
    }
}
