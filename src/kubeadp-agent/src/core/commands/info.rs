//! `kubeadp-cli worker info` -- one command answering "is the server healthy and what
//! can jobs do": server identity/uptime, resolved config, current capacity,
//! disk headroom, auth credential state, and toolchain availability.
//!
//! Every section degrades to "unknown" instead of failing the command, and no
//! token or secret is ever printed (only paths, booleans, mtimes, versions).

use std::collections::BTreeMap;
use std::ffi::CString;
use std::io::Read;
use std::os::unix::fs::PermissionsExt;
use std::path::Path;
use std::process::Stdio;
use std::sync::mpsc;
use std::time::{Duration, Instant};

use anyhow::Result;
use chrono::{DateTime, Utc};
use serde_json::{json, Value};

use crate::core::args::InfoArgs;
use crate::core::config::Config;
use crate::core::job::{compute_status, get_process_start_time, list_jobs, JobStatus};
use crate::core::output::CommandOutput;

/// Bound for one toolchain version probe; the child is killed past it.
const TOOL_PROBE_TIMEOUT: Duration = Duration::from_millis(3000);
/// (program, version argument) pairs probed by the `toolchains` section.
const TOOLCHAINS: &[(&str, &str)] = &[
    ("git", "--version"),
    ("gh", "--version"),
    ("go", "version"),
    ("rustc", "--version"),
    ("cargo", "--version"),
    ("python3", "--version"),
    ("pip3", "--version"),
];

pub fn run(config: &Config, _args: &InfoArgs) -> Result<CommandOutput> {
    let (server_data, server_lines) = server_section();
    let (config_data, config_lines) = config_section(config);
    let (capacity_data, capacity_lines) = capacity_section(config);
    let (disk_data, disk_lines, disk_warns) = disk_section(config);
    let (storage_data, storage_lines) = storage_section();
    let (auth_data, auth_lines) = auth_section(config);
    let (tool_data, tool_lines) = toolchains_section();
    let (sandbox_data, sandbox_lines) = sandbox_section(config);
    let default_engine_for_instr = config.default_engine.as_deref().unwrap_or("antigravity");
    let (instructions_data, instructions_lines) =
        instructions_section(Some(default_engine_for_instr));

    let hindsight_memory = crate::core::hindsight_queue::memory_status(&config.state_root);
    let engine_setup = crate::engine::setup::current_engine_setup();

    let mut payload = json!({
        "boot_id": config.boot_id,
        "server": server_data,
        "config": config_data,
        "capacity": capacity_data,
        "disk": disk_data,
        "storage": storage_data,
        "auth": auth_data,
        "toolchains": tool_data,
        "sandbox": sandbox_data,
        "instructions": instructions_data,
        "hindsight_memory": {
            "bank": hindsight_memory.bank,
            "waiting": hindsight_memory.waiting,
            "last_success_at": hindsight_memory.last_success_at.map(|t| t.to_rfc3339()),
            "last_error": hindsight_memory.last_error,
        },
    });
    if let Some(setup) = engine_setup {
        payload["engine_setup"] = serde_json::to_value(setup).unwrap_or(Value::Null);
    }
    let mut output = CommandOutput::new(payload);

    for lines in [
        server_lines,
        config_lines,
        capacity_lines,
        disk_lines,
        storage_lines,
        auth_lines,
        tool_lines,
        sandbox_lines,
        instructions_lines,
    ] {
        for line in lines {
            output.push_out(line);
        }
    }
    for warn in disk_warns {
        output.push_err(warn);
    }
    Ok(output)
}

// ---------------------------------------------------------------------------
// server
// ---------------------------------------------------------------------------

fn server_section() -> (Value, Vec<String>) {
    let version = crate::build_version();
    let build_sha = option_env!("AGENT_RUN_BUILD_SHA").unwrap_or("unknown");
    let uptime_secs = process_uptime_secs();

    let mut lines = vec!["server".to_string()];
    lines.push(format!("  version: {} (build {})", version, build_sha));
    lines.push(match uptime_secs {
        Some(secs) => format!("  uptime: {}", fmt_uptime(secs)),
        None => "  uptime: unknown".to_string(),
    });

    (
        json!({
            "version": version,
            "build_sha": build_sha,
            "uptime_secs": uptime_secs,
        }),
        lines,
    )
}

