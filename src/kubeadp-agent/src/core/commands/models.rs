//! `kubeadp-cli worker models` -- list the model names `start --model` accepts, by
//! asking the server's own `antigravity` to print them.
//!
//! The child inherits the server environment (including `HOME`) with the
//! job-runner proxy settings applied (`apply_proxy`), same as a job's antigravity.

use std::io::Read;
use std::process::Command;
use std::time::{Duration, Instant};

use anyhow::{Context, Result};
use serde_json::{json, Value};

use crate::core::args::ModelsArgs;
use crate::core::config::Config;
use crate::core::output::CommandOutput;

/// `antigravity models` is expected to finish quickly; 30 s is generous but
/// guarantees we never hang the caller forever.
const ANTIGRAVITY_MODELS_TIMEOUT: Duration = Duration::from_secs(30);
const POLL_INTERVAL: Duration = Duration::from_millis(50);

/// Cache TTL for a successful `antigravity models` probe.
const MODELS_OK_TTL: Duration = Duration::from_secs(600);
/// Base backoff for transient `antigravity models` probe failures.
const MODELS_FAIL_BASE_BACKOFF: Duration = Duration::from_secs(15);
/// Maximum backoff cap for repeated `antigravity models` probe failures.
const MODELS_FAIL_MAX_BACKOFF: Duration = Duration::from_secs(300);
/// Long probe interval while the engine is signed out.
const MODELS_SIGNED_OUT_TTL: Duration = Duration::from_secs(300);

/// Modification-time snapshot of Antigravity credential files so external
/// sign-in / sign-out in a terminal immediately invalidates the models cache.
#[derive(Debug, Clone, PartialEq, Eq)]
struct CredentialStamp {
    oauth_creds: Option<std::time::SystemTime>,
    oauth_token: Option<std::time::SystemTime>,
    api_key: Option<std::time::SystemTime>,
}

fn file_mtime(path: &std::path::Path) -> Option<std::time::SystemTime> {
    std::fs::metadata(path).ok()?.modified().ok()
}

fn credential_stamp_for_home(home: &std::path::Path) -> CredentialStamp {
    let gemini = home.join(".gemini");
    CredentialStamp {
        oauth_creds: file_mtime(&gemini.join("oauth_creds.json")),
        oauth_token: file_mtime(
            &gemini
                .join("antigravity-cli")
                .join("antigravity-oauth-token"),
        ),
        api_key: file_mtime(&crate::engine::antigravity::antigravity_api_key_path(home)),
    }
}

fn current_credential_stamp() -> CredentialStamp {
    match crate::engine::antigravity::antigravity_auth_home() {
        Some(home) => credential_stamp_for_home(&home),
        None => CredentialStamp {
            oauth_creds: None,
            oauth_token: None,
            api_key: None,
        },
    }
}

/// Public snapshot of the cached `antigravity models` probe state, surfaced in
/// `/api/v1/info` and mirrored into `Agent.status.worker.auth`.
#[derive(Debug, Clone, PartialEq, Eq, serde::Serialize)]
pub struct ModelsProbeState {
    pub signed_out: bool,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub last_error: Option<String>,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub next_try_unix: Option<i64>,
    pub consecutive_failures: u32,
}

#[derive(Clone)]
struct CachedModelsEntry {
    cred_stamp: CredentialStamp,
    expires_at: Instant,
    next_try_unix: i64,
    result: AntigravityModelsResult,
    signed_out: bool,
    last_known_signed_in: Option<bool>,
    last_error: Option<String>,
    consecutive_failures: u32,
}

/// Returns true when `text` indicates the Antigravity CLI is signed out.
pub fn is_signed_out_text(text: &str) -> bool {
    let lower = text.to_ascii_lowercase();
    lower.contains("please sign in")
        || lower.contains("not logged in")
        || lower.contains("unauthenticated")
}

