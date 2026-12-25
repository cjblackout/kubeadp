// Copyright Contributors to the kubeadp project

//! Shared headless engine preparation and setup-status tracking.
//!
//! Every engine runs its technical first-start preparation through
//! [`crate::engine::Engine::prepare_home`] before a session or job starts.
//! Existing user files are never overwritten: only missing keys are added.
//! Legal terms are never accepted automatically; when an engine requires
//! acceptance that is neither finished in the home directory nor declared by
//! the administrator, [`EngineSetupOutcome::Required`] is returned.

use std::collections::BTreeMap;
use std::fs;
use std::path::Path;
use std::sync::Mutex;

use serde::{Deserialize, Serialize};
use serde_json::{json, Map, Value};

pub use crate::core::config::EngineTerms;

/// High-level setup state reported in `GET /api/v1/info` under `engine_setup`.
#[derive(Debug, Clone, Copy, Serialize, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "lowercase")]
pub enum EngineSetupState {
    Ready,
    Required,
    Blocked,
}

/// Payload mirrored to `Agent.status.conditions[EngineSetupRequired]` by the operator.
#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
pub struct EngineSetupInfo {
    pub state: EngineSetupState,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub reason: Option<String>,
    /// The session that reported this state, or `jobs`.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub run: Option<String>,
}

/// Outcome of running an engine's headless preparation step.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum EngineSetupOutcome {
    /// The engine home is ready to start without interactive prompts.
    Ready,
    /// Administrator action is required before starting the engine.
    Required(String),
}

/// The key of all jobs: they share the engine home of the agent, so the last
/// job that started tells the state for every one.
pub const JOBS_KEY: &str = "jobs";

static SETUP_BY_RUN: Mutex<BTreeMap<String, EngineSetupInfo>> = Mutex::new(BTreeMap::new());

fn state_severity(state: EngineSetupState) -> u8 {
    match state {
        EngineSetupState::Ready => 0,
        EngineSetupState::Required => 1,
        EngineSetupState::Blocked => 2,
    }
}

/// Records the `engine_setup` state of one session, or of the jobs ([`JOBS_KEY`]).
pub fn record_engine_setup_for(run_id: &str, state: EngineSetupState, reason: Option<String>) {
    let mut guard = SETUP_BY_RUN.lock().unwrap_or_else(|e| e.into_inner());
    guard.insert(
        run_id.to_string(),
        EngineSetupInfo {
            state,
            reason,
            run: Some(run_id.to_string()),
        },
    );
}

/// Removes the `engine_setup` entry of a deleted session.
pub fn remove_engine_setup(run_id: &str) {
    let mut guard = SETUP_BY_RUN.lock().unwrap_or_else(|e| e.into_inner());
    guard.remove(run_id);
}

/// Returns the worst `engine_setup` status across all tracked runs
/// (`blocked` > `required` > `ready`), if any.
pub fn current_engine_setup() -> Option<EngineSetupInfo> {
    let guard = SETUP_BY_RUN.lock().unwrap_or_else(|e| e.into_inner());
    guard
        .values()
        .max_by_key(|info| state_severity(info.state))
        .cloned()
}

/// Clears all recorded `engine_setup` entries (primarily for tests).
pub fn clear_engine_setup() {
    let mut guard = SETUP_BY_RUN.lock().unwrap_or_else(|e| e.into_inner());
    guard.clear();
}

use crate::orchestrate::claude_code_config::write_atomic_preserving_mode;

/// Reads an existing JSON file as a map, leaving unreadable, invalid, or
/// non-object files untouched and returning an error naming the file path.
fn read_json_object_or_new(path: &Path) -> Result<Map<String, Value>, String> {
    if !path.exists() {
        return Ok(Map::new());
    }
    let raw = fs::read_to_string(path).map_err(|e| {
        format!(
            "failed to read existing JSON file '{}': {e}",
            path.display()
        )
    })?;
    let val: Value = serde_json::from_str(&raw).map_err(|e| {
        format!(
            "existing JSON file '{}' cannot be parsed: {e}",
            path.display()
        )
    })?;
    match val {
        Value::Object(m) => Ok(m),
        _ => Err(format!(
            "existing JSON file '{}' must contain a JSON object",
            path.display()
        )),
    }
}