/// Process age in seconds: jiffies since boot (field 22 of
/// `/proc/self/stat`, via `get_process_start_time`) subtracted from the
/// system's seconds-since-boot from `/proc/uptime`.
fn process_uptime_secs() -> Option<u64> {
    let start_jiffies = get_process_start_time(std::process::id())?;
    let up = std::fs::read_to_string("/proc/uptime").ok()?;
    let boot_secs: f64 = up.split_whitespace().next()?.parse().ok()?;
    let clk_tck = (unsafe { libc::sysconf(libc::_SC_CLK_TCK) }).max(1) as f64;
    let age = boot_secs - start_jiffies as f64 / clk_tck;
    Some(age.max(0.0) as u64)
}

fn fmt_uptime(secs: u64) -> String {
    let (d, h, m, s) = (
        secs / 86400,
        (secs % 86400) / 3600,
        (secs % 3600) / 60,
        secs % 60,
    );
    if d > 0 {
        format!("{d}d {h}h {m}m")
    } else if h > 0 {
        format!("{h}h {m}m {s}s")
    } else if m > 0 {
        format!("{m}m {s}s")
    } else {
        format!("{s}s")
    }
}

// ---------------------------------------------------------------------------
// config
// ---------------------------------------------------------------------------

fn config_section(config: &Config) -> (Value, Vec<String>) {
    let antigravity_exists = config.antigravity_path.is_file();
    let antigravity_executable = antigravity_exists
        && std::fs::metadata(&config.antigravity_path)
            .map(|m| m.permissions().mode() & 0o111 != 0)
            .unwrap_or(false);

    // The live compaction settings, read once so the whole section reflects
    // one consistent snapshot.
    let compaction = config.compaction_live();

    // The engine new jobs default to (explicit config, else the job role
    // default antigravity) and that engine's binary, probed like the antigravity one.
    let default_engine = config
        .default_engine
        .clone()
        .unwrap_or_else(|| "antigravity".to_string());
    let default_engine_path: &std::path::Path = match default_engine.as_str() {
        "claude-code" => &config.claude_code_path,
        "opencode" => &config.opencode_path,
        _ => &config.antigravity_path,
    };
    let default_engine_exists = default_engine_path.is_file();
    let default_engine_executable = default_engine_exists
        && std::fs::metadata(default_engine_path)
            .map(|m| m.permissions().mode() & 0o111 != 0)
            .unwrap_or(false);

    let mut lines = vec!["config".to_string()];
    lines.push(format!(
        "  workspace_root: {}",
        config.workspace_root.display()
    ));
    lines.push(format!("  state_root: {}", config.state_root.display()));
    lines.push(format!(
        "  jobs_dir: {} / max_parallel: {}",
        config.jobs_dir_name, config.max_parallel
    ));
    lines.push(format!(
        "  defaults: model={} effort={} base={}",
        display_opt(config.default_model.as_deref()),
        display_opt(config.default_effort.as_deref()),
        config.default_base_branch
    ));
    lines.push(format!(
        "  stall_threshold_minutes: {} (AGENT_RUN_STALL_MINUTES)",
        config.stall_minutes
    ));
    lines.push(format!(
        "  gc_age_days: {} / hindsight: {}",
        config.gc_max_age_days,
        if config.hindsight_enabled {
            "enabled"
        } else {
            "disabled"
        }
    ));
    lines.push(format!(
        "  hindsight_defaults: auto_recall={} auto_retain={} / bank_rule={}",
        if config.hindsight_auto_recall {
            "enabled"
        } else {
            "disabled"
        },
        if config.hindsight_auto_retain {
            "enabled"
        } else {
            "disabled"
        },
        "bank of the project"
    ));
    if let Some(url) = &config.hindsight_url {
        lines.push(format!("  hindsight_url: {}", url));
    }

    let http_p = config
        .http_proxy
        .as_deref()
        .map(crate::core::proxy::redact_proxy_url);
    let https_p = config
        .https_proxy
        .as_deref()
        .map(crate::core::proxy::redact_proxy_url);
    let no_p = config
        .no_proxy
        .as_deref()
        .map(|s| crate::core::proxy::build_no_proxy(Some(s)));

    let proxy_str = match (http_p.as_deref(), https_p.as_deref()) {
        (Some(h), Some(hs)) => format!("http={} https={}", h, hs),
        (Some(h), None) => format!("http={}", h),
        (None, Some(hs)) => format!("https={}", hs),
        (None, None) => "none".to_string(),
    };
    lines.push(format!(
        "  proxy: {} / no_proxy={}",
        proxy_str,
        no_p.as_deref().unwrap_or("none")
    ));
    lines.push(format!(
        "  antigravity: {} ({})",
        config.antigravity_path.display(),
        if antigravity_exists {
            if antigravity_executable {
                "ok"
            } else {
                "not executable"
            }
        } else {
            "missing"
        }
    ));
    lines.push(format!(
        "  default_engine: {} -> {} ({})",
        default_engine,
        default_engine_path.display(),
        if default_engine_exists {
            if default_engine_executable {
                "ok"
            } else {
                "not executable"
            }
        } else {
            "missing"
        }
    ));
    lines.push(format!(
        "  compaction: auto={} before_retry={}",
        compaction.auto, compaction.before_retry
    ));

    let bank_rule = "bank of the project".to_string();

    (
        json!({
            "workspace_root": config.workspace_root.display().to_string(),
            "state_root": config.state_root.display().to_string(),
            "jobs_dir_name": config.jobs_dir_name.clone(),
            "max_parallel": config.max_parallel,
            "default_model": config.default_model.clone(),
            "default_effort": config.default_effort.clone(),
            "default_base_branch": config.default_base_branch.clone(),
            "stall_minutes": config.stall_minutes,
            "gc_max_age_days": config.gc_max_age_days,
            "hindsight_enabled": config.hindsight_enabled,
            "hindsight_defaults": {
                "enabled": config.hindsight_enabled,
                "auto_recall": config.hindsight_auto_recall,
                "auto_retain": config.hindsight_auto_retain,
                "url": config.hindsight_url.clone(),
                "bank_rule": bank_rule,
            },
            "proxy": {
                "http_proxy": http_p,
                "https_proxy": https_p,
                "no_proxy": no_p,
            },
            "antigravity_path": config.antigravity_path.display().to_string(),
            "antigravity_path_exists": antigravity_exists,
            "antigravity_path_executable": antigravity_executable,
            "default_engine": default_engine,
            "default_engine_path": default_engine_path.display().to_string(),
            "default_engine_path_exists": default_engine_exists,
            "default_engine_path_executable": default_engine_executable,
            "compaction": {
                "auto": compaction.auto,
                "before_retry": compaction.before_retry,
                "threshold_tokens": compaction.threshold_tokens,
                "keep_tokens": compaction.keep_tokens,
                "model": compaction.model,
                "instructions": compaction.instructions,
            },
        }),
        lines,
    )
}