fn unix_now_secs() -> i64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_secs() as i64)
        .unwrap_or(0)
}

/// `antigravity models` prints a progress line first (e.g. "Fetching available
/// models...") and then one line per model: `<id>\t<label>`. Lines without a
/// TAB are not model lines and are dropped; blank lines and CRLF endings are
/// tolerated.
pub fn parse_models(stdout: &str) -> Vec<(String, String)> {
    stdout
        .lines()
        .filter_map(|line| {
            let line = line.trim_end_matches('\r');
            let mut parts = line.splitn(2, '\t');
            let id = parts.next()?.trim();
            let label = parts.next()?.trim();
            if id.is_empty() || label.is_empty() {
                return None;
            }
            Some((id.to_string(), label.to_string()))
        })
        .collect()
}

/// Spawns `<config.antigravity_path> models` (with the job-runner proxy settings
/// applied via `apply_proxy`), waits up to `ANTIGRAVITY_MODELS_TIMEOUT` (killing the
/// child on timeout) and returns `(stdout, trimmed stderr)`. Fails (never
/// panics) on spawn failure, timeout, or non-zero exit, including the trimmed
/// stderr in the error text.
type AntigravityModelsResult = Result<(String, String), String>;
type AntigravityModelsCacheMap = std::collections::HashMap<std::path::PathBuf, CachedModelsEntry>;

static ANTIGRAVITY_MODELS_FLIGHT: std::sync::OnceLock<std::sync::Mutex<()>> =
    std::sync::OnceLock::new();
static ANTIGRAVITY_MODELS_CACHE: std::sync::OnceLock<std::sync::Mutex<AntigravityModelsCacheMap>> =
    std::sync::OnceLock::new();

/// Clears the cached `antigravity models` probe results so the next call probes
/// immediately (e.g. right after sign-in or credential update).
pub fn invalidate_antigravity_models_cache() {
    if let Some(cache) = ANTIGRAVITY_MODELS_CACHE.get() {
        cache.lock().unwrap_or_else(|e| e.into_inner()).clear();
    }
}

/// Returns the most recent cached probe state for `antigravity_path`, if any.
pub fn antigravity_models_probe_state(path: &std::path::Path) -> Option<ModelsProbeState> {
    let cache = ANTIGRAVITY_MODELS_CACHE.get()?;
    let guard = cache.lock().unwrap_or_else(|e| e.into_inner());
    let entry = guard.get(path)?;
    Some(ModelsProbeState {
        signed_out: entry.signed_out,
        last_error: entry.last_error.clone(),
        next_try_unix: Some(entry.next_try_unix),
        consecutive_failures: entry.consecutive_failures,
    })
}

/// Returns the last definitively known signed-in state for the current
/// credential files, if any. Transient probe failures leave this unchanged.
pub fn antigravity_last_known_signed_in(path: &std::path::Path) -> Option<bool> {
    let cache = ANTIGRAVITY_MODELS_CACHE.get()?;
    let guard = cache.lock().unwrap_or_else(|e| e.into_inner());
    let entry = guard.get(path)?;
    if entry.cred_stamp != current_credential_stamp() {
        return None;
    }
    entry.last_known_signed_in
}

pub fn run_antigravity_models(config: &Config) -> Result<(String, String)> {
    run_antigravity_models_with_stamp(config, current_credential_stamp())
}