/// Inserts only missing keys from `defaults` into the JSON object at `path`.
/// Never overwrites existing keys. If all keys are already present, does not
/// write the file (preserving mtime). An existing file that cannot be read or
/// parsed as a JSON object is left untouched and returns an error.
pub fn merge_missing_json_keys(path: &Path, defaults: &Map<String, Value>) -> Result<bool, String> {
    let mut map = read_json_object_or_new(path)?;

    let mut changed = false;
    for (key, value) in defaults {
        if !map.contains_key(key) {
            map.insert(key.clone(), value.clone());
            changed = true;
        }
    }

    if !changed {
        return Ok(false);
    }

    let serialized = serde_json::to_string_pretty(&Value::Object(map))
        .map_err(|e| format!("failed to serialize '{}': {e}", path.display()))?;
    write_atomic_preserving_mode(path, &serialized)?;
    Ok(true)
}

/// Returns whether Antigravity onboarding is already marked complete in `path`.
fn antigravity_onboarding_complete(path: &Path) -> bool {
    let Ok(raw) = fs::read_to_string(path) else {
        return false;
    };
    let Ok(Value::Object(map)) = serde_json::from_str::<Value>(&raw) else {
        return false;
    };
    if map.get("onboardingComplete") == Some(&Value::Bool(true)) {
        return true;
    }
    map.get("consumerOnboardingComplete") == Some(&Value::Bool(true))
        && map.get("enterpriseOnboardingComplete") == Some(&Value::Bool(true))
}

/// Sets the keys in `values` inside the JSON object at `path`, preserving all
/// other keys. Does not rewrite the file when every key already matches.
fn set_json_keys(path: &Path, values: &Map<String, Value>) -> Result<bool, String> {
    let mut map = read_json_object_or_new(path)?;
    let mut changed = false;
    for (key, value) in values {
        if map.get(key) != Some(value) {
            map.insert(key.clone(), value.clone());
            changed = true;
        }
    }
    if !changed {
        return Ok(false);
    }
    let serialized = serde_json::to_string_pretty(&Value::Object(map))
        .map_err(|e| format!("failed to serialize '{}': {e}", path.display()))?;
    write_atomic_preserving_mode(path, &serialized)?;
    Ok(true)
}

/// Ensures `workdir` is present in `settings.json`'s `trustedWorkspaces` array
/// without removing existing entries or overwriting other keys.
fn ensure_antigravity_trusted_workspace(
    settings_path: &Path,
    workdir: &Path,
) -> Result<(), String> {
    if workdir.as_os_str().is_empty() {
        return Ok(());
    }
    let workdir_str = workdir.to_string_lossy().to_string();
    let mut map = read_json_object_or_new(settings_path)?;

    let already_trusted = map
        .get("trustedWorkspaces")
        .and_then(Value::as_array)
        .is_some_and(|arr| {
            arr.iter().any(|entry| {
                entry.as_str() == Some(workdir_str.as_str())
                    || entry.get("path").and_then(Value::as_str) == Some(workdir_str.as_str())
            })
        });
    if already_trusted {
        return Ok(());
    }

    match map.get_mut("trustedWorkspaces") {
        Some(Value::Array(arr)) => arr.push(json!(workdir_str)),
        _ => {
            map.insert("trustedWorkspaces".to_string(), json!([workdir_str]));
        }
    }
    let serialized = serde_json::to_string_pretty(&Value::Object(map))
        .map_err(|e| format!("failed to serialize '{}': {e}", settings_path.display()))?;
    write_atomic_preserving_mode(settings_path, &serialized)?;
    Ok(())
}

