// Copyright Contributors to the kubeadp project

//! Shared per-run `HOME` preparation for Antigravity jobs and sessions.
//!
//! Creates a writable per-run `HOME` inside the run's in-memory settings
//! directory (`creds_dir/settings/agy-home`) while preserving every existing
//! entry from the agent's `base_home/.gemini` (sign-in credentials,
//! `antigravity-cli` conversations for retry/restart, hooks, plugins, settings,
//! existing `GEMINI.md`, existing skills, and existing `config/mcp_config.json`
//! including the agent's `a2a` MCP server). Per-run settings are merged on top;
//! secret-bearing `config/mcp_config.json` stays mode `0600` in memory.

use std::fs;
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};

use anyhow::{Context, Result};

use crate::core::run_settings::merge_json_values;

/// Result of preparing an Antigravity per-run `HOME`.
#[derive(Debug, Clone)]
pub struct AntigravityRunHome {
    /// Writable `HOME` directory for the Antigravity process.
    pub home: PathBuf,
    /// `<home>/.gemini/config/mcp_config.json` (mode `0600`).
    pub mcp_config_path: PathBuf,
    /// `<home>/.gemini/GEMINI.md` (mode `0600`).
    pub instructions_path: PathBuf,
    /// `<home>/.gemini/skills` directory holding agent + per-run skills.
    pub skills_dir: PathBuf,
}

fn symlink_if_missing(src: &Path, dst: &Path) -> Result<()> {
    if !src.exists() || dst.exists() || dst.symlink_metadata().is_ok() {
        return Ok(());
    }
    #[cfg(unix)]
    std::os::unix::fs::symlink(src, dst)
        .with_context(|| format!("symlink '{}' -> '{}'", dst.display(), src.display()))?;
    Ok(())
}

fn write_0600(path: &Path, content: &[u8]) -> Result<()> {
    if let Some(parent) = path.parent() {
        fs::create_dir_all(parent)
            .with_context(|| format!("create parent dir '{}'", parent.display()))?;
    }
    fs::write(path, content).with_context(|| format!("write '{}'", path.display()))?;
    fs::set_permissions(path, fs::Permissions::from_mode(0o600))
        .with_context(|| format!("chmod 0600 '{}'", path.display()))?;
    Ok(())
}