fn run_antigravity_models_with_stamp(
    config: &Config,
    cred_stamp: CredentialStamp,
) -> Result<(String, String)> {
    let key = config.antigravity_path.clone();
    let now = Instant::now();
    {
        let cache = ANTIGRAVITY_MODELS_CACHE
            .get_or_init(|| std::sync::Mutex::new(std::collections::HashMap::new()))
            .lock()
            .unwrap_or_else(|e| e.into_inner());
        if let Some(entry) = cache.get(&key) {
            if entry.cred_stamp == cred_stamp && entry.expires_at > now {
                return entry.result.clone().map_err(|e| anyhow::anyhow!("{e}"));
            }
        }
    }
    let _flight = ANTIGRAVITY_MODELS_FLIGHT
        .get_or_init(|| std::sync::Mutex::new(()))
        .lock()
        .unwrap_or_else(|e| e.into_inner());
    let now = Instant::now();
    let (prev_failures, prev_signed_in) = {
        let cache = ANTIGRAVITY_MODELS_CACHE
            .get_or_init(|| std::sync::Mutex::new(std::collections::HashMap::new()))
            .lock()
            .unwrap_or_else(|e| e.into_inner());
        if let Some(entry) = cache.get(&key) {
            if entry.cred_stamp == cred_stamp {
                if entry.expires_at > now {
                    return entry.result.clone().map_err(|e| anyhow::anyhow!("{e}"));
                }
                (entry.consecutive_failures, entry.last_known_signed_in)
            } else {
                (0, None)
            }
        } else {
            (0, None)
        }
    };
    let res = run_antigravity_models_uncached(config);
    let now = Instant::now();
    let unix_now = unix_now_secs();
    let entry = match &res {
        Ok((stdout, stderr)) => {
            if is_signed_out_text(stdout) || is_signed_out_text(stderr) {
                let failures = prev_failures.saturating_add(1);
                let ttl = MODELS_SIGNED_OUT_TTL;
                CachedModelsEntry {
                    cred_stamp,
                    expires_at: now + ttl,
                    next_try_unix: unix_now + ttl.as_secs() as i64,
                    result: Ok((stdout.clone(), stderr.clone())),
                    signed_out: true,
                    last_known_signed_in: Some(false),
                    last_error: Some("signed out".to_string()),
                    consecutive_failures: failures,
                }
            } else {
                let ttl = MODELS_OK_TTL;
                CachedModelsEntry {
                    cred_stamp,
                    expires_at: now + ttl,
                    next_try_unix: unix_now + ttl.as_secs() as i64,
                    result: Ok((stdout.clone(), stderr.clone())),
                    signed_out: false,
                    last_known_signed_in: Some(true),
                    last_error: None,
                    consecutive_failures: 0,
                }
            }
        }
        Err(e) => {
            let err_str = e.to_string();
            let signed_out = is_signed_out_text(&err_str);
            let failures = prev_failures.saturating_add(1);
            let ttl = if signed_out {
                MODELS_SIGNED_OUT_TTL
            } else {
                crate::worker::supervisor::calculate_backoff_with_jitter(
                    MODELS_FAIL_BASE_BACKOFF,
                    failures,
                    MODELS_FAIL_MAX_BACKOFF,
                )
            };
            CachedModelsEntry {
                cred_stamp,
                expires_at: now + ttl,
                next_try_unix: unix_now + ttl.as_secs() as i64,
                result: Err(err_str.clone()),
                signed_out,
                last_known_signed_in: if signed_out {
                    Some(false)
                } else {
                    prev_signed_in
                },
                last_error: Some(err_str),
                consecutive_failures: failures,
            }
        }
    };
    ANTIGRAVITY_MODELS_CACHE
        .get_or_init(|| std::sync::Mutex::new(std::collections::HashMap::new()))
        .lock()
        .unwrap_or_else(|e| e.into_inner())
        .insert(key, entry);
    res
}

