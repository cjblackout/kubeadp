// Copyright Contributors to the kubeadp project

//! Per-run engine home materialization for jobs and sessions.
//!
//! Writes resolved `contexts`, `skills`, `mcp_servers`, and `instructions` from
//! the unified per-run payload ([`crate::core::run_creds::StoredRunSettings`])
//! into the run's isolated home directory before the engine launches, for all
//! three engines (`opencode`, `claude-code`, `antigravity`).
//!
//! Two concurrent runs on the same agent always receive distinct `run_home`
//! directories so files of different projects never collide or leak.

use std::collections::BTreeMap;
use std::fs;
use std::os::unix::fs::PermissionsExt;
use std::path::{Component, Path, PathBuf};

use anyhow::{bail, Context, Result};

use crate::core::run_creds::{RunMCPServerEntry, StoredRunSettings};

/// Paths and environment overrides produced by [`materialize_run_settings`].
#[derive(Debug, Clone, Default)]
pub struct MaterializedRunSettings {
    /// Extra environment variables to pass to the engine (e.g. `OPENCODE_CONFIG`,
    /// `CLAUDE_CONFIG_DIR`).
    pub env: Vec<(String, String)>,
    /// Engine home directory containing the materialized files.
    pub run_home: PathBuf,
    /// Optional MCP config file path (for engines that accept `--mcp-config`).
    pub mcp_config_path: Option<PathBuf>,
    /// Optional instructions file path.
    pub instructions_path: Option<PathBuf>,
    /// Skill directories written for this run.
    pub skill_dirs: Vec<PathBuf>,
}

