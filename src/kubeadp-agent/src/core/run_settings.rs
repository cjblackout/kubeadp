// Copyright Contributors to the kubeadp project

//! Per-run engine settings materialization for jobs and sessions.
//!
//! Writes resolved `skills`, `mcp_servers`, and `instructions` from the unified
//! per-run payload ([`crate::core::run_creds::StoredRunSettings`]) using each
//! engine's real configuration surface:
//!
//! - **opencode**: merges into `OPENCODE_CONFIG_CONTENT` (never overwrites
//!   `OPENCODE_CONFIG`, preserving the agent's providers and models).
//! - **claude-code**: passes `--mcp-config <file>`, `--append-system-prompt`,
//!   and `--plugin-dir <dir>` (never changes `CLAUDE_CONFIG_DIR`, preserving
//!   sign-in, transcripts, hooks, and settings).
//! - **antigravity**: prepares a per-run `HOME` via
//!   [`prepare_antigravity_run_home`] linking/copying sign-in state and writes
//!   `.gemini/config/mcp_config.json`, `.gemini/GEMINI.md`, and
//!   `.gemini/skills/<name>`.
//!
//! Every generated file that may hold expanded `${NAME}` secret values is
//! written inside the run's in-memory `creds_dir` (`access_root()/{jobs|sessions}/{id}/creds/settings/`)
//! with mode `0600`, so secrets never touch the persistent `job-data`/`session-data`
//! directories or the worktree, and are removed automatically when the run ends.
//!
//! Contexts are NOT handled here: jobs use `core/contexts.rs` (`JobContexts`).

use std::collections::BTreeMap;
use std::fs;
use std::os::unix::fs::PermissionsExt;
use std::path::{Component, Path, PathBuf};

use anyhow::{bail, Context, Result};

use crate::core::run_creds::{RunMCPServerEntry, StoredRunSettings};

/// Subdirectory inside the in-memory per-run `creds_dir` holding materialized
/// settings files (including any file with expanded MCP secret env values).
pub const RUN_SETTINGS_SUBDIR: &str = "settings";

/// CLI flags, environment overrides, and file paths produced by
/// [`materialize_run_settings`].
#[derive(Debug, Clone, Default)]
pub struct MaterializedRunSettings {
    /// Extra environment variables to pass to the engine (e.g.
    /// `OPENCODE_CONFIG_CONTENT` for OpenCode, `HOME` for Antigravity).
    pub env: Vec<(String, String)>,
    /// Extra CLI arguments to pass to the engine (e.g. `--mcp-config`,
    /// `--append-system-prompt`, `--plugin-dir` for Claude Code).
    pub args: Vec<String>,
    /// Directory inside the in-memory `creds_dir` containing generated files.
    pub settings_dir: PathBuf,
    /// Directories that must be writable inside the sandbox (e.g. Antigravity's
    /// per-run `HOME` so the CLI, npm, and git can write there).
    pub rw_dirs: Vec<PathBuf>,
    /// Files/directories that should be read-only inside the sandbox to protect
    /// generated instructions, skills, and MCP configuration.
    pub ro_paths: Vec<PathBuf>,
    /// Optional MCP config file path (mode `0600`, inside `settings_dir`).
    pub mcp_config_path: Option<PathBuf>,
    /// Optional instructions file path (inside `settings_dir` or `HOME/.gemini`).
    pub instructions_path: Option<PathBuf>,
    /// Skill directories written for this run.
    pub skill_dirs: Vec<PathBuf>,
}

/// Validates that a skill name or `names` entry is a single normal path
/// component (no empty string, `.`, `..`, `/`, `\`, or NUL byte).
pub fn validate_plain_segment(name: &str, label: &str) -> Result<()> {
    if name.is_empty()
        || name == "."
        || name == ".."
        || name.contains('/')
        || name.contains('\\')
        || name.contains('\0')
    {
        bail!("invalid {label} '{name}': must be a plain name without '/', '\\', or '..'");
    }
    let mut comps = Path::new(name).components();
    match (comps.next(), comps.next()) {
        (Some(Component::Normal(_)), None) => Ok(()),
        _ => bail!("invalid {label} '{name}': must be a single path segment"),
    }
}

/// Canonicalizes engine names to one of `opencode`, `claude-code`, `antigravity`.
pub fn normalize_engine(engine: &str) -> &str {
    let trimmed = engine.trim();
    if trimmed.eq_ignore_ascii_case("opencode") {
        "opencode"
    } else if trimmed.eq_ignore_ascii_case("claude")
        || trimmed.eq_ignore_ascii_case("claude-code")
        || trimmed.eq_ignore_ascii_case("claudecode")
    {
        "claude-code"
    } else if trimmed.eq_ignore_ascii_case("antigravity") || trimmed.eq_ignore_ascii_case("agy") {
        "antigravity"
    } else {
        trimmed
    }
}