fn run_antigravity_models_uncached(config: &Config) -> Result<(String, String)> {
    let antigravity = config.antigravity_path.to_string_lossy().to_string();
    let mut cmd = Command::new(&config.antigravity_path);
    cmd.arg("models")
        .stdin(std::process::Stdio::null())
        .stdout(std::process::Stdio::piped())
        .stderr(std::process::Stdio::piped());
    #[cfg(unix)]
    {
        use std::os::unix::process::CommandExt;
        // Put the child in its own process group so a timeout kills the entire
        // tree rather than leaving grandchildren spinning.
        unsafe {
            cmd.pre_exec(|| {
                libc::setpgid(0, 0);
                Ok(())
            });
        }
    }
    crate::core::proxy::apply_proxy(&mut cmd, Some(config), None);
    let mut child = crate::core::spawn::spawn_command_tracked(&mut cmd, "`antigravity models`")
        .with_context(|| format!("failed to spawn `{antigravity} models`"))?;
    let child_pid = child.id();
    // Register the child so the in-server zombie reaper (PID 1) can never
    // steal this helper's exit status between the `try_wait()` polls; on the
    // rare TOCTOU ECHILD the status is handed back from the reaper's stash.
    let tracked = crate::core::reaper::TrackedChild::new(child_pid);
    let mut stdout_pipe = child.stdout.take().context("piped stdout")?;
    let mut stderr_pipe = child.stderr.take().context("piped stderr")?;

    let deadline = Instant::now() + ANTIGRAVITY_MODELS_TIMEOUT;
    let (status, timed_out) = loop {
        // Recover an ECHILD (the reaper won the TOCTOU race) into its stashed
        // exit status; a genuine wait error still propagates unchanged.
        let poll_status = match child.try_wait() {
            Ok(status) => status,
            Err(e) => match tracked.recover_echild(&e) {
                Some(status) => Some(status),
                None => {
                    #[cfg(unix)]
                    let _ = crate::core::commands::kill::send_signal(child_pid, "KILL");
                    let _ = child.kill();
                    let _ = child.wait();
                    return Err(anyhow::anyhow!("`antigravity models` wait: {e}"));
                }
            },
        };
        match poll_status {
            Some(status) => break (Some(status), false),
            None => {
                if Instant::now() >= deadline {
                    #[cfg(unix)]
                    unsafe {
                        libc::kill(-(child_pid as libc::pid_t), libc::SIGKILL);
                    }
                    let _ = child.kill();
                    let _ = child.wait();
                    break (None, true);
                }
                std::thread::sleep(POLL_INTERVAL);
            }
        }
    };

    let mut stdout_buf = Vec::new();
    stdout_pipe
        .read_to_end(&mut stdout_buf)
        .context("failed to read `antigravity models` stdout")?;
    let mut stderr_buf = Vec::new();
    stderr_pipe
        .read_to_end(&mut stderr_buf)
        .context("failed to read `antigravity models` stderr")?;
    let stdout = String::from_utf8_lossy(&stdout_buf).to_string();
    let stderr = String::from_utf8_lossy(&stderr_buf).trim().to_string();

    if timed_out {
        anyhow::bail!(
            "`{antigravity} models` timed out after {} s{}",
            ANTIGRAVITY_MODELS_TIMEOUT.as_secs(),
            if stderr.is_empty() {
                String::new()
            } else {
                format!(" (stderr: {stderr})")
            }
        );
    }
    let status =
        status.ok_or_else(|| anyhow::anyhow!("`{antigravity} models` exited unexpectedly"))?;
    if !status.success() {
        anyhow::bail!(
            "`{antigravity} models` exited with code {}: {stderr}",
            crate::core::runner::exit_code_from_status(status)
        );
    }
    Ok((stdout, stderr))
}

pub fn list_antigravity_models(config: &Config) -> Result<Vec<(String, String)>> {
    let (stdout, stderr) = run_antigravity_models(config)?;
    let models = parse_models(&stdout);
    if models.is_empty() {
        anyhow::bail!(
            "`antigravity models` produced no model lines (stderr: {}): {}",
            if stderr.is_empty() {
                "<empty>".to_string()
            } else {
                stderr
            },
            stdout.trim()
        );
    }
    Ok(models)
}