/// Prepares an Antigravity home (per-session state home or agent home for jobs).
///
/// Technical settings (`trustedWorkspaces`) are always ensured without
/// overwriting existing user keys. Legal onboarding (`cache/onboarding.json`)
/// is never written unless `terms.accepted` is `true` or it is already complete
/// in the home directory.
///
/// Data sharing is the settings key `enableTelemetry`, which the program takes
/// as `true` when it is missing: a declaration sets it, without one a missing
/// key becomes `false`.
pub fn prepare_antigravity_home(
    home: &Path,
    workdir: &Path,
    terms: Option<&EngineTerms>,
) -> Result<EngineSetupOutcome, String> {
    let cli_dir = home.join(".gemini").join("antigravity-cli");
    ensure_antigravity_trusted_workspace(&cli_dir.join("settings.json"), workdir)?;

    let mut sharing = Map::new();
    sharing.insert(
        "enableTelemetry".to_string(),
        json!(terms.is_some_and(|t| t.data_sharing)),
    );
    let settings_path = cli_dir.join("settings.json");
    if terms.is_some() {
        set_json_keys(&settings_path, &sharing)?;
    } else {
        merge_missing_json_keys(&settings_path, &sharing)?;
    }

    let onboarding_path = cli_dir.join("cache").join("onboarding.json");
    if antigravity_onboarding_complete(&onboarding_path) {
        return Ok(EngineSetupOutcome::Ready);
    }

    if terms.is_some_and(|t| t.accepted) {
        let mut declared = Map::new();
        declared.insert("onboardingComplete".to_string(), json!(true));
        declared.insert("consumerOnboardingComplete".to_string(), json!(true));
        declared.insert("enterpriseOnboardingComplete".to_string(), json!(true));
        set_json_keys(&onboarding_path, &declared)?;
        return Ok(EngineSetupOutcome::Ready);
    }

    Ok(EngineSetupOutcome::Required(
        "Set spec.engineTerms.accepted to true on the Agent or AgentTemplate to allow Antigravity to start without an interactive terms prompt.".to_string(),
    ))
}

/// Prepares a Claude Code home through the existing idempotent config writer.
pub fn prepare_claude_code_home(
    cfg_path: &Path,
    settings_path: &Path,
    workdir: &Path,
) -> Result<EngineSetupOutcome, String> {
    let workdirs: Vec<&Path> = if workdir.as_os_str().is_empty() {
        Vec::new()
    } else {
        vec![workdir]
    };
    crate::orchestrate::claude_code_config::ensure_claude_config(
        cfg_path,
        settings_path,
        &workdirs,
    )?;
    Ok(EngineSetupOutcome::Ready)
}

/// Prepares an OpenCode home through the existing idempotent config writer.
pub fn prepare_opencode_home(home: &Path) -> Result<EngineSetupOutcome, String> {
    crate::worker::opencode_config::prepare_opencode_home(home)?;
    Ok(EngineSetupOutcome::Ready)
}

/// Returns environment defaults that suppress interactive update/telemetry
/// prompts without overriding values the user already set.
pub fn non_interactive_env_defaults(engine_id: &str) -> &'static [(&'static str, &'static str)] {
    match engine_id {
        "claude-code" => &[
            ("DISABLE_AUTOUPDATER", "1"),
            ("DISABLE_TELEMETRY", "1"),
            ("CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "1"),
        ],
        "opencode" => &[("OPENCODE_DISABLE_AUTOUPDATE", "1")],
        _ => &[],
    }
}

/// Redacts common secret patterns from a single line of terminal output using
/// the crate's shared [`crate::logging::mask_secrets`] helper.
pub fn redact_terminal_line(line: &str) -> String {
    crate::logging::mask_secrets(line)
}

/// Creates the 24x80 terminal model used for startup screen inspection.
pub fn new_startup_parser() -> vt100::Parser {
    vt100::Parser::new(
        std::num::NonZeroU16::new(24).expect("non-zero rows"),
        std::num::NonZeroU16::new(80).expect("non-zero cols"),
        0,
    )
}

/// How long an engine may show its start screens before the session is
/// reported as blocked.
pub const STARTUP_LIMIT: std::time::Duration = std::time::Duration::from_secs(60);

/// Result of evaluating the startup screen safety net on one tick.
#[derive(Debug, Clone, PartialEq, Eq)]
pub enum StartupGateTransition {
    /// Not decided yet.
    Wait,
    /// The start screens are passed; the check ends.
    Passed,
    /// A start screen is still shown at the limit; enter `StartBlocked` once
    /// with the redacted terminal lines as explanation.
    EnterBlocked { lines: Vec<String>, reason: String },
}