/// Validates that a relative context path stays inside `base`.
fn safe_rel_path(rel: &str) -> Result<PathBuf> {
    let clean: PathBuf = Path::new(rel)
        .components()
        .filter(|c| !matches!(c, Component::CurDir))
        .collect();
    if clean.as_os_str().is_empty()
        || !clean
            .components()
            .all(|c| matches!(c, Component::Normal(_)))
        || clean.starts_with(".git")
    {
        bail!("context mount_path '{rel}' must be a relative path below the run workdir");
    }
    Ok(clean)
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

fn write_file_mode(path: &Path, content: &[u8], mode: u32) -> Result<()> {
    if let Some(parent) = path.parent() {
        fs::create_dir_all(parent)
            .with_context(|| format!("create parent dir '{}'", parent.display()))?;
    }
    fs::write(path, content).with_context(|| format!("write '{}'", path.display()))?;
    fs::set_permissions(path, fs::Permissions::from_mode(mode))
        .with_context(|| format!("chmod '{}'", path.display()))?;
    Ok(())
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

fn write_json_atomic(path: &Path, value: &serde_json::Value) -> Result<()> {
    if let Some(parent) = path.parent() {
        fs::create_dir_all(parent)
            .with_context(|| format!("create parent dir '{}'", parent.display()))?;
    }
    let body = serde_json::to_string_pretty(value).context("encode json")?;
    fs::write(path, body).with_context(|| format!("write '{}'", path.display()))?;
    Ok(())
}

fn skills_root_for_engine(engine: &str, run_home: &Path) -> PathBuf {
    match engine {
        "opencode" => run_home.join(".config").join("opencode").join("skills"),
        "claude-code" => run_home.join(".claude").join("skills"),
        "antigravity" => run_home.join(".gemini").join("skills"),
        _ => run_home.join(".kubeadp").join("skills"),
    }
}

/// Materializes `settings` into `run_home` (and mounted context files into
/// `workdir`) for the given engine. Fails with an error naming both engine and
/// field if the engine cannot support a requested field.
pub fn materialize_run_settings(
    engine_raw: &str,
    run_home: &Path,
    workdir: &Path,
    settings: &StoredRunSettings,
    run_cred_env: &[(String, String)],
) -> Result<MaterializedRunSettings> {
    let engine = normalize_engine(engine_raw);
    match engine {
        "opencode" | "claude-code" | "antigravity" => {}
        other => {
            if !settings.files.is_empty() {
                bail!("engine '{other}' does not support field 'contexts'");
            }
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

    fs::create_dir_all(run_home)
        .with_context(|| format!("create run home '{}'", run_home.display()))?;
    let cred_map: BTreeMap<String, String> = run_cred_env.iter().cloned().collect();

    // 1. Context files: mounted files go into workdir/<mount_path>; unnamed
    //    contexts are aggregated into the engine's instructions file.
    let mut inline_context_parts = Vec::new();
    for f in &settings.files {
        if let Some(ref git_src) = f.git {
            if f.mount_path.is_empty() {
                bail!(
                    "engine '{engine}' field 'contexts': git context '{}' requires mount_path",
                    f.name
                );
            }
            let rel = safe_rel_path(&f.mount_path)?;
            let dest = workdir.join(rel);
            let scratch = tempfile::tempdir().context("create git scratch dir")?;
            crate::core::contexts::fetch_git_source_to(&dest, git_src, scratch.path())
                .with_context(|| {
                    format!(
                        "engine '{engine}' field 'contexts': fetch git context '{}'",
                        f.name
                    )
                })?;
            continue;
        }
        let Some(ref stored) = f.stored_path else {
            continue;
        };
        let bytes =
            fs::read(stored).with_context(|| format!("read stored context file '{}'", stored))?;
        if f.mount_path.is_empty() {
            let text = String::from_utf8_lossy(&bytes);
            inline_context_parts.push(format!("<context name=\"{}\">\n{text}\n</context>", f.name));
        } else {
            let rel = safe_rel_path(&f.mount_path)?;
            let dest = workdir.join(rel);
            let mode = f.file_mode.unwrap_or(0o644) & 0o777;
            write_file_mode(&dest, &bytes, mode)?;
        }
    }

    // 2. Skills: fetch each git skill source into the engine's skills directory
    //    inside this run's isolated `run_home`.
    let mut skill_dirs = Vec::new();
    if !settings.skills.is_empty() {
        let sroot = skills_root_for_engine(engine, run_home);
        fs::create_dir_all(&sroot)
            .with_context(|| format!("create skills root '{}'", sroot.display()))?;
        for s in &settings.skills {
            let Some(ref git_src) = s.git else {
                continue;
            };
            let dest = sroot.join(&s.name);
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

    // 3. Instructions + aggregated inline contexts in exact join order.
    let mut combined_parts = Vec::new();
    for entry in &settings.instructions {
        if !entry.content.is_empty() {
            combined_parts.push(entry.content.clone());
        }
    }
    combined_parts.extend(inline_context_parts);
    let combined_instructions = combined_parts.join("\n\n");

    let mut out = MaterializedRunSettings {
        run_home: run_home.to_path_buf(),
        skill_dirs,
        ..Default::default()
    };

    // 4. Write engine-specific configuration into `run_home`.
    match engine {
        "opencode" => {
            let cfg_dir = run_home.join(".config").join("opencode");
            fs::create_dir_all(&cfg_dir)?;
            let mut doc = serde_json::Map::new();

            if !combined_instructions.is_empty() {
                let instr_path = cfg_dir.join("INSTRUCTIONS.md");
                fs::write(&instr_path, &combined_instructions)?;
                doc.insert(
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
                doc.insert("skills".into(), serde_json::json!({ "paths": paths }));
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
                    doc.insert("mcp".into(), serde_json::Value::Object(mcp_map));
                }
            }

            let cfg_path = cfg_dir.join("opencode.json");
            write_json_atomic(&cfg_path, &serde_json::Value::Object(doc))?;
            out.env.push((
                "OPENCODE_CONFIG".into(),
                cfg_path.to_string_lossy().into_owned(),
            ));
            out.mcp_config_path = Some(cfg_path);
        }
        "claude-code" => {
            let cfg_dir = run_home.join(".claude");
            fs::create_dir_all(&cfg_dir)?;
            out.env.push((
                "CLAUDE_CONFIG_DIR".into(),
                cfg_dir.to_string_lossy().into_owned(),
            ));

            if !combined_instructions.is_empty() {
                let instr_path = cfg_dir.join("CLAUDE.md");
                fs::write(&instr_path, &combined_instructions)?;
                out.instructions_path = Some(instr_path);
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
                let mcp_path = cfg_dir.join("mcp.json");
                write_json_atomic(&mcp_path, &serde_json::json!({ "mcpServers": mcp_map }))?;
                out.mcp_config_path = Some(mcp_path);
            }
        }
        "antigravity" => {
            let gem_dir = run_home.join(".gemini");
            let cfg_dir = gem_dir.join("config");
            fs::create_dir_all(&cfg_dir)?;

            if !combined_instructions.is_empty() {
                let instr_path = gem_dir.join("GEMINI.md");
                fs::write(&instr_path, &combined_instructions)?;
                out.instructions_path = Some(instr_path);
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
                let mcp_path = cfg_dir.join("mcp_config.json");
                write_json_atomic(&mcp_path, &serde_json::json!({ "mcpServers": mcp_map }))?;
                out.mcp_config_path = Some(mcp_path);
            }
        }
        _ => {}
    }

    Ok(out)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::run_creds::{RunInstructionEntry, StoredRunFile};

    #[test]
    fn materializes_isolated_homes_for_all_three_engines() {
        let tmp = tempfile::tempdir().unwrap();
        let src_a = tmp.path().join("ctx-a.txt");
        let src_b = tmp.path().join("ctx-b.txt");
        fs::write(&src_a, "project A context").unwrap();
        fs::write(&src_b, "project B context").unwrap();

        let make_settings = |src: &Path, label: &str| StoredRunSettings {
            files: vec![StoredRunFile {
                name: format!("ctx-{label}"),
                mount_path: format!("notes/{label}.md"),
                stored_path: Some(src.to_string_lossy().into_owned()),
                file_mode: Some(0o644),
                git: None,
            }],
            instructions: vec![RunInstructionEntry {
                origin: "project".into(),
                content: format!("Rules for {label}"),
            }],
            ..Default::default()
        };

        for engine in ["opencode", "claude-code", "antigravity"] {
            let home_a = tmp.path().join(engine).join("home-a");
            let work_a = tmp.path().join(engine).join("work-a");
            let home_b = tmp.path().join(engine).join("home-b");
            let work_b = tmp.path().join(engine).join("work-b");

            let ma = materialize_run_settings(
                engine,
                &home_a,
                &work_a,
                &make_settings(&src_a, "a"),
                &[],
            )
            .unwrap();
            let mb = materialize_run_settings(
                engine,
                &home_b,
                &work_b,
                &make_settings(&src_b, "b"),
                &[],
            )
            .unwrap();

            assert_eq!(
                fs::read_to_string(work_a.join("notes/a.md")).unwrap(),
                "project A context"
            );
            assert!(!work_a.join("notes/b.md").exists());
            assert_eq!(
                fs::read_to_string(work_b.join("notes/b.md")).unwrap(),
                "project B context"
            );
            assert!(!work_b.join("notes/a.md").exists());

            let ia = fs::read_to_string(ma.instructions_path.unwrap()).unwrap();
            let ib = fs::read_to_string(mb.instructions_path.unwrap()).unwrap();
            assert!(ia.contains("Rules for a") && !ia.contains("Rules for b"));
            assert!(ib.contains("Rules for b") && !ib.contains("Rules for a"));
        }
    }

    #[test]
    fn refuses_unsupported_engine_naming_engine_and_field() {
        let tmp = tempfile::tempdir().unwrap();
        let settings = StoredRunSettings {
            instructions: vec![RunInstructionEntry {
                origin: "project".into(),
                content: "hello".into(),
            }],
            ..Default::default()
        };
        let err = materialize_run_settings(
            "unknown-engine",
            &tmp.path().join("home"),
            &tmp.path().join("work"),
            &settings,
            &[],
        )
        .unwrap_err()
        .to_string();
        assert!(err.contains("unknown-engine"), "err={err}");
        assert!(err.contains("instructions"), "err={err}");
    }

    #[test]
    fn expands_mcp_secret_placeholders_from_run_credentials() {
        let mut creds = BTreeMap::new();
        creds.insert("API_TOKEN".into(), "s3cr3t".into());
        assert_eq!(
            expand_cred_env("Bearer ${API_TOKEN}", &creds),
            "Bearer s3cr3t"
        );
        assert_eq!(
            expand_cred_env("Bearer ${MISSING}", &creds),
            "Bearer ${MISSING}"
        );
    }
}