pub fn format_models_output(models: Vec<(String, String)>) -> CommandOutput {
    // Aligned table header: `MODEL  LABEL` (id column width from the data).
    let id_width = models
        .iter()
        .map(|(id, _)| id.chars().count())
        .max()
        .unwrap_or(0)
        .max("MODEL".len());

    let mut output = CommandOutput::new(json!({ "models": [] }));
    output.push_out(format!("{:<id_width$}  LABEL", "MODEL"));
    for (id, label) in &models {
        output.push_out(format!("{id:<id_width$}  {label}"));
    }

    let model_entries: Vec<Value> = models
        .iter()
        .map(|(id, label)| json!({ "id": id, "label": label }))
        .collect();
    output.data["models"] = json!(model_entries);

    output
}

pub fn run(config: &Config, args: &ModelsArgs) -> Result<CommandOutput> {
    let _ = args;
    let models = list_antigravity_models(config)?;
    Ok(format_models_output(models))
}

#[cfg(test)]
mod tests {
    use std::fs;

    use super::*;

    fn write_fake_antigravity(dir: &std::path::Path, script: &str) -> std::path::PathBuf {
        let antigravity = dir.join("antigravity");
        crate::core::spawn::write_executable_script(&antigravity, script).unwrap();
        antigravity
    }

    fn config_with_antigravity(antigravity: std::path::PathBuf) -> Config {
        Config {
            antigravity_path: antigravity,
            claude_code_path: std::path::PathBuf::from("/usr/local/bin/claude"),
            opencode_path: std::path::PathBuf::from("opencode"),
            ..Default::default()
        }
    }

    const SAMPLE: &str =
        "Fetching available models...\ngemini-3.8-flash-low\tGemini 3.8 Flash (Low)\n";

    #[test]
    fn test_parse_models_drops_non_model_lines() {
        let models = parse_models(SAMPLE);
        assert_eq!(
            models,
            vec![(
                "gemini-3.8-flash-low".to_string(),
                "Gemini 3.8 Flash (Low)".to_string()
            )]
        );
    }

    #[test]
    fn test_parse_models_handles_blank_lines_crlf_and_tabless_lines() {
        let sample = "Fetching available models...\r\n\r\nprogress without tab\r\nid-1\tLabel 1\r\n\r\nid-2\tLabel 2\r\n";
        let models = parse_models(sample);
        assert_eq!(
            models,
            vec![
                ("id-1".to_string(), "Label 1".to_string()),
                ("id-2".to_string(), "Label 2".to_string()),
            ]
        );
    }

    #[test]
    fn test_parse_models_no_tab_lines_is_empty() {
        assert!(parse_models("").is_empty());
        assert!(parse_models(SAMPLE.lines().next().unwrap()).is_empty());
        assert!(parse_models("\n\n").is_empty());
    }

    #[test]
    fn test_run_with_fake_antigravity_lists_models() {
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let script = concat!(
            "#!/bin/sh\n",
            "echo 'Fetching available models...'\n",
            "printf 'gemini-3.8-flash-low\\tGemini 3.8 Flash (Low)\\n'\n",
            "printf 'model-a\\tLabel A\\n'\n",
            "\n"
        );
        let antigravity = write_fake_antigravity(temp_dir.path(), script);
        let config = config_with_antigravity(antigravity);

        let output = run(&config, &ModelsArgs {}).unwrap();
        assert_eq!(output.data["models"].as_array().unwrap().len(), 2);
        assert_eq!(output.data["models"][0]["id"], "gemini-3.8-flash-low");
        assert_eq!(output.data["models"][0]["label"], "Gemini 3.8 Flash (Low)");
        assert_eq!(output.data["models"][1]["id"], "model-a");
        assert_eq!(output.data["models"][1]["label"], "Label A");
        assert_eq!(output.exit_code, 0);

        // Aligned table: id column width = longest id (20) + two spaces.
        assert_eq!(output.stdout_lines.len(), 3);
        let header = &output.stdout_lines[0];
        assert!(header.ends_with("LABEL"), "header: {header}");
        assert!(header.starts_with("MODEL"), "header: {header}");
        let first = output.stdout_lines[1].as_str();
        assert_eq!(first, "gemini-3.8-flash-low  Gemini 3.8 Flash (Low)");
        let second = output.stdout_lines[2].as_str();
        assert!(second.starts_with("model-a"));
        assert!(second.ends_with("Label A"));
        // Both labels start at the same column (id width 20 + 2 spaces).
        assert!(first[22..].starts_with("Gemini"));
        assert!(second[22..].starts_with("Label A"));
        for c in second[7..22].chars() {
            assert_eq!(c, ' ');
        }
    }