fn display_opt(s: Option<&str>) -> String {
    s.map(str::to_string)
        .unwrap_or_else(|| "unknown".to_string())
}

// ---------------------------------------------------------------------------
// capacity
// ---------------------------------------------------------------------------

fn capacity_section(config: &Config) -> (Value, Vec<String>) {
    // `info` must never fail: a missing/unreadable state DB means "no jobs".
    let jobs = list_jobs(&config.state_root, None).unwrap_or_default();
    let mut running = 0u32;
    let mut by_status: BTreeMap<String, u32> = BTreeMap::new();
    for job in &jobs {
        let status = compute_status(job, &config.state_root);
        *by_status.entry(status.as_str().to_string()).or_insert(0) += 1;
        if status == JobStatus::Running {
            running += 1;
        }
    }

    let status_str = if by_status.is_empty() {
        "none".to_string()
    } else {
        by_status
            .iter()
            .map(|(k, v)| format!("{k}={v}"))
            .collect::<Vec<_>>()
            .join(" ")
    };
    let mut lines = vec!["capacity".to_string()];
    lines.push(format!(
        "  running: {} (max_parallel {}) / total jobs: {}",
        running,
        config.max_parallel,
        jobs.len()
    ));
    lines.push(format!("  by status: {status_str}"));

    (
        json!({
            "running": running,
            "max_parallel": config.max_parallel,
            "total_jobs": jobs.len(),
            "by_status": by_status,
        }),
        lines,
    )
}

// ---------------------------------------------------------------------------
// disk
// ---------------------------------------------------------------------------

/// (total, used, available bytes, used percent) for the filesystem holding
/// `path`, via `libc::statvfs`.
fn disk_usage(path: &Path) -> Option<(u64, u64, u64, f64)> {
    let c_path = CString::new(path.to_string_lossy().into_owned()).ok()?;
    let mut buf: libc::statvfs = unsafe { std::mem::zeroed() };
    if unsafe { libc::statvfs(c_path.as_ptr(), &mut buf) } != 0 {
        return None;
    }
    let frsize = buf.f_frsize.max(1) as u64;
    let total = buf.f_blocks as u64 * frsize;
    let free = buf.f_bfree as u64 * frsize;
    let avail = buf.f_bavail as u64 * frsize;
    let used = total.saturating_sub(free);
    let pct = if total > 0 {
        used as f64 / total as f64 * 100.0
    } else {
        0.0
    };
    Some((total, used, avail, pct))
}