/// Expands `${VAR}` placeholders in MCP server env values using the run's
/// loaded credentials so secrets never need to be stored in specs.
fn expand_cred_env(raw: &str, cred_env: &BTreeMap<String, String>) -> String {
    let mut out = String::with_capacity(raw.len());
    let mut rest = raw;
    while let Some(start) = rest.find("${") {
        out.push_str(&rest[..start]);
        let after = &rest[start + 2..];
        if let Some(end) = after.find('}') {
            let key = &after[..end];
            if let Some(val) = cred_env.get(key) {
                out.push_str(val);
            } else {
                out.push_str(&rest[start..start + 2 + end + 1]);
            }
            rest = &after[end + 1..];
        } else {
            out.push_str(&rest[start..]);
            rest = "";
        }
    }
    out.push_str(rest);
    out
}

fn write_file_0600(path: &Path, content: &[u8]) -> Result<()> {
    if let Some(parent) = path.parent() {
        fs::create_dir_all(parent)
            .with_context(|| format!("create parent dir '{}'", parent.display()))?;
    }
    fs::write(path, content).with_context(|| format!("write '{}'", path.display()))?;
    fs::set_permissions(path, fs::Permissions::from_mode(0o600))
        .with_context(|| format!("chmod 0600 '{}'", path.display()))?;
    Ok(())
}

fn write_json_0600(path: &Path, value: &serde_json::Value) -> Result<()> {
    let body = serde_json::to_string_pretty(value).context("encode json")?;
    write_file_0600(path, body.as_bytes())
}

fn resolve_mcp_command(
    entry: &RunMCPServerEntry,
    cred_env: &BTreeMap<String, String>,
) -> Option<(Vec<String>, BTreeMap<String, String>)> {
    let mut env = BTreeMap::new();
    for (k, v) in &entry.env {
        env.insert(k.clone(), expand_cred_env(v, cred_env));
    }
    let srv = crate::worker::mcp_servers::MCPServer {
        name: entry.name.clone(),
        package: entry.package.clone(),
        args: entry.args.clone(),
        env: env.clone(),
    };
    let cmd = crate::worker::mcp_servers::command_for(&srv)?;
    Some((cmd, env))
}

/// Deep-merges `overlay` JSON object into `base` (arrays of strings are
/// concatenated with deduplication; objects are merged recursively).
pub fn merge_json_values(base: &mut serde_json::Value, overlay: serde_json::Value) {
    match (base, overlay) {
        (serde_json::Value::Object(b), serde_json::Value::Object(o)) => {
            for (k, v) in o {
                match b.get_mut(&k) {
                    Some(existing) => merge_json_values(existing, v),
                    None => {
                        b.insert(k, v);
                    }
                }
            }
        }
        (serde_json::Value::Array(b), serde_json::Value::Array(o)) => {
            for item in o {
                if !b.contains(&item) {
                    b.push(item);
                }
            }
        }
        (slot, v) => {
            *slot = v;
        }
    }
}