    #[test]
    fn test_run_with_fake_antigravity_nonzero_exit_errors_with_stderr() {
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let script = "#!/bin/sh\necho 'model fetch failed' >&2\nexit 1\n";
        let antigravity = write_fake_antigravity(temp_dir.path(), script);
        let config = config_with_antigravity(antigravity);

        let err = run(&config, &ModelsArgs {}).unwrap_err();
        let msg = err.to_string();
        assert!(
            msg.contains("model fetch failed"),
            "error should include stderr, got: {msg}"
        );
    }

    #[test]
    fn test_run_with_fake_antigravity_zero_models_errors() {
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let script = "#!/bin/sh\necho 'Fetching available models...'\n";
        let antigravity = write_fake_antigravity(temp_dir.path(), script);
        let config = config_with_antigravity(antigravity);

        let err = run(&config, &ModelsArgs {}).unwrap_err();
        assert!(err.to_string().contains("no model lines"), "got: {}", err);
    }

    #[test]
    fn test_run_applies_config_proxy_env_to_antigravity_child() {
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        // The fake antigravity records the proxy variables it actually sees into an
        // absolutely-pathed file (its own stdout is consumed by
        // run_antigravity_models for the model lines), then prints a model line.
        let env_file = temp_dir.path().join("child.env");
        let script = format!(
            "#!/bin/sh\necho \"HTTPS_PROXY=${{HTTPS_PROXY}}\" > '{env}'\necho \"NO_PROXY=${{NO_PROXY}}\" >> '{env}'\nprintf 'model-a\\tLabel A\\n'\n",
            env = env_file.display()
        );
        let antigravity = write_fake_antigravity(temp_dir.path(), &script);
        let mut config = config_with_antigravity(antigravity);
        config.https_proxy = Some("http://models-proxy:8443".to_string());
        config.no_proxy = Some("corp.local".to_string());

        let output = run(&config, &ModelsArgs {}).unwrap();
        assert_eq!(output.data["models"].as_array().unwrap().len(), 1);
        let child_env = fs::read_to_string(&env_file).unwrap();
        assert!(
            child_env.contains("HTTPS_PROXY=http://models-proxy:8443"),
            "child did not receive HTTPS_PROXY: {child_env}"
        );
        assert!(
            child_env
                .contains("NO_PROXY=corp.local,localhost,127.0.0.1,0.0.0.0,.cluster.local,.svc"),
            "NO_PROXY missing cluster defaults: {child_env}"
        );
    }