/// Whether the terminal shows a selection menu: its footer names the keys to
/// navigate and to select. The cursor sign of the menu is no evidence, the
/// input line of an idle engine has the same.
fn shows_selection_menu(screen: &vt100::Parser) -> bool {
    screen.screen().contents().lines().any(|line| {
        let line = line.to_lowercase();
        line.contains("navigate")
            && ["enter select", "enter to select", "enter to continue"]
                .iter()
                .any(|keys| line.contains(keys))
    })
}

/// Decides whether a session is past the start screens of its engine.
///
/// `signal` is the engine's own answer ([`crate::engine::Engine::past_start_screens`]).
/// Without one, only a selection menu that is still shown at the limit blocks
/// the session: an engine that merely says nothing is not blocked.
pub fn evaluate_startup_gate(
    signal: Option<bool>,
    elapsed: std::time::Duration,
    was_blocked: bool,
    screen: &vt100::Parser,
) -> StartupGateTransition {
    let blocked = match signal {
        Some(true) => return StartupGateTransition::Passed,
        _ if elapsed < STARTUP_LIMIT => return StartupGateTransition::Wait,
        Some(false) => true,
        None => shows_selection_menu(screen),
    };
    if !blocked {
        return StartupGateTransition::Passed;
    }
    if was_blocked {
        return StartupGateTransition::Wait;
    }
    let lines = extract_readable_tail(screen, 12);
    let summary = if lines.is_empty() {
        "the engine did not pass its start screens".to_string()
    } else {
        lines.join(" | ")
    };
    StartupGateTransition::EnterBlocked {
        lines,
        reason: format!("StartBlocked: {summary}"),
    }
}