/// Merges `extra_args` into `target_args` without duplicating `--mcp-config` or
/// `--append-system-prompt-file`. If `--append-system-prompt <text>` is already
/// present on `target_args`, its text is moved into the instructions file so
/// nothing long or sensitive stays on the command line.
pub fn merge_claude_cli_args(target_args: &mut Vec<String>, extra_args: &[String]) {
    let mut i = 0;
    while i < extra_args.len() {
        let flag = &extra_args[i];
        if flag == "--append-system-prompt-file" && i + 1 < extra_args.len() {
            let file_path = &extra_args[i + 1];
            let mut prefix_parts = Vec::new();
            // Move any existing inline --append-system-prompt text into the file.
            while let Some(pos) = target_args
                .iter()
                .position(|a| a == "--append-system-prompt")
            {
                if pos + 1 < target_args.len() {
                    prefix_parts.push(target_args.remove(pos + 1));
                }
                target_args.remove(pos);
            }
            // Merge any existing --append-system-prompt-file contents into the new file.
            if let Some(pos) = target_args
                .iter()
                .position(|a| a == "--append-system-prompt-file")
            {
                if pos + 1 < target_args.len() {
                    let prev_file = target_args.remove(pos + 1);
                    if let Ok(prev_text) = fs::read_to_string(&prev_file) {
                        if !prev_text.trim().is_empty() {
                            prefix_parts.push(prev_text);
                        }
                    }
                }
                target_args.remove(pos);
            }
            if !prefix_parts.is_empty() {
                let run_text = fs::read_to_string(file_path).unwrap_or_default();
                prefix_parts.push(run_text);
                let _ = write_file_0600(Path::new(file_path), prefix_parts.join("\n\n").as_bytes());
            }
            target_args.push(flag.clone());
            target_args.push(file_path.clone());
            i += 2;
            continue;
        }
        if flag == "--mcp-config" && i + 1 < extra_args.len() {
            let new_path = &extra_args[i + 1];
            if let Some(pos) = target_args.iter().position(|a| a == "--mcp-config") {
                if pos + 1 < target_args.len() {
                    // Merge JSON contents from both configs into the new file.
                    let existing_raw = &target_args[pos + 1];
                    let existing_doc = fs::read_to_string(existing_raw)
                        .ok()
                        .and_then(|s| serde_json::from_str::<serde_json::Value>(&s).ok())
                        .or_else(|| serde_json::from_str::<serde_json::Value>(existing_raw).ok());
                    let new_doc = fs::read_to_string(new_path)
                        .ok()
                        .and_then(|s| serde_json::from_str::<serde_json::Value>(&s).ok());
                    if let (Some(mut base), Some(overlay)) = (existing_doc, new_doc) {
                        merge_json_values(&mut base, overlay);
                        if write_json_0600(Path::new(new_path), &base).is_ok() {
                            target_args[pos + 1] = new_path.clone();
                            i += 2;
                            continue;
                        }
                    }
                }
            }
            target_args.push(flag.clone());
            target_args.push(new_path.clone());
            i += 2;
            continue;
        }
        target_args.push(flag.clone());
        i += 1;
    }
}