    #[test]
    fn test_signed_out_models_probe_is_cached_and_recovers_after_sign_in() {
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let count_file = temp_dir.path().join("invocations.count");
        let signed_out_flag = temp_dir.path().join("signed_out");
        fs::write(&signed_out_flag, "1").unwrap();

        let script = format!(
            concat!(
                "#!/bin/sh\n",
                "n=0\n",
                "if [ -f '{count}' ]; then n=$(cat '{count}'); fi\n",
                "n=$((n + 1))\n",
                "printf '%s' \"$n\" > '{count}'\n",
                "if [ -f '{flag}' ]; then\n",
                "  echo 'Please sign in to continue' >&2\n",
                "  exit 1\n",
                "fi\n",
                "printf 'gemini-pro\\tGemini Pro\\n'\n",
            ),
            count = count_file.display(),
            flag = signed_out_flag.display(),
        );
        let antigravity = write_fake_antigravity(temp_dir.path(), &script);
        let config = config_with_antigravity(antigravity.clone());

        // Repeated calls while signed out must hit the cache instead of
        // spawning a new CLI process on every poll.
        for _ in 0..10 {
            assert!(run_antigravity_models(&config).is_err());
        }
        let count: u32 = fs::read_to_string(&count_file)
            .unwrap()
            .trim()
            .parse()
            .unwrap();
        assert_eq!(
            count, 1,
            "signed-out probe should only invoke CLI once within cache window"
        );

        let state = antigravity_models_probe_state(&antigravity).expect("probe state cached");
        assert!(state.signed_out);
        assert!(state.last_error.is_some());
        assert!(state.next_try_unix.is_some());
        assert_eq!(state.consecutive_failures, 1);

        // Simulate sign-in: clear signed-out marker and invalidate cache.
        fs::remove_file(&signed_out_flag).unwrap();
        invalidate_antigravity_models_cache();

        let (stdout, _) = run_antigravity_models(&config).expect("recovers after sign-in");
        assert!(stdout.contains("gemini-pro"));
        let count_after: u32 = fs::read_to_string(&count_file)
            .unwrap()
            .trim()
            .parse()
            .unwrap();
        assert_eq!(count_after, 2);

        let recovered =
            antigravity_models_probe_state(&antigravity).expect("recovered probe state");
        assert!(!recovered.signed_out);
        assert!(recovered.last_error.is_none());
        assert_eq!(recovered.consecutive_failures, 0);
    }