fn disk_section(config: &Config) -> (Value, Vec<String>, Vec<String>) {
    let mut lines = vec!["disk".to_string()];
    let mut warns: Vec<String> = Vec::new();
    let mut data_entries = serde_json::Map::new();

    let samples: [(&str, &Path); 2] = [
        ("workspace_root", &config.workspace_root),
        ("state_root", &config.state_root),
    ];
    for (name, path) in samples {
        match disk_usage(path) {
            Some((total, used, avail, pct)) => {
                data_entries.insert(
                    name.to_string(),
                    json!({
                        "total_bytes": total,
                        "used_bytes": used,
                        "available_bytes": avail,
                        "used_percent": pct,
                    }),
                );
                lines.push(format!(
                    "  {name}: {} / {} used / {} free ({pct:.1}% used)",
                    fmt_bytes(total),
                    fmt_bytes(used),
                    fmt_bytes(avail)
                ));
                if total > 0 && (avail as f64) < 0.10 * (total as f64) {
                    warns.push(format!(
                        "WARN: only {:.1}% of {name} free ({} available)",
                        100.0 * avail as f64 / total as f64,
                        fmt_bytes(avail)
                    ));
                }
            }
            None => {
                data_entries.insert(name.to_string(), Value::Null);
                lines.push(format!("  {name}: unknown"));
            }
        }
    }

    (Value::Object(data_entries), lines, warns)
}

/// Last measured use of the persistent volumes; null before the first
/// measurement is complete (see [`crate::core::storage_usage`]).
fn storage_section() -> (Value, Vec<String>) {
    let Some(data) = crate::core::storage_usage::latest() else {
        return (Value::Null, Vec::new());
    };
    let mut lines = vec!["storage".to_string()];
    for section in ["volumes", "engines"] {
        for (name, value) in data[section].as_object().into_iter().flatten() {
            let bytes = value["used_bytes"].as_u64().or(value.as_u64()).unwrap_or(0);
            lines.push(format!("  {name}: {} used", fmt_bytes(bytes)));
        }
    }
    (data, lines)
}

fn fmt_bytes(bytes: u64) -> String {
    const UNITS: [&str; 5] = ["B", "KiB", "MiB", "GiB", "TiB"];
    let mut value = bytes as f64;
    let mut unit = 0;
    while value >= 1024.0 && unit < UNITS.len() - 1 {
        value /= 1024.0;
        unit += 1;
    }
    if unit == 0 {
        format!("{bytes}B")
    } else {
        format!("{value:.1}{}", UNITS[unit])
    }
}

// ---------------------------------------------------------------------------
// instructions
// ---------------------------------------------------------------------------

/// Global-instructions section: whether the worker's global instruction file
/// is loaded, and if not why -- without ever exposing its contents. Mirrors
/// `core::instructions::ReadOutcome`:
/// - `not_configured`: the default path is absent and `KUBEADP_INSTRUCTIONS_FILE`
///   is unset (jobs run without a global block).
/// - `missing`: a file is configured (the env var is set to a path that does
///   not exist).
/// - `unreadable`: the path exists but cannot be read (a directory, a
///   permissions error, ...); `reason` carries the short error.
/// - `loaded`: the file was read; `path` and `size_bytes` are reported (plus
///   `limit_bytes` when the default engine enforces a rule-file limit), but the
///   content is never included.
fn instructions_section(default_engine: Option<&str>) -> (Value, Vec<String>) {
    use crate::core::instructions::{
        global_instructions_path, read, ReadOutcome, INSTRUCTIONS_FILE_ENV,
    };

    let explicitly_configured = std::env::var(INSTRUCTIONS_FILE_ENV)
        .map(|v| !v.trim().is_empty())
        .unwrap_or(false);
    let path = global_instructions_path();
    let outcome = read(&path);
    let limit_bytes = default_engine
        .and_then(crate::engine::rule_file_max_bytes)
        .map(|n| n as u64);

    let mut lines = vec!["instructions".to_string()];
    lines.push(format!("  global: {}", path.display()));

    let mut data = match outcome {
        ReadOutcome::Content { .. } => {
            let size_bytes = std::fs::metadata(&path).ok().map(|m| m.len()).unwrap_or(0);
            if let Some(limit) = limit_bytes {
                if size_bytes > limit {
                    lines.push(format!(
                        "  global instructions: loaded ({} bytes, exceeds engine limit of {} bytes)",
                        size_bytes, limit
                    ));
                } else {
                    lines.push(format!(
                        "  global instructions: loaded ({} bytes, limit {} bytes)",
                        size_bytes, limit
                    ));
                }
            } else {
                lines.push(format!(
                    "  global instructions: loaded ({} bytes)",
                    size_bytes
                ));
            }
            json!({
                "state": "loaded",
                "path": path,
                "size_bytes": size_bytes,
            })
        }
        ReadOutcome::Missing(_) if explicitly_configured => {
            lines.push("  global instructions: configured but missing".to_string());
            json!({
                "state": "missing",
                "path": path,
            })
        }
        ReadOutcome::Missing(_) | ReadOutcome::None => {
            lines.push("  global instructions: not configured".to_string());
            json!({
                "state": "not_configured",
                "path": path,
            })
        }
        ReadOutcome::Unreadable { reason, .. } => {
            lines.push(format!("  global instructions: unreadable ({reason})"));
            json!({
                "state": "unreadable",
                "path": path,
                "reason": reason,
            })
        }
    };
    if let Some(limit) = limit_bytes {
        data["limit_bytes"] = json!(limit);
    }

    (data, lines)
}