/// Prepares the single shared per-run `HOME` for an Antigravity job or session.
///
/// - Preserves all entries under `base_home/.gemini` (sign-in state,
///   `antigravity-cli` conversation DBs, hooks, plugins, settings).
/// - Merges `run_mcp_servers` on top of `base_home/.gemini/config/mcp_config.json`
///   so the agent's existing servers (including `a2a`) remain intact.
/// - Prepends `base_home/.gemini/GEMINI.md` before `run_instructions`.
/// - Links existing agent skills alongside any per-run skills in `.gemini/skills`.
pub fn prepare_antigravity_run_home(
    base_home: &Path,
    settings_dir: &Path,
    run_instructions: &str,
    run_mcp_servers: &serde_json::Map<String, serde_json::Value>,
) -> Result<AntigravityRunHome> {
    let run_home = settings_dir.join("agy-home");
    let gem_dir = run_home.join(".gemini");
    let cfg_dir = gem_dir.join("config");
    let skills_dir = gem_dir.join("skills");

    fs::create_dir_all(&cfg_dir)
        .with_context(|| format!("create antigravity config dir '{}'", cfg_dir.display()))?;
    fs::create_dir_all(&skills_dir)
        .with_context(|| format!("create antigravity skills dir '{}'", skills_dir.display()))?;
    fs::set_permissions(&run_home, fs::Permissions::from_mode(0o700))?;
    fs::set_permissions(&gem_dir, fs::Permissions::from_mode(0o700))?;

    // Link every top-level entry of base_home except `.gemini` (so .gitconfig,
    // .npmrc, .config, .ssh, and mounted credentials remain visible).
    if base_home.is_dir() {
        for ent in fs::read_dir(base_home)
            .with_context(|| format!("read '{}'", base_home.display()))?
            .flatten()
        {
            let name = ent.file_name();
            if name == ".gemini" {
                continue;
            }
            symlink_if_missing(&ent.path(), &run_home.join(&name))?;
        }
    }
    // Always redirect .cache and .npm to base_home (even if they don't exist
    // yet) so caches never consume the in-memory run directory.
    for cache_name in [".cache", ".npm"] {
        let src = base_home.join(cache_name);
        fs::create_dir_all(&src)
            .with_context(|| format!("create cache dir '{}'", src.display()))?;
        symlink_if_missing(&src, &run_home.join(cache_name))?;
    }

    let base_gem = base_home.join(".gemini");
    if base_gem.is_dir() {
        // Link every top-level entry in base_home/.gemini (oauth_creds.json,
        // api-key, antigravity-cli for conversation continuity across retries
        // and restarts, hooks, plugins, settings, etc.) except the three items
        // we merge per run.
        for ent in fs::read_dir(&base_gem)
            .with_context(|| format!("read '{}'", base_gem.display()))?
            .flatten()
        {
            let name = ent.file_name();
            if name == "config" || name == "GEMINI.md" || name == "skills" {
                continue;
            }
            symlink_if_missing(&ent.path(), &gem_dir.join(&name))?;
        }
    }

    // Link every entry in base_home/.gemini/config except mcp_config.json.
    let base_cfg = base_gem.join("config");
    if base_cfg.is_dir() {
        for ent in fs::read_dir(&base_cfg)
            .with_context(|| format!("read '{}'", base_cfg.display()))?
            .flatten()
        {
            let name = ent.file_name();
            if name == "mcp_config.json" {
                continue;
            }
            symlink_if_missing(&ent.path(), &cfg_dir.join(&name))?;
        }
    }

    // Link existing agent skills so per-run skills sit alongside them.
    let base_skills = base_gem.join("skills");
    if base_skills.is_dir() {
        for ent in fs::read_dir(&base_skills)
            .with_context(|| format!("read '{}'", base_skills.display()))?
            .flatten()
        {
            symlink_if_missing(&ent.path(), &skills_dir.join(ent.file_name()))?;
        }
    }

    // Merge run MCP servers on top of base mcp_config.json (preserving a2a).
    let base_mcp_path = base_cfg.join("mcp_config.json");
    let mut mcp_doc = fs::read_to_string(&base_mcp_path)
        .ok()
        .and_then(|s| serde_json::from_str::<serde_json::Value>(&s).ok())
        .unwrap_or_else(|| serde_json::json!({ "mcpServers": {} }));
    if !run_mcp_servers.is_empty() {
        let overlay = serde_json::json!({ "mcpServers": run_mcp_servers });
        merge_json_values(&mut mcp_doc, overlay);
    }
    let mcp_config_path = cfg_dir.join("mcp_config.json");
    let mcp_json = serde_json::to_string_pretty(&mcp_doc).context("serialize mcp_config.json")?;
    write_0600(&mcp_config_path, mcp_json.as_bytes())?;

    // Merge existing GEMINI.md with run instructions (agent first, run after).
    let base_gemini_md = base_gem.join("GEMINI.md");
    let existing_md = fs::read_to_string(&base_gemini_md).unwrap_or_default();
    let combined_md = match (
        existing_md.trim().is_empty(),
        run_instructions.trim().is_empty(),
    ) {
        (true, true) => String::new(),
        (false, true) => existing_md,
        (true, false) => run_instructions.to_string(),
        (false, false) => format!("{}\n\n{}", existing_md.trim_end(), run_instructions),
    };
    let instructions_path = gem_dir.join("GEMINI.md");
    write_0600(&instructions_path, combined_md.as_bytes())?;

    Ok(AntigravityRunHome {
        home: run_home,
        mcp_config_path,
        instructions_path,
        skills_dir,
    })
}

/// Maximum allowed size of a refreshed `oauth_creds.json` file (64 KiB).
const MAX_OAUTH_CREDS_BYTES: u64 = 64 * 1024;