    #[test]
    fn test_models_ok_ttl_is_ten_minutes_and_cred_mtime_invalidates_cache() {
        use tempfile::tempdir;

        assert_eq!(MODELS_OK_TTL, Duration::from_secs(600));

        let temp_dir = tempdir().unwrap();
        let count_file = temp_dir.path().join("invocations.count");
        let script = format!(
            concat!(
                "#!/bin/sh\n",
                "n=0\n",
                "if [ -f '{count}' ]; then n=$(cat '{count}'); fi\n",
                "n=$((n + 1))\n",
                "printf '%s' \"$n\" > '{count}'\n",
                "printf 'gemini-pro\\tGemini Pro\\n'\n",
            ),
            count = count_file.display(),
        );
        let antigravity = write_fake_antigravity(temp_dir.path(), &script);
        let config = config_with_antigravity(antigravity);

        let home = temp_dir.path().join("home");
        let creds_dir = home.join(".gemini");
        fs::create_dir_all(&creds_dir).unwrap();
        let stamp_none = credential_stamp_for_home(&home);

        // Same credential stamp hits cache.
        run_antigravity_models_with_stamp(&config, stamp_none.clone()).unwrap();
        run_antigravity_models_with_stamp(&config, stamp_none).unwrap();
        let count: u32 = fs::read_to_string(&count_file).unwrap().parse().unwrap();
        assert_eq!(count, 1, "identical credential stamp should hit cache");

        // Creating a credential file (external sign-in) invalidates cache immediately.
        let creds_file = creds_dir.join("oauth_creds.json");
        fs::write(&creds_file, r#"{"refresh_token":"rt-1"}"#).unwrap();
        let stamp_signed_in = credential_stamp_for_home(&home);
        run_antigravity_models_with_stamp(&config, stamp_signed_in.clone()).unwrap();
        let count: u32 = fs::read_to_string(&count_file).unwrap().parse().unwrap();
        assert_eq!(count, 2, "new credential file must invalidate cache");

        // Removing the credential file (external sign-out) invalidates cache immediately.
        fs::remove_file(&creds_file).unwrap();
        let stamp_removed = credential_stamp_for_home(&home);
        run_antigravity_models_with_stamp(&config, stamp_removed).unwrap();
        let count: u32 = fs::read_to_string(&count_file).unwrap().parse().unwrap();
        assert_eq!(count, 3, "removed credential file must invalidate cache");
    }

    #[test]
    fn test_transient_failure_preserves_last_known_signed_in() {
        use tempfile::tempdir;

        let temp_dir = tempdir().unwrap();
        let mode_file = temp_dir.path().join("mode");
        fs::write(&mode_file, "ok").unwrap();
        let script = format!(
            concat!(
                "#!/bin/sh\n",
                "m=$(cat '{mode}')\n",
                "if [ \"$m\" = \"ok\" ]; then\n",
                "  printf 'gemini-pro\\tGemini Pro\\n'\n",
                "  exit 0\n",
                "elif [ \"$m\" = \"transient\" ]; then\n",
                "  echo 'connection reset by peer' >&2\n",
                "  exit 1\n",
                "else\n",
                "  echo 'Please sign in first' >&2\n",
                "  exit 1\n",
                "fi\n",
            ),
            mode = mode_file.display(),
        );
        let antigravity = write_fake_antigravity(temp_dir.path(), &script);
        let config = config_with_antigravity(antigravity.clone());
        let stamp = CredentialStamp {
            oauth_creds: Some(std::time::UNIX_EPOCH),
            oauth_token: None,
            api_key: None,
        };

        // 1. Success records last_known_signed_in = Some(true).
        assert!(run_antigravity_models_with_stamp(&config, stamp.clone()).is_ok());
        {
            let cache = ANTIGRAVITY_MODELS_CACHE.get().unwrap().lock().unwrap();
            let entry = cache.get(&antigravity).unwrap();
            assert_eq!(entry.last_known_signed_in, Some(true));
        }

        // 2. Expire cache and trigger transient error: last_known_signed_in stays Some(true).
        fs::write(&mode_file, "transient").unwrap();
        {
            let mut cache = ANTIGRAVITY_MODELS_CACHE.get().unwrap().lock().unwrap();
            cache.get_mut(&antigravity).unwrap().expires_at =
                Instant::now() - Duration::from_secs(1);
        }
        assert!(run_antigravity_models_with_stamp(&config, stamp.clone()).is_err());
        {
            let cache = ANTIGRAVITY_MODELS_CACHE.get().unwrap().lock().unwrap();
            let entry = cache.get(&antigravity).unwrap();
            assert!(!entry.signed_out);
            assert_eq!(entry.last_known_signed_in, Some(true));
        }

        // 3. Expire cache and trigger explicit signed-out error: last_known_signed_in becomes Some(false).
        fs::write(&mode_file, "signed_out").unwrap();
        {
            let mut cache = ANTIGRAVITY_MODELS_CACHE.get().unwrap().lock().unwrap();
            cache.get_mut(&antigravity).unwrap().expires_at =
                Instant::now() - Duration::from_secs(1);
        }
        assert!(run_antigravity_models_with_stamp(&config, stamp.clone()).is_err());
        {
            let cache = ANTIGRAVITY_MODELS_CACHE.get().unwrap().lock().unwrap();
            let entry = cache.get(&antigravity).unwrap();
            assert!(entry.signed_out);
            assert_eq!(entry.last_known_signed_in, Some(false));
        }

        // 4. Fresh entry (no prior result) with transient error leaves last_known_signed_in = None.
        fs::write(&mode_file, "transient").unwrap();
        invalidate_antigravity_models_cache();
        assert!(run_antigravity_models_with_stamp(&config, stamp).is_err());
        {
            let cache = ANTIGRAVITY_MODELS_CACHE.get().unwrap().lock().unwrap();
            let entry = cache.get(&antigravity).unwrap();
            assert!(!entry.signed_out);
            assert_eq!(entry.last_known_signed_in, None);
        }
    }
}