// ---------------------------------------------------------------------------
// sandbox
// ---------------------------------------------------------------------------

/// Server-level sandbox section: the runtime/backend this pod auto-detected
/// (the same `sandbox-exec` will use for every job/session launch, since
/// there is no override in Contract v1.3), plus one entry per job that has
/// already launched -- each with its recorded `{backend, runtime, policy_path}`.
/// All values degrade to "unknown"/empty instead of failing `info`.
fn sandbox_section(config: &Config) -> (Value, Vec<String>) {
    let probe = crate::sandbox::detect::probe_environment(None);
    let runtime = probe.runtime.to_string();
    let backend = probe.chosen_backend.clone();
    // The same check `sandbox-exec` does before every launch: while it fails,
    // no job or session can start.
    let error = crate::sandbox::cli::validate_backend_probe(probe.runtime, &probe).err();

    let mut lines = vec!["sandbox".to_string()];
    lines.push(format!(
        "  runtime: {} / backend: {}",
        runtime,
        if backend.is_empty() {
            "unknown".to_string()
        } else {
            backend.clone()
        }
    ));

    if let Some(error) = &error {
        lines.push(format!("  error: {error}"));
    }

    let mut jobs_by_runtime: BTreeMap<String, u32> = BTreeMap::new();
    let mut jobs: Vec<Value> = Vec::new();
    for job in list_jobs(&config.state_root, None).unwrap_or_default() {
        let Some(sbx) = &job.sandbox_info else {
            continue;
        };
        *jobs_by_runtime.entry(sbx.runtime.clone()).or_insert(0) += 1;
        jobs.push(json!({
            "job_id": job.job_id,
            "backend": sbx.backend,
            "runtime": sbx.runtime,
            "policy_path": sbx.policy_path,
        }));
    }

    if jobs.is_empty() {
        lines.push("  launched jobs: none".to_string());
    } else {
        for (rt, count) in &jobs_by_runtime {
            lines.push(format!("  launched jobs ({}): {}", rt, count));
        }
    }

    (
        json!({
            "runtime": runtime,
            "backend": backend,
            "error": error,
            "jobs": jobs,
        }),
        lines,
    )
}

// ---------------------------------------------------------------------------
// auth
// ---------------------------------------------------------------------------

/// Presence + credential-file mtime, using exactly the paths `auth.rs`
/// checks: `$HOME/.gemini/oauth_creds.json` or
/// `$HOME/.gemini/antigravity-cli/antigravity-oauth-token`. No antigravity spawn,
/// no network -- files only. Credential contents are never read or printed.
fn cred_presence() -> (bool, Option<DateTime<Utc>>) {
    let present = crate::core::auth::server_credentials_valid();
    let mtime = dirs::home_dir().and_then(|home| credential_mtime(&home));
    (present, mtime)
}

fn credential_mtime(home: &Path) -> Option<DateTime<Utc>> {
    for rel in [
        ".gemini/oauth_creds.json",
        ".gemini/antigravity-cli/antigravity-oauth-token",
    ] {
        let path = home.join(rel);
        let Ok(meta) = std::fs::metadata(&path) else {
            continue;
        };
        if let Ok(modified) = meta.modified() {
            return Some(DateTime::<Utc>::from(modified));
        }
    }
    None
}