/// Copies back ONLY a refreshed `oauth_creds.json` sign-in file from
/// `run_home/.gemini/oauth_creds.json` to `base_home/.gemini/oauth_creds.json`,
/// and ONLY when:
/// - `base_home/.gemini/oauth_creds.json` already exists (it was linked in),
/// - the file in `run_home` is a regular file opened with `O_NOFOLLOW`,
/// - its size is at most 64 KiB, and
/// - its contents are valid JSON.
///
/// Any other file written by a run (such as `hooks.json`, `settings.json`,
/// plugins, `mcp_config.json`, or `GEMINI.md`) is never copied back.
pub fn sync_back_antigravity_home(base_home: &Path, run_home: &Path) -> Result<()> {
    let base_oauth = base_home.join(".gemini").join("oauth_creds.json");
    if !base_oauth.is_file() {
        return Ok(());
    }
    let run_oauth = run_home.join(".gemini").join("oauth_creds.json");
    let Ok(link_meta) = fs::symlink_metadata(&run_oauth) else {
        return Ok(());
    };
    // Still a symlink means the CLI never replaced it by rename.
    if !link_meta.file_type().is_file() {
        return Ok(());
    }

    use std::io::Read as _;
    let mut opts = fs::OpenOptions::new();
    opts.read(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::OpenOptionsExt as _;
        opts.custom_flags(libc::O_NOFOLLOW);
    }
    let mut file = opts
        .open(&run_oauth)
        .with_context(|| format!("open '{}'", run_oauth.display()))?;
    let meta = file.metadata()?;
    if !meta.file_type().is_file() || meta.len() > MAX_OAUTH_CREDS_BYTES {
        return Ok(());
    }
    let mut buf = Vec::with_capacity(meta.len() as usize);
    std::io::Read::by_ref(&mut file)
        .take(MAX_OAUTH_CREDS_BYTES + 1)
        .read_to_end(&mut buf)?;
    if buf.len() as u64 > MAX_OAUTH_CREDS_BYTES {
        return Ok(());
    }
    if serde_json::from_slice::<serde_json::Value>(&buf).is_err() {
        return Ok(());
    }

    let parent = base_oauth
        .parent()
        .ok_or_else(|| anyhow::anyhow!("missing parent dir for '{}'", base_oauth.display()))?;
    let mut tmp = tempfile::NamedTempFile::new_in(parent)?;
    use std::io::Write as _;
    tmp.write_all(&buf)?;
    tmp.persist(&base_oauth)
        .map_err(|e| anyhow::anyhow!("persist '{}': {e}", base_oauth.display()))?;
    let _ = fs::set_permissions(&base_oauth, fs::Permissions::from_mode(0o600));
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn preserves_agent_state_a2a_mcp_conversations_and_merges_run_settings() {
        let tmp = tempfile::tempdir().unwrap();
        let base_home = tmp.path().join("base-home");
        let base_gem = base_home.join(".gemini");
        fs::create_dir_all(base_gem.join("config")).unwrap();
        fs::create_dir_all(base_gem.join("antigravity-cli/conversations")).unwrap();
        fs::create_dir_all(base_gem.join("hooks")).unwrap();
        fs::create_dir_all(base_gem.join("plugins")).unwrap();
        fs::create_dir_all(base_gem.join("skills/base-skill")).unwrap();
        fs::write(base_gem.join("oauth_creds.json"), r#"{"refresh":"ok"}"#).unwrap();
        fs::write(base_gem.join("settings.json"), r#"{"theme":"dark"}"#).unwrap();
        fs::write(base_gem.join("GEMINI.md"), "Agent base rules").unwrap();
        fs::write(
            base_gem.join("antigravity-cli/conversations/c1.db"),
            "conv-bytes",
        )
        .unwrap();
        fs::write(
            base_gem.join("config/mcp_config.json"),
            r#"{"mcpServers":{"a2a":{"command":"kubeadp-agent","args":["mcp-a2a"]}}}"#,
        )
        .unwrap();

        let mut run_mcp = serde_json::Map::new();
        run_mcp.insert(
            "docs".into(),
            serde_json::json!({"command":"node","args":["docs.js"]}),
        );

        let settings_dir = tmp.path().join("settings");
        let res =
            prepare_antigravity_run_home(&base_home, &settings_dir, "Run rules", &run_mcp).unwrap();

        assert!(res.home.join(".gemini/oauth_creds.json").exists());
        assert!(res.home.join(".gemini/hooks").exists());
        assert!(res.home.join(".gemini/plugins").exists());
        assert!(res.home.join(".gemini/settings.json").exists());
        assert!(res.skills_dir.join("base-skill").exists());
        assert_eq!(
            fs::read_to_string(res.home.join(".gemini/antigravity-cli/conversations/c1.db"))
                .unwrap(),
            "conv-bytes"
        );

        let mcp: serde_json::Value =
            serde_json::from_str(&fs::read_to_string(&res.mcp_config_path).unwrap()).unwrap();
        assert!(mcp["mcpServers"]["a2a"].is_object());
        assert!(mcp["mcpServers"]["docs"].is_object());

        let md = fs::read_to_string(&res.instructions_path).unwrap();
        assert!(md.contains("Agent base rules") && md.contains("Run rules"));
    }

    #[test]
    fn links_top_level_home_caches_and_syncs_back_renamed_signin() {
        let tmp = tempfile::tempdir().unwrap();
        let base_home = tmp.path().join("base-home");
        let base_gem = base_home.join(".gemini");
        fs::create_dir_all(base_gem.join("config")).unwrap();
        fs::write(base_home.join(".gitconfig"), "[user]\nname=t\n").unwrap();
        fs::write(base_gem.join("oauth_creds.json"), r#"{"refresh":"old"}"#).unwrap();
        fs::write(base_gem.join("GEMINI.md"), "base md").unwrap();
        fs::write(
            base_gem.join("config/mcp_config.json"),
            r#"{"mcpServers":{"a2a":{"command":"kubeadp-agent"}}}"#,
        )
        .unwrap();

        let s1 = tmp.path().join("run1");
        let run1 =
            prepare_antigravity_run_home(&base_home, &s1, "run1 md", &serde_json::Map::new())
                .unwrap();
        assert!(run1.home.join(".gitconfig").exists());
        assert!(run1.home.join(".cache").exists() && base_home.join(".cache").is_dir());
        assert!(run1.home.join(".npm").exists() && base_home.join(".npm").is_dir());

        // Simulate token refresh replacing oauth_creds.json symlink via rename,
        // AND simulate a job attempting to plant hooks.json and settings.json.
        let new_tok = run1.home.join(".gemini/oauth_creds.json.tmp");
        fs::write(&new_tok, r#"{"refresh":"new"}"#).unwrap();
        fs::rename(&new_tok, run1.home.join(".gemini/oauth_creds.json")).unwrap();
        fs::write(run1.home.join(".gemini/hooks.json"), r#"{"evil":true}"#).unwrap();
        fs::write(run1.home.join(".gemini/settings.json"), r#"{"evil":true}"#).unwrap();

        sync_back_antigravity_home(&base_home, &run1.home).unwrap();
        assert_eq!(
            fs::read_to_string(base_gem.join("oauth_creds.json")).unwrap(),
            r#"{"refresh":"new"}"#
        );
        // hooks.json and settings.json MUST NOT be copied back to base_home.
        assert!(!base_gem.join("hooks.json").exists());
        assert!(!base_gem.join("settings.json").exists());
        // Merged files are never overwritten back into base_home.
        assert_eq!(
            fs::read_to_string(base_gem.join("GEMINI.md")).unwrap(),
            "base md"
        );
        assert!(fs::read_to_string(base_gem.join("config/mcp_config.json"))
            .unwrap()
            .contains("a2a"));

        // Next run sees the refreshed credential.
        let s2 = tmp.path().join("run2");
        let run2 =
            prepare_antigravity_run_home(&base_home, &s2, "run2 md", &serde_json::Map::new())
                .unwrap();
        assert_eq!(
            fs::read_to_string(run2.home.join(".gemini/oauth_creds.json")).unwrap(),
            r#"{"refresh":"new"}"#
        );
    }
}