/// Materializes `settings` into the in-memory `creds_dir/settings/` directory
/// using each engine's real configuration mechanism.
pub fn materialize_run_settings(
    engine_raw: &str,
    creds_dir: &Path,
    base_home: &Path,
    settings: &StoredRunSettings,
    run_cred_env: &[(String, String)],
    existing_opencode_config_content: Option<&str>,
) -> Result<MaterializedRunSettings> {
    let engine = normalize_engine(engine_raw);
    match engine {
        "opencode" | "claude-code" | "antigravity" => {}
        other => {
            if !settings.skills.is_empty() {
                bail!("engine '{other}' does not support field 'skills'");
            }
            if !settings.mcp_servers.is_empty() {
                bail!("engine '{other}' does not support field 'mcpServers'");
            }
            if !settings.instructions.is_empty() {
                bail!("engine '{other}' does not support field 'instructions'");
            }
        }
    }

    let settings_dir = creds_dir.join(RUN_SETTINGS_SUBDIR);
    fs::create_dir_all(&settings_dir)
        .with_context(|| format!("create settings dir '{}'", settings_dir.display()))?;
    fs::set_permissions(&settings_dir, fs::Permissions::from_mode(0o700))
        .with_context(|| format!("chmod 0700 '{}'", settings_dir.display()))?;

    let cred_map: BTreeMap<String, String> = run_cred_env.iter().cloned().collect();

    // Validate all skill names and entries before touching the filesystem.
    for s in &settings.skills {
        validate_plain_segment(&s.name, "skill name")?;
        if let Some(ref git_src) = s.git {
            for n in &git_src.names {
                validate_plain_segment(n, "skill entry name")?;
            }
        }
    }

    // Fetch git skill sources into engine-appropriate directory inside settings_dir.
    let mut skill_dirs = Vec::new();
    let skills_root = match engine {
        "claude-code" => settings_dir.join("plugin-skills").join("skills"),
        "antigravity" => settings_dir.join("agy-home").join(".gemini").join("skills"),
        _ => settings_dir.join("skills"),
    };
    if !settings.skills.is_empty() {
        fs::create_dir_all(&skills_root)
            .with_context(|| format!("create skills root '{}'", skills_root.display()))?;
        for s in &settings.skills {
            let Some(ref git_src) = s.git else {
                continue;
            };
            let dest = skills_root.join(&s.name);
            let scratch = tempfile::tempdir().context("create skill git scratch dir")?;
            crate::core::contexts::fetch_git_source_to(&dest, git_src, scratch.path())
                .with_context(|| {
                    format!(
                        "engine '{engine}' field 'skills': fetch git skill '{}'",
                        s.name
                    )
                })?;
            if git_src.names.is_empty() {
                skill_dirs.push(dest);
            } else {
                for n in &git_src.names {
                    skill_dirs.push(dest.join(n));
                }
            }
        }
    }

    // Join instructions in order (agent, project, run).
    let combined_instructions = settings
        .instructions
        .iter()
        .filter(|e| !e.content.is_empty())
        .map(|e| e.content.as_str())
        .collect::<Vec<_>>()
        .join("\n\n");

    let mut out = MaterializedRunSettings {
        settings_dir: settings_dir.clone(),
        skill_dirs,
        ..Default::default()
    };

    match engine {
        "opencode" => {
            let mut overlay = serde_json::Map::new();
            if !combined_instructions.is_empty() {
                let instr_path = settings_dir.join("INSTRUCTIONS.md");
                write_file_0600(&instr_path, combined_instructions.as_bytes())?;
                overlay.insert(
                    "instructions".into(),
                    serde_json::json!([instr_path.to_string_lossy().into_owned()]),
                );
                out.instructions_path = Some(instr_path);
            }
            if !out.skill_dirs.is_empty() {
                let paths: Vec<String> = out
                    .skill_dirs
                    .iter()
                    .map(|p| p.to_string_lossy().into_owned())
                    .collect();
                overlay.insert("skills".into(), serde_json::json!({ "paths": paths }));
            }
            if !settings.mcp_servers.is_empty() {
                let mut mcp_map = serde_json::Map::new();
                for entry in &settings.mcp_servers {
                    if let Some((cmd, env)) = resolve_mcp_command(entry, &cred_map) {
                        mcp_map.insert(
                            entry.name.clone(),
                            serde_json::json!({
                                "type": "local",
                                "command": cmd,
                                "environment": env,
                            }),
                        );
                    }
                }
                if !mcp_map.is_empty() {
                    overlay.insert("mcp".into(), serde_json::Value::Object(mcp_map));
                }
            }
            if !overlay.is_empty() {
                let mut merged = existing_opencode_config_content
                    .and_then(|s| serde_json::from_str::<serde_json::Value>(s).ok())
                    .unwrap_or_else(|| serde_json::Value::Object(serde_json::Map::new()));
                merge_json_values(&mut merged, serde_json::Value::Object(overlay));
                let encoded = serde_json::to_string(&merged).context("encode opencode overlay")?;
                out.env.push(("OPENCODE_CONFIG_CONTENT".into(), encoded));
            }
        }
        "claude-code" => {
            if !combined_instructions.is_empty() {
                let instr_path = settings_dir.join("CLAUDE_APPEND.md");
                write_file_0600(&instr_path, combined_instructions.as_bytes())?;
                out.args.push("--append-system-prompt-file".into());
                out.args.push(instr_path.to_string_lossy().into_owned());
                out.ro_paths.push(instr_path.clone());
                out.instructions_path = Some(instr_path);
            }
            if !out.skill_dirs.is_empty() {
                let plugin_dir = settings_dir.join("plugin-skills");
                out.args.push("--plugin-dir".into());
                out.args.push(plugin_dir.to_string_lossy().into_owned());
                out.ro_paths.push(plugin_dir);
            }
            if !settings.mcp_servers.is_empty() {
                let mut mcp_map = serde_json::Map::new();
                for entry in &settings.mcp_servers {
                    if let Some((mut cmd, env)) = resolve_mcp_command(entry, &cred_map) {
                        let program = cmd.remove(0);
                        mcp_map.insert(
                            entry.name.clone(),
                            serde_json::json!({
                                "command": program,
                                "args": cmd,
                                "env": env,
                            }),
                        );
                    }
                }
                let mcp_path = settings_dir.join("mcp.json");
                write_json_0600(&mcp_path, &serde_json::json!({ "mcpServers": mcp_map }))?;
                out.args.push("--mcp-config".into());
                out.args.push(mcp_path.to_string_lossy().into_owned());
                out.ro_paths.push(mcp_path.clone());
                out.mcp_config_path = Some(mcp_path);
            }
        }
        "antigravity" => {
            let mut mcp_map = serde_json::Map::new();
            for entry in &settings.mcp_servers {
                if let Some((mut cmd, env)) = resolve_mcp_command(entry, &cred_map) {
                    let program = cmd.remove(0);
                    mcp_map.insert(
                        entry.name.clone(),
                        serde_json::json!({
                            "command": program,
                            "args": cmd,
                            "env": env,
                        }),
                    );
                }
            }
            let agy = crate::core::antigravity_home::prepare_antigravity_run_home(
                base_home,
                &settings_dir,
                &combined_instructions,
                &mcp_map,
            )?;
            // HOME must be writable so agy, npm (MCP), and git can write there;
            // only the run's generated config/instructions/skills/rules stay read-only.
            out.rw_dirs.push(agy.home.clone());
            out.ro_paths.push(agy.mcp_config_path.clone());
            out.ro_paths.push(agy.instructions_path.clone());
            out.ro_paths.push(agy.skills_dir.clone());
            for rule_file in &agy.rule_files {
                out.ro_paths.push(rule_file.clone());
            }
            if let Some(ref full) = agy.full_instructions_path {
                out.ro_paths.push(full.clone());
            }
            out.mcp_config_path = Some(agy.mcp_config_path);
            out.instructions_path = Some(agy.instructions_path);
            out.env
                .push(("HOME".into(), agy.home.to_string_lossy().into_owned()));
        }
        _ => {}
    }

    Ok(out)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::run_creds::{RunGitSource, RunInstructionEntry, RunSkillEntry};

    #[test]
    fn opencode_merges_into_config_content_without_overwriting_opencode_config() {
        let tmp = tempfile::tempdir().unwrap();
        let settings = StoredRunSettings {
            instructions: vec![RunInstructionEntry {
                origin: "project".into(),
                content: "Project rules".into(),
            }],
            ..Default::default()
        };
        let existing = r#"{"provider":{"existing":true},"instructions":["/etc/base.md"]}"#;
        let res = materialize_run_settings(
            "opencode",
            tmp.path(),
            tmp.path(),
            &settings,
            &[],
            Some(existing),
        )
        .unwrap();
        assert!(!res.env.iter().any(|(k, _)| k == "OPENCODE_CONFIG"));
        let (_, val) = res
            .env
            .iter()
            .find(|(k, _)| k == "OPENCODE_CONFIG_CONTENT")
            .expect("OPENCODE_CONFIG_CONTENT set");
        let parsed: serde_json::Value = serde_json::from_str(val).unwrap();
        assert_eq!(parsed["provider"]["existing"], true);
        let instrs = parsed["instructions"].as_array().unwrap();
        assert_eq!(instrs.len(), 2);
    }

    #[test]
    fn claude_uses_cli_flags_and_preserves_claude_config_dir() {
        let tmp = tempfile::tempdir().unwrap();
        let settings = StoredRunSettings {
            instructions: vec![RunInstructionEntry {
                origin: "project".into(),
                content: "Be strict".into(),
            }],
            ..Default::default()
        };
        let res =
            materialize_run_settings("claude-code", tmp.path(), tmp.path(), &settings, &[], None)
                .unwrap();
        assert!(!res.env.iter().any(|(k, _)| k == "CLAUDE_CONFIG_DIR"));
        let mut argv = vec!["--append-system-prompt".into(), "Base prompt".into()];
        merge_claude_cli_args(&mut argv, &res.args);
        assert!(!argv.iter().any(|a| a == "--append-system-prompt"));
        assert_eq!(
            argv.iter()
                .filter(|a| *a == "--append-system-prompt-file")
                .count(),
            1
        );
        let merged = fs::read_to_string(&argv[1]).unwrap();
        assert!(merged.contains("Base prompt") && merged.contains("Be strict"));
    }

    #[test]
    fn antigravity_creates_isolated_home_linking_signin() {
        let tmp = tempfile::tempdir().unwrap();
        let base_home = tmp.path().join("base-home");
        fs::create_dir_all(base_home.join(".gemini")).unwrap();
        fs::write(base_home.join(".gemini/oauth_creds.json"), "{}").unwrap();
        let creds_dir = tmp.path().join("creds");
        let settings = StoredRunSettings {
            instructions: vec![RunInstructionEntry {
                origin: "project".into(),
                content: "AGY rules".into(),
            }],
            ..Default::default()
        };
        let res =
            materialize_run_settings("antigravity", &creds_dir, &base_home, &settings, &[], None)
                .unwrap();
        let (_, home) = res.env.iter().find(|(k, _)| k == "HOME").unwrap();
        assert!(Path::new(home).join(".gemini/oauth_creds.json").exists());
        assert_eq!(
            fs::read_to_string(Path::new(home).join(".gemini/GEMINI.md")).unwrap(),
            "AGY rules"
        );
    }

    #[test]
    fn rejects_skill_path_traversal() {
        let tmp = tempfile::tempdir().unwrap();
        let bad = StoredRunSettings {
            skills: vec![RunSkillEntry {
                name: "../escape".into(),
                git: Some(RunGitSource {
                    repository: "https://example.com/skills.git".into(),
                    ..Default::default()
                }),
            }],
            ..Default::default()
        };
        assert!(
            materialize_run_settings("opencode", tmp.path(), tmp.path(), &bad, &[], None).is_err()
        );
    }
}