/// created_at of the newest job whose live status is quota-exhausted.
fn newest_quota_exhausted(rows: &[(JobStatus, DateTime<Utc>)]) -> Option<DateTime<Utc>> {
    let mut newest: Option<DateTime<Utc>> = None;
    for (status, created_at) in rows {
        if *status != JobStatus::QuotaExhausted {
            continue;
        }
        newest = Some(match newest {
            Some(n) if created_at > &n => *created_at,
            None => *created_at,
            Some(n) => n,
        });
    }
    newest
}

fn auth_section(config: &Config) -> (Value, Vec<String>) {
    let (present, cred_mtime) = cred_presence();
    let last_quota: Option<String> = list_jobs(&config.state_root, None).ok().and_then(|jobs| {
        let rows: Vec<(JobStatus, DateTime<Utc>)> = jobs
            .iter()
            .map(|job| (compute_status(job, &config.state_root), job.created_at))
            .collect();
        newest_quota_exhausted(&rows).map(|t| t.to_rfc3339())
    });

    let mut lines = vec!["auth".to_string()];
    lines.push(match &cred_mtime {
        Some(m) => format!(
            "  credentials: present (file mtime {})",
            m.format("%Y-%m-%dT%H:%M:%SZ")
        ),
        None if present => "  credentials: present".to_string(),
        None => "  credentials: missing".to_string(),
    });
    lines.push(match &last_quota {
        Some(s) => format!("  last quota-exhausted: {s}"),
        None => "  last quota-exhausted: none".to_string(),
    });

    let models_probe =
        crate::core::commands::models::antigravity_models_probe_state(&config.antigravity_path);
    if let Some(ref probe) = models_probe {
        if probe.signed_out {
            lines.push("  models probe: signed out".to_string());
        } else if let Some(ref err) = probe.last_error {
            lines.push(format!("  models probe error: {err}"));
        }
    }

    (
        json!({
            "present": present,
            "credential_mtime_unix": cred_mtime.map(|m| m.timestamp()),
            "last_quota_exhausted": last_quota,
            "models_probe": models_probe,
        }),
        lines,
    )
}

// ---------------------------------------------------------------------------
// toolchains
// ---------------------------------------------------------------------------

/// Toolchains rarely change inside a running container; cache the probe result
/// for 1 hour so `/api/v1/info` does not spawn 7 version commands on every poll.
const TOOLCHAINS_CACHE_TTL: Duration = Duration::from_secs(3600);

type ToolchainsCacheEntry = (Instant, (Value, Vec<String>));

static TOOLCHAINS_FLIGHT: std::sync::OnceLock<std::sync::Mutex<()>> = std::sync::OnceLock::new();
static TOOLCHAINS_CACHE: std::sync::OnceLock<std::sync::Mutex<Option<ToolchainsCacheEntry>>> =
    std::sync::OnceLock::new();

fn toolchains_section() -> (Value, Vec<String>) {
    let now = Instant::now();
    {
        let cache = TOOLCHAINS_CACHE
            .get_or_init(|| std::sync::Mutex::new(None))
            .lock()
            .unwrap_or_else(|e| e.into_inner());
        if let Some((expires_at, ref cached)) = *cache {
            if expires_at > now {
                return cached.clone();
            }
        }
    }
    let _flight = TOOLCHAINS_FLIGHT
        .get_or_init(|| std::sync::Mutex::new(()))
        .lock()
        .unwrap_or_else(|e| e.into_inner());
    let now = Instant::now();
    {
        let cache = TOOLCHAINS_CACHE
            .get_or_init(|| std::sync::Mutex::new(None))
            .lock()
            .unwrap_or_else(|e| e.into_inner());
        if let Some((expires_at, ref cached)) = *cache {
            if expires_at > now {
                return cached.clone();
            }
        }
    }

    let mut lines = vec!["toolchains".to_string()];
    let mut data_entries = serde_json::Map::new();
    for (program, version_arg) in TOOLCHAINS {
        let version = probe_tool_with_timeout(program, version_arg, TOOL_PROBE_TIMEOUT);
        lines.push(format!("  {program}: {version}"));
        data_entries.insert((*program).to_string(), json!(version));
    }
    let result = (Value::Object(data_entries), lines);
    *TOOLCHAINS_CACHE
        .get_or_init(|| std::sync::Mutex::new(None))
        .lock()
        .unwrap_or_else(|e| e.into_inner()) =
        Some((Instant::now() + TOOLCHAINS_CACHE_TTL, result.clone()));
    result
}