/// Extracts the last `max_lines` readable, control-character-free, redacted
/// lines from a `vt100` terminal screen model.
pub fn extract_readable_tail(parser: &vt100::Parser, max_lines: usize) -> Vec<String> {
    let screen = parser.screen();
    let (rows, cols) = screen.size();
    let mut lines = Vec::new();
    for row in 0..rows.get() {
        let mut raw = String::new();
        for col in 0..cols.get() {
            if let Some(cell) = screen.cell(row, col) {
                let s = cell.contents();
                if s.is_empty() {
                    raw.push(' ');
                } else {
                    raw.push_str(s);
                }
            }
        }
        let cleaned: String = raw
            .chars()
            .filter(|c| !c.is_control() || *c == ' ')
            .collect();
        let trimmed = cleaned.trim();
        if !trimmed.is_empty() {
            lines.push(redact_terminal_line(trimmed));
        }
    }
    if lines.len() > max_lines {
        lines.split_off(lines.len() - max_lines)
    } else {
        lines
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn unparseable_or_non_object_files_are_preserved_and_return_error() {
        let tmp = tempfile::tempdir().unwrap();
        let corrupt = tmp.path().join("corrupt.json");
        fs::write(&corrupt, "{ not json").unwrap();
        let mut defaults = Map::new();
        defaults.insert("k".to_string(), json!(true));
        let err = merge_missing_json_keys(&corrupt, &defaults).unwrap_err();
        assert!(err.contains(&corrupt.display().to_string()), "err={err}");
        assert_eq!(fs::read_to_string(&corrupt).unwrap(), "{ not json");

        let arr = tmp.path().join("array.json");
        fs::write(&arr, "[1,2,3]").unwrap();
        let err = ensure_antigravity_trusted_workspace(&arr, tmp.path()).unwrap_err();
        assert!(err.contains(&arr.display().to_string()), "err={err}");
        assert_eq!(fs::read_to_string(&arr).unwrap(), "[1,2,3]");
    }

    #[test]
    fn merge_missing_json_keys_preserves_existing_and_mtime() {
        let tmp = tempfile::tempdir().unwrap();
        let path = tmp.path().join("cfg.json");
        fs::write(&path, r#"{"colorScheme":"solarized","custom":42}"#).unwrap();

        let mut defaults = Map::new();
        defaults.insert("colorScheme".to_string(), json!("dark"));
        defaults.insert("onboardingComplete".to_string(), json!(true));

        assert!(merge_missing_json_keys(&path, &defaults).unwrap());
        let parsed: Value = serde_json::from_str(&fs::read_to_string(&path).unwrap()).unwrap();
        assert_eq!(parsed["colorScheme"], "solarized");
        assert_eq!(parsed["custom"], 42);
        assert_eq!(parsed["onboardingComplete"], true);

        let mtime1 = fs::metadata(&path).unwrap().modified().unwrap();
        std::thread::sleep(std::time::Duration::from_millis(20));
        assert!(!merge_missing_json_keys(&path, &defaults).unwrap());
        let mtime2 = fs::metadata(&path).unwrap().modified().unwrap();
        assert_eq!(mtime1, mtime2);
    }

    #[test]
    fn antigravity_requires_declared_terms_when_fresh() {
        let tmp = tempfile::tempdir().unwrap();
        let work = tmp.path().join("work");
        fs::create_dir_all(&work).unwrap();

        let outcome = prepare_antigravity_home(tmp.path(), &work, None).unwrap();
        match outcome {
            EngineSetupOutcome::Required(msg) => {
                assert!(msg.contains("engineTerms.accepted"));
            }
            EngineSetupOutcome::Ready => panic!("expected Required for fresh home without terms"),
        }

        // onboarding.json must NOT have been created.
        assert!(!tmp
            .path()
            .join(".gemini/antigravity-cli/cache/onboarding.json")
            .exists());
        // Technical setting (trustedWorkspaces) IS written.
        let settings: Value = serde_json::from_str(
            &fs::read_to_string(tmp.path().join(".gemini/antigravity-cli/settings.json")).unwrap(),
        )
        .unwrap();
        assert!(settings["trustedWorkspaces"]
            .as_array()
            .unwrap()
            .iter()
            .any(|v| v.as_str() == Some(work.to_string_lossy().as_ref())));
    }

    #[test]
    fn antigravity_prepares_onboarding_when_terms_accepted() {
        let tmp = tempfile::tempdir().unwrap();
        let work = tmp.path().join("work");
        let terms = EngineTerms {
            accepted: true,
            data_sharing: false,
        };
        let outcome = prepare_antigravity_home(tmp.path(), &work, Some(&terms)).unwrap();
        assert_eq!(outcome, EngineSetupOutcome::Ready);

        let onboarding: Value = serde_json::from_str(
            &fs::read_to_string(
                tmp.path()
                    .join(".gemini/antigravity-cli/cache/onboarding.json"),
            )
            .unwrap(),
        )
        .unwrap();
        assert_eq!(onboarding["onboardingComplete"], true);
        assert_eq!(onboarding["consumerOnboardingComplete"], true);
        assert_eq!(onboarding["enterpriseOnboardingComplete"], true);
        // No fabricated data_sharing key written.
        assert!(onboarding.get("dataSharing").is_none());
        assert!(onboarding.get("data_sharing").is_none());
    }

    #[test]
    fn antigravity_declaration_sets_false_onboarding_flags_to_true() {
        let tmp = tempfile::tempdir().unwrap();
        let cache_dir = tmp.path().join(".gemini/antigravity-cli/cache");
        fs::create_dir_all(&cache_dir).unwrap();
        let onboarding_path = cache_dir.join("onboarding.json");
        fs::write(
            &onboarding_path,
            r#"{"onboardingComplete":false,"consumerOnboardingComplete":false,"enterpriseOnboardingComplete":false,"keepMe":"yes"}"#,
        )
        .unwrap();

        let terms = EngineTerms {
            accepted: true,
            data_sharing: false,
        };
        assert_eq!(
            prepare_antigravity_home(tmp.path(), Path::new(""), Some(&terms)).unwrap(),
            EngineSetupOutcome::Ready
        );
        let parsed: Value =
            serde_json::from_str(&fs::read_to_string(&onboarding_path).unwrap()).unwrap();
        assert_eq!(parsed["onboardingComplete"], true);
        assert_eq!(parsed["consumerOnboardingComplete"], true);
        assert_eq!(parsed["enterpriseOnboardingComplete"], true);
        assert_eq!(parsed["keepMe"], "yes");
    }

    #[test]
    fn antigravity_already_completed_home_needs_no_declaration() {
        let tmp = tempfile::tempdir().unwrap();
        let cache_dir = tmp.path().join(".gemini/antigravity-cli/cache");
        fs::create_dir_all(&cache_dir).unwrap();
        fs::write(
            cache_dir.join("onboarding.json"),
            r#"{"onboardingComplete":true}"#,
        )
        .unwrap();
        let outcome = prepare_antigravity_home(tmp.path(), tmp.path(), None).unwrap();
        assert_eq!(outcome, EngineSetupOutcome::Ready);
    }

    #[test]
    fn extract_readable_tail_strips_controls_and_redacts_secrets() {
        let mut parser = new_startup_parser();
        parser.process(
            b"\x1b[2J\x1b[HWelcome prompt\r\nAuthorization: Bearer secret-token-12345\r\nhttps://example.com?token=abc123\r\n",
        );
        let tail = extract_readable_tail(&parser, 5);
        assert_eq!(tail.len(), 3);
        assert_eq!(tail[0], "Welcome prompt");
        assert!(tail[1].contains("[redacted]"), "tail={tail:?}");
        assert!(!tail[1].contains("secret-token-12345"));
        assert!(tail[2].contains("[redacted]"), "tail={tail:?}");
        assert!(!tail[2].contains("abc123"));
    }

    #[test]
    fn claude_code_prepare_preserves_existing_theme_and_adds_missing() {
        let tmp = tempfile::tempdir().unwrap();
        let cfg = tmp.path().join(".claude.json");
        let settings = tmp.path().join(".claude/settings.json");
        let work = tmp.path().join("repo");
        fs::write(&cfg, r#"{"theme":"solarized"}"#).unwrap();

        let outcome = prepare_claude_code_home(&cfg, &settings, &work).unwrap();
        assert_eq!(outcome, EngineSetupOutcome::Ready);

        let doc: Value = serde_json::from_str(&fs::read_to_string(&cfg).unwrap()).unwrap();
        assert_eq!(doc["theme"], "solarized");
        assert_eq!(doc["hasCompletedOnboarding"], true);
        assert_eq!(
            doc["projects"][work.to_string_lossy().as_ref()]["hasTrustDialogAccepted"],
            true
        );
    }

    #[test]
    fn engine_setup_info_round_trips_and_env_defaults_are_non_interactive() {
        clear_engine_setup();
        assert!(current_engine_setup().is_none());

        record_engine_setup_for(
            "default",
            EngineSetupState::Required,
            Some("Accept engine terms first.".to_string()),
        );
        let info = current_engine_setup().expect("recorded setup info");
        assert_eq!(info.state, EngineSetupState::Required);
        assert_eq!(info.reason.as_deref(), Some("Accept engine terms first."));

        let encoded = serde_json::to_value(&info).unwrap();
        assert_eq!(encoded["state"], "required");
        assert_eq!(encoded["reason"], "Accept engine terms first.");

        assert!(non_interactive_env_defaults("claude-code")
            .iter()
            .any(|(k, v)| *k == "DISABLE_AUTOUPDATER" && *v == "1"));
        assert!(non_interactive_env_defaults("opencode")
            .iter()
            .any(|(k, v)| *k == "OPENCODE_DISABLE_AUTOUPDATE" && *v == "1"));
        clear_engine_setup();
    }

    #[test]
    fn engine_setup_reports_worst_state_across_runs_until_removed() {
        clear_engine_setup();
        record_engine_setup_for("sess-ready", EngineSetupState::Ready, None);
        record_engine_setup_for(
            "sess-blocked",
            EngineSetupState::Blocked,
            Some("StartBlocked: unknown screen".to_string()),
        );
        let worst = current_engine_setup().expect("worst info");
        assert_eq!(worst.state, EngineSetupState::Blocked);
        assert_eq!(worst.run.as_deref(), Some("sess-blocked"));

        remove_engine_setup("sess-blocked");
        let after = current_engine_setup().expect("remaining ready info");
        assert_eq!(after.state, EngineSetupState::Ready);
        assert_eq!(after.run.as_deref(), Some("sess-ready"));

        remove_engine_setup("sess-ready");
        assert!(current_engine_setup().is_none());
    }

    #[test]
    fn antigravity_data_sharing_follows_the_declaration_and_is_off_by_default() {
        let home = tempfile::tempdir().unwrap();
        let settings = home.path().join(".gemini/antigravity-cli/settings.json");
        let sharing = || {
            let raw = fs::read_to_string(&settings).unwrap();
            serde_json::from_str::<Value>(&raw).unwrap()["enableTelemetry"].clone()
        };
        let prepare = |terms: Option<EngineTerms>| {
            prepare_antigravity_home(home.path(), Path::new(""), terms.as_ref()).unwrap()
        };
        let declared = |data_sharing| {
            Some(EngineTerms {
                accepted: true,
                data_sharing,
            })
        };

        prepare(None);
        assert_eq!(sharing(), json!(false));
        prepare(declared(true));
        assert_eq!(sharing(), json!(true));
        // Without a declaration a value that is present stays.
        prepare(None);
        assert_eq!(sharing(), json!(true));
        prepare(declared(false));
        assert_eq!(sharing(), json!(false));
    }

    fn screen(text: &str) -> vt100::Parser {
        let mut parser = new_startup_parser();
        parser.process(text.replace('\n', "\r\n").as_bytes());
        parser
    }

    /// Screens recorded from the engines with an empty home.
    const CLAUDE_TRUST: &str = "Trust this folder?\nFiles here can run code without asking.\n❯ No, exit\n  Yes, I trust this folder\nenter to confirm · esc to cancel\n";
    const ANTIGRAVITY_SIGN_IN: &str = "You are currently not signed in.\nSelect login method:\n> 1. Continue with Google\n  2. Use enterprise SSO\n↑/↓ Navigate · enter Select\n";
    const ANTIGRAVITY_IDLE: &str = "Antigravity CLI\n────────\n> \n────────\n? for shortcuts\n";

    #[test]
    fn an_engine_with_a_signal_is_blocked_only_by_the_signal() {
        let trust = screen(CLAUDE_TRUST);
        let half = STARTUP_LIMIT / 2;
        assert_eq!(
            evaluate_startup_gate(Some(false), half, false, &trust),
            StartupGateTransition::Wait
        );
        match evaluate_startup_gate(Some(false), STARTUP_LIMIT, false, &trust) {
            StartupGateTransition::EnterBlocked { lines, reason } => {
                assert!(lines.iter().any(|l| l.contains("Trust this folder?")));
                assert!(reason.starts_with("StartBlocked:"));
            }
            other => panic!("expected EnterBlocked, got {other:?}"),
        }
        // Reported once, and left when the signal comes late.
        assert_eq!(
            evaluate_startup_gate(Some(false), STARTUP_LIMIT * 2, true, &trust),
            StartupGateTransition::Wait
        );
        assert_eq!(
            evaluate_startup_gate(Some(true), STARTUP_LIMIT * 2, true, &trust),
            StartupGateTransition::Passed
        );
    }

    #[test]
    fn an_engine_without_a_signal_is_blocked_only_by_a_menu() {
        assert!(matches!(
            evaluate_startup_gate(None, STARTUP_LIMIT, false, &screen(ANTIGRAVITY_SIGN_IN)),
            StartupGateTransition::EnterBlocked { .. }
        ));
        for idle in [ANTIGRAVITY_IDLE, "", "OpenCode\n"] {
            assert_eq!(
                evaluate_startup_gate(None, STARTUP_LIMIT, false, &screen(idle)),
                StartupGateTransition::Passed
            );
        }
        // The menu was answered in the terminal.
        assert_eq!(
            evaluate_startup_gate(None, STARTUP_LIMIT * 2, true, &screen(ANTIGRAVITY_IDLE)),
            StartupGateTransition::Passed
        );
    }
}