/// Runs `<program> <version_arg>`, returns the first output line, bounded by
/// `timeout` (child killed when the bound is exceeded). Missing binary ->
/// "not installed", no output -> "not installed", exceeded bound -> "timed
/// out".
fn probe_tool_with_timeout(program: &str, version_arg: &str, timeout: Duration) -> String {
    // PATH may lead into the home, which jobs can write to.
    let home = crate::core::program::process_home();
    let started =
        crate::core::program::engine_program(Path::new(program), &home, &[]).and_then(|mut cmd| {
            cmd.arg(version_arg)
                .stdout(Stdio::piped())
                .stderr(Stdio::null())
                .spawn()
        });
    let mut child = match started {
        Ok(child) => child,
        Err(_) => return "not installed".to_string(),
    };
    // Register the child so the in-server zombie reaper (PID 1) can never
    // steal this probe's exit status from under the kill()/wait() reap below;
    // it is untracked (and any stashed status discarded) when this scope ends.
    let _tracked = crate::core::reaper::TrackedChild::new(child.id());
    let mut stdout = child.stdout.take().expect("stdout is piped");
    let (tx, rx) = mpsc::channel::<String>();
    std::thread::spawn(move || {
        let mut text = String::new();
        let _ = stdout.read_to_string(&mut text);
        let _ = tx.send(text);
    });

    let deadline = Instant::now() + timeout;
    let text = match rx.recv_timeout(deadline.saturating_duration_since(Instant::now())) {
        Ok(text) => text,
        Err(_) => {
            let _ = child.kill();
            let _ = child.wait();
            return "timed out".to_string();
        }
    };
    // The pipe closing means the child already closed stdout; kill+wait is a
    // safe no-op reap in the common case.
    let _ = child.kill();
    let _ = child.wait();

    let first = text.lines().next().unwrap_or("").trim().to_string();
    if first.is_empty() {
        "not installed".to_string()
    } else {
        first
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_info_args_deserializes_from_empty_object() {
        // The API takes `Query(InfoArgs)`; any query string (including an
        // empty one) must parse since the struct has no fields.
        let args: InfoArgs = serde_json::from_str("{}").expect("empty object");
        let _ = args;
    }

    #[test]
    fn test_probe_missing_tool_reports_not_installed() {
        assert_eq!(
            probe_tool_with_timeout(
                "definitely-not-a-tool-xyz",
                "--version",
                Duration::from_millis(500)
            ),
            "not installed"
        );
    }

    #[test]
    fn test_probe_installed_tool_or_skip() {
        let installed = std::process::Command::new("git")
            .arg("--version")
            .output()
            .is_ok();
        let got = probe_tool_with_timeout("git", "--version", TOOL_PROBE_TIMEOUT);
        if installed {
            assert!(got.starts_with("git version"), "unexpected: {got}");
        } else {
            assert_eq!(got, "not installed", "unexpected: {got}");
        }
    }

    #[test]
    fn test_probe_kills_hanging_tool() {
        // `sleep 5` writes nothing and outlives the probe bound: the child
        // must be killed and the probe must report "timed out".
        assert_eq!(
            probe_tool_with_timeout("sleep", "5", Duration::from_millis(300)),
            "timed out"
        );
    }

    #[test]
    fn test_uptime_is_plausible() {
        if let Some(secs) = process_uptime_secs() {
            assert!(secs < 365 * 24 * 3600, "implausible uptime {secs}s");
            assert!(!fmt_uptime(secs).is_empty());
        }
    }

    #[test]
    fn test_disk_usage_of_root_is_sane() {
        if let Some((total, used, avail, pct)) = disk_usage(Path::new("/")) {
            assert!(total >= used, "used > total");
            assert!(avail <= total, "avail > total");
            assert!((0.0..=100.0).contains(&pct), "pct out of range: {pct}");
        }
    }

    #[test]
    fn test_fmt_bytes_and_uptime() {
        assert_eq!(fmt_bytes(0), "0B");
        assert_eq!(fmt_bytes(512), "512B");
        assert_eq!(fmt_bytes(2048), "2.0KiB");
        assert_eq!(fmt_bytes(3 * 1024 * 1024), "3.0MiB");
        assert_eq!(fmt_uptime(59), "59s");
        assert_eq!(fmt_uptime(125), "2m 5s");
        assert_eq!(fmt_uptime(3600 + 60 + 1), "1h 1m 1s");
        assert_eq!(fmt_uptime(90061), "1d 1h 1m");
    }

    #[test]
    fn test_newest_quota_exhausted_picks_latest() {
        let t0 = chrono::Utc::now();
        let rows: Vec<(JobStatus, DateTime<Utc>)> = vec![
            (JobStatus::Done, t0),
            (JobStatus::QuotaExhausted, t0 - chrono::Duration::hours(5)),
            (JobStatus::QuotaExhausted, t0 - chrono::Duration::hours(2)),
            (JobStatus::Failed, t0),
        ];
        let got = newest_quota_exhausted(&rows).expect("a quota job exists");
        assert_eq!(got, t0 - chrono::Duration::hours(2));
        assert!(newest_quota_exhausted(&rows[..1]).is_none());
        assert!(newest_quota_exhausted(&[]).is_none());
    }

    #[test]
    fn test_cred_presence_shape() {
        // Must not panic on any home; when credentials are present the
        // credential file should carry an mtime.
        let (present, mtime) = cred_presence();
        if present {
            let _ = mtime; // shape only; fs may hide mtimes
        }
    }

    #[test]
    fn test_run_smoke() {
        // Throwaway state root so the real job DB is never touched.
        let tmp = std::env::temp_dir().join(format!("agent-run-info-test-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&tmp);
        std::fs::create_dir_all(&tmp).expect("create temp state root");

        let config = Config {
            state_root: tmp.clone(),
            ..Default::default()
        };

        let out = run(&config, &InfoArgs {}).expect("info must never fail");
        for key in [
            "server",
            "config",
            "capacity",
            "disk",
            "auth",
            "toolchains",
            "sandbox",
            "instructions",
        ] {
            assert!(out.data.get(key).is_some(), "missing data section {key}");
        }
        assert!(out.stdout_lines.iter().any(|l| l == "server"));
        assert!(out.stdout_lines.iter().any(|l| l == "toolchains"));
        assert!(out.stdout_lines.iter().any(|l| l == "instructions"));
        assert!(out.data["server"]["version"].is_string());
        assert!(out.data["capacity"]["total_jobs"].is_u64());
        assert!(out.data["capacity"]["by_status"].is_object());
        assert!(out.data["auth"]["present"].is_boolean());
        assert!(out.data["toolchains"].get("git").is_some());
        assert!(out.data["instructions"]["state"].is_string());
        assert!(out.data["config"]["compaction"]["auto"].is_boolean());
        assert!(out.data["config"]["compaction"]["before_retry"].is_boolean());
        assert!(out.exit_code == 0);

        let _ = std::fs::remove_dir_all(&tmp);
    }

    #[test]
    fn test_instructions_section_reflects_file_state() {
        // Loaded: a temp file at the configured path reports state + size and
        // never the contents.
        let dir = std::env::temp_dir().join(format!(
            "agent-run-instr-section-test-{}",
            std::process::id()
        ));
        let _ = std::fs::remove_dir_all(&dir);
        std::fs::create_dir_all(&dir).expect("create temp dir");

        let file = dir.join("global.md");
        std::fs::write(&file, "rule one\nrule two\n").expect("write instructions file");

        std::env::set_var(crate::core::instructions::INSTRUCTIONS_FILE_ENV, &file);
        let (data, lines) = instructions_section(None);
        assert_eq!(data["state"], "loaded");
        assert_eq!(data["path"], file.to_string_lossy().as_ref());
        assert!(data["size_bytes"].is_u64());
        assert!(data.get("limit_bytes").is_none());
        let text = format!("{data:?}");
        assert!(!text.contains("rule one"), "must not leak contents: {text}");
        assert!(lines.iter().any(|l| l.contains("loaded")), "{lines:?}");

        // Antigravity engine reports its proven rule-file limit alongside size.
        let (agy_data, agy_lines) = instructions_section(Some("antigravity"));
        assert_eq!(
            agy_data["limit_bytes"],
            crate::engine::antigravity::RULE_FILE_MAX_BYTES as u64
        );
        assert!(
            agy_lines.iter().any(|l| l.contains("limit 24000 bytes")),
            "{agy_lines:?}"
        );

        // Missing: configured env var pointing at a non-existent path.
        let missing = dir.join("nope.md");
        std::env::set_var(crate::core::instructions::INSTRUCTIONS_FILE_ENV, &missing);
        let (data, _) = instructions_section(None);
        assert_eq!(data["state"], "missing");

        // Unreadable: a directory at the configured path.
        std::env::set_var(crate::core::instructions::INSTRUCTIONS_FILE_ENV, &dir);
        let (data, _) = instructions_section(None);
        assert_eq!(data["state"], "unreadable");
        assert!(data["reason"].is_string());

        std::env::remove_var(crate::core::instructions::INSTRUCTIONS_FILE_ENV);
        let _ = std::fs::remove_dir_all(&dir);
    }
}
