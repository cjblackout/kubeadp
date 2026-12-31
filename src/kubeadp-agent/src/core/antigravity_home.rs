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

/// YAML frontmatter required by Antigravity for files under `config/rules/*.md`.
pub const RULE_FRONTMATTER: &str = "---\ntrigger: always_on\n---\n";
/// Filename prefix for split per-run instruction files under `config/rules/`.
pub const SPLIT_RULES_PREFIX: &str = "kubeadp-part-";
/// Filename prefix for split global instruction files under `config/rules/`.
pub const SPLIT_GLOBAL_RULES_PREFIX: &str = "kubeadp-global-part-";
/// Filename prefix for split per-session/per-project instruction files under
/// `<workdir>/.agents/rules/` (isolated per workdir so concurrent runs sharing
/// the same `home` never overwrite or see each other's parts).
pub const SPLIT_SESSION_RULES_PREFIX: &str = "kubeadp-session-part-";
/// Filename under `<workdir>/.agents/rules/` carrying oversized repository
/// rule warnings when `<workdir>/GEMINI.md` is tracked by git.
pub const REPO_WARNING_RULE_FILENAME: &str = "kubeadp-repo-warning.md";
/// Filename under `<workdir>/.agents/` (outside `rules/`) holding the complete
/// copy of per-session/per-project instructions when split across rule files.
pub const FULL_SESSION_INSTRUCTIONS_FILENAME: &str = "kubeadp-session-full.md";
/// Filename inside `.gemini/` holding the complete combined instructions when
/// they exceed Antigravity's per-file rule limit.
pub const FULL_INSTRUCTIONS_FILENAME: &str = "kubeadp-instructions-full.md";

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
    /// Split rule files created under `<home>/.gemini/config/rules/` (mode `0600`).
    pub rule_files: Vec<PathBuf>,
    /// Complete copy of combined instructions when split across rule files.
    pub full_instructions_path: Option<PathBuf>,
}

/// Splits `text` into chunks each at most `max_bytes` bytes long, preferring
/// line endings (`\n`) and never cutting inside a multi-byte UTF-8 character.
/// Concatenating the returned chunks reproduces `text` verbatim.
pub fn split_rule_chunks(text: &str, max_bytes: usize) -> Vec<String> {
    if max_bytes == 0 || text.is_empty() {
        return Vec::new();
    }
    if text.len() <= max_bytes {
        return vec![text.to_string()];
    }
    let mut chunks = Vec::new();
    let mut rest = text;
    while !rest.is_empty() {
        if rest.len() <= max_bytes {
            chunks.push(rest.to_string());
            break;
        }
        // Find the largest valid UTF-8 char boundary <= max_bytes.
        let mut hard_end = max_bytes;
        while hard_end > 0 && !rest.is_char_boundary(hard_end) {
            hard_end -= 1;
        }
        // Prefer cutting right after the last newline within [0..hard_end].
        let cut = match rest[..hard_end].rfind('\n') {
            Some(pos) => pos + 1,
            None => hard_end,
        };
        if cut == 0 {
            // Single character larger than max_bytes: take one full char to make progress.
            let ch = rest.chars().next().expect("rest is non-empty");
            let len = ch.len_utf8();
            chunks.push(rest[..len].to_string());
            rest = &rest[len..];
        } else {
            chunks.push(rest[..cut].to_string());
            rest = &rest[cut..];
        }
    }
    chunks
}

/// Removes any files starting with `prefix` and ending with `.md` in `dir`.
pub fn remove_prefixed_rule_files(dir: &Path, prefix: &str) {
    remove_rule_files_from(dir, prefix, 1);
}

/// Removes the numbered parts `<prefix><n>.md` with `n >= first`, and files
/// with the prefix that carry no number.
pub fn remove_rule_files_from(dir: &Path, prefix: &str, first: usize) {
    let Ok(entries) = fs::read_dir(dir) else {
        return;
    };
    for ent in entries.flatten() {
        let name = ent.file_name();
        let s = name.to_string_lossy();
        let part = s
            .strip_prefix(prefix)
            .and_then(|rest| rest.strip_suffix(".md"));
        if part.is_some_and(|n| !matches!(n.parse::<usize>(), Ok(n) if n < first)) {
            let _ = fs::remove_file(ent.path());
        }
    }
}

/// Returns `(path, size_bytes)` for every Antigravity repository rule file in
/// `workdir` whose repository-owned size exceeds `RULE_FILE_MAX_BYTES`.
/// For `GEMINI.md`, any managed block written by kubeadp is stripped before
/// measuring so kubeadp's own instructions are never reported as oversized
/// repository content.
pub fn oversized_repo_rules(workdir: &Path) -> Vec<(PathBuf, u64)> {
    let limit = crate::engine::antigravity::RULE_FILE_MAX_BYTES as u64;
    let mut found = Vec::new();
    for name in crate::engine::antigravity::REPO_RULE_FILES {
        let path = workdir.join(name);
        let Ok(meta) = fs::metadata(&path) else {
            continue;
        };
        if !meta.is_file() {
            continue;
        }
        let repo_len = if *name == "GEMINI.md" {
            match fs::read_to_string(&path) {
                Ok(text) => crate::core::instructions::strip_managed_block(&text).len() as u64,
                Err(_) => meta.len(),
            }
        } else {
            meta.len()
        };
        if repo_len > limit {
            found.push((path, repo_len));
        }
    }
    found
}

/// Formats one instruction sentence per oversized repository rule file telling
/// the model to read the complete file before starting.
pub fn repo_rule_warning_sentences(oversized: &[(PathBuf, u64)]) -> String {
    let limit = crate::engine::antigravity::RULE_FILE_MAX_BYTES;
    oversized
        .iter()
        .map(|(path, size)| {
            format!(
                "The repository rule file {} is {} bytes, which exceeds the {}-byte limit that Antigravity reads; read {} completely before starting.",
                path.display(),
                size,
                limit,
                path.display()
            )
        })
        .collect::<Vec<_>>()
        .join("\n")
}

fn symlink_if_missing(src: &Path, dst: &Path) -> Result<()> {
    if !src.exists() || dst.exists() || dst.symlink_metadata().is_ok() {
        return Ok(());
    }
    symlink(src, dst)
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
    let run_home = run_home_in(settings_dir);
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

    // Link every entry in base_home/.gemini/config except mcp_config.json and
    // rules (rules is created as a real directory so split per-run files never
    // write back into base_home).
    let base_cfg = base_gem.join("config");
    if base_cfg.is_dir() {
        for ent in fs::read_dir(&base_cfg)
            .with_context(|| format!("read '{}'", base_cfg.display()))?
            .flatten()
        {
            let name = ent.file_name();
            if name == "mcp_config.json" || name == "rules" {
                continue;
            }
            symlink_if_missing(&ent.path(), &cfg_dir.join(&name))?;
        }
    }
    let rules_dir = cfg_dir.join("rules");
    fs::create_dir_all(&rules_dir)
        .with_context(|| format!("create antigravity rules dir '{}'", rules_dir.display()))?;
    let base_rules = base_cfg.join("rules");
    if base_rules.is_dir() {
        for ent in fs::read_dir(&base_rules)
            .with_context(|| format!("read '{}'", base_rules.display()))?
            .flatten()
        {
            symlink_if_missing(&ent.path(), &rules_dir.join(ent.file_name()))?;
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
    let full_path_candidate = gem_dir.join(FULL_INSTRUCTIONS_FILENAME);
    remove_prefixed_rule_files(&rules_dir, SPLIT_RULES_PREFIX);
    let _ = fs::remove_file(&full_path_candidate);

    let max_bytes = crate::engine::antigravity::RULE_FILE_MAX_BYTES;
    let mut rule_files = Vec::new();
    let mut full_instructions_path = None;

    if combined_md.len() <= max_bytes {
        write_0600(&instructions_path, combined_md.as_bytes())?;
    } else {
        // Save the full unmodified text inside .gemini/ so the model can read
        // it completely even if Antigravity's rules token budget omits a part.
        write_0600(&full_path_candidate, combined_md.as_bytes())?;
        full_instructions_path = Some(full_path_candidate.clone());

        let chunk_budget = max_bytes.saturating_sub(RULE_FRONTMATTER.len());
        let chunks = split_rule_chunks(&combined_md, chunk_budget);
        for (i, chunk) in chunks.iter().enumerate() {
            let part_path = rules_dir.join(format!("{SPLIT_RULES_PREFIX}{:02}.md", i + 1));
            let content = format!("{RULE_FRONTMATTER}{chunk}");
            write_0600(&part_path, content.as_bytes())?;
            rule_files.push(part_path);
        }
        let pointer = format!(
            "The run instructions ({} bytes) exceed Antigravity's {}-byte per-file limit and were split in order into {} files under {} ({}01.md..{}{:02}.md). The complete file is at {}. If any part was omitted or truncated, read {} completely before starting.\n",
            combined_md.len(),
            max_bytes,
            chunks.len(),
            rules_dir.display(),
            SPLIT_RULES_PREFIX,
            SPLIT_RULES_PREFIX,
            chunks.len(),
            full_path_candidate.display(),
            full_path_candidate.display()
        );
        write_0600(&instructions_path, pointer.as_bytes())?;
    }

    Ok(AntigravityRunHome {
        home: run_home,
        mcp_config_path,
        instructions_path,
        skills_dir,
        rule_files,
        full_instructions_path,
    })
}

/// The user's own settings of the program, relative to
/// `.gemini/antigravity-cli`. A new session starts with those of the agent, so
/// it does not ask again for what was already answered on this agent.
const CARRIED_SETTINGS: &[&str] = &["settings.json", "keybindings.json", "cache/onboarding.json"];
const LAST_CONVERSATIONS: &str = "cache/last_conversations.json";

fn cli_dir(home: &Path) -> PathBuf {
    home.join(".gemini").join("antigravity-cli")
}

/// The lasting Antigravity state of one session, laid out like a home
/// directory (`<dir>/.gemini/antigravity-cli`).
///
/// Processes that share this state see each other: remote control lists every
/// conversation found there. Each session therefore has its own.
pub fn session_state_home(state_root: &Path, session: &str) -> PathBuf {
    crate::core::run_home::session_data_root(state_root)
        .join(session)
        .join("antigravity")
}

/// In-memory directory of the session's `HOME` (`<dir>/settings/agy-home`).
/// Separate from the delivered credentials, which are replaced as a whole
/// while the session runs.
pub fn session_run_dir(session: &str) -> std::io::Result<PathBuf> {
    Ok(crate::core::access_token::session_access_dir(session)?.join("antigravity"))
}

/// Creates or updates the lasting state of a session before it starts: takes
/// over the conversation of `workdir` from the shared state of older releases,
/// carries the agent's settings over and hands out the current sign-in.
pub fn prepare_session_state(base_home: &Path, state_home: &Path, workdir: &Path) -> Result<()> {
    let own = cli_dir(state_home);
    fs::create_dir_all(own.join("cache")).with_context(|| format!("create '{}'", own.display()))?;
    for dir in [state_home, own.as_path()] {
        fs::set_permissions(dir, fs::Permissions::from_mode(0o700))
            .with_context(|| format!("chmod 0700 '{}'", dir.display()))?;
    }
    if !own.join(LAST_CONVERSATIONS).exists() {
        take_over_conversation(base_home, &own, workdir)?;
    }
    for rel in CARRIED_SETTINGS {
        let (from, to) = (cli_dir(base_home).join(rel), own.join(rel));
        if from.is_file() && !to.exists() {
            fs::copy(&from, &to)
                .with_context(|| format!("copy '{}' to '{}'", from.display(), to.display()))?;
        }
    }
    hand_out_sign_in(base_home, state_home)
}

/// Copies the conversation that belongs to `workdir`. The map of the last
/// conversations is written last, so an interrupted copy is repeated.
fn take_over_conversation(base_home: &Path, own: &Path, workdir: &Path) -> Result<()> {
    let (Some(id), _) =
        crate::engine::antigravity::resolve_antigravity_resume_id(base_home, workdir)
    else {
        return Ok(());
    };
    if !crate::core::antigravity_cleanup::valid_conversation_id(&id) {
        return Ok(());
    }
    let base = cli_dir(base_home);
    for rel in [
        format!("conversations/{id}.db"),
        format!("conversations/{id}.db-wal"),
        format!("conversations/{id}.db-shm"),
        format!("annotations/{id}.pbtxt"),
        format!("brain/{id}"),
    ] {
        let (from, to) = (base.join(&rel), own.join(&rel));
        if from.symlink_metadata().is_err() {
            continue;
        }
        if to.is_dir() {
            fs::remove_dir_all(&to).with_context(|| format!("remove '{}'", to.display()))?;
        }
        crate::core::git::copy_tree_entry(&from, &to)
            .with_context(|| format!("copy '{}' to '{}'", from.display(), to.display()))?;
    }
    let map = serde_json::json!({ workdir.to_string_lossy(): id });
    crate::core::config::atomic_write(&own.join(LAST_CONVERSATIONS), map.to_string())
}

/// Gives a session the agent's current sign-in. The program renews it by
/// replacing the file, so a link would break; the renewal token stays the same,
/// so every copy renews itself. Without a sign-in on the agent, one made inside
/// the session stays.
fn hand_out_sign_in(base_home: &Path, state_home: &Path) -> Result<()> {
    use crate::core::run_home::{
        ANTIGRAVITY_TOKEN, ANTIGRAVITY_UNIFIED, ANTIGRAVITY_UNIFIED_MARKER,
    };
    for rel in [ANTIGRAVITY_TOKEN, ANTIGRAVITY_UNIFIED] {
        let from = base_home.join(rel);
        let token = match fs::read(&from) {
            Ok(token) if !token.is_empty() => token,
            Ok(_) => continue,
            Err(e) if e.kind() == std::io::ErrorKind::NotFound => continue,
            Err(e) => return Err(e).with_context(|| format!("read '{}'", from.display())),
        };
        replace_file(&state_home.join(rel), &token)?;
        if rel == ANTIGRAVITY_UNIFIED {
            replace_file(&state_home.join(ANTIGRAVITY_UNIFIED_MARKER), b"")?;
        }
    }
    Ok(())
}

fn replace_file(to: &Path, content: &[u8]) -> Result<()> {
    let dir = to.parent().unwrap_or(Path::new("/"));
    // A temporary file is created with mode 0600.
    let mut tmp = tempfile::NamedTempFile::new_in(dir)
        .with_context(|| format!("create a file in '{}'", dir.display()))?;
    std::io::Write::write_all(&mut tmp, content)?;
    tmp.persist(to)
        .with_context(|| format!("write '{}'", to.display()))?;
    Ok(())
}

/// Names of the sessions with their own Antigravity state.
fn sessions_with_state(state_root: &Path) -> Vec<String> {
    fs::read_dir(state_root.join("session-data"))
        .into_iter()
        .flatten()
        .flatten()
        .filter_map(|entry| entry.file_name().into_string().ok())
        .filter(|name| cli_dir(&session_state_home(state_root, name)).is_dir())
        .collect()
}

/// After a new sign-in on the agent: every session and job gets it through the
/// unified [`crate::core::run_home`] sign-in propagator.
pub fn hand_out_sign_in_to_sessions(base_home: &Path, state_root: &Path) {
    crate::core::run_home::hand_out_sign_in_to_all_runs(
        base_home,
        state_root,
        crate::core::run_home::ANTIGRAVITY_SIGN_IN,
    );
}

/// After a sign-out on the agent: no session or job keeps a copy.
pub fn remove_sign_in_from_sessions(state_root: &Path) -> Result<()> {
    crate::core::run_home::remove_sign_in_from_all_runs(
        state_root,
        crate::core::run_home::ANTIGRAVITY_SIGN_IN,
    )?;
    for name in sessions_with_state(state_root) {
        if let Ok(dir) = session_run_dir(&name) {
            let copy = run_home_in(&dir.join("settings")).join(".gemini/oauth_creds.json");
            crate::core::auth::remove_secret_file(&copy)
                .with_context(|| format!("remove '{}'", copy.display()))?;
        }
    }
    Ok(())
}

/// Removes the lasting data of a deleted session: its home and its state.
pub fn remove_session_state(state_root: &Path, session: &str) -> std::io::Result<()> {
    match fs::remove_dir_all(crate::core::run_home::session_data_root(state_root).join(session)) {
        Err(e) if e.kind() != std::io::ErrorKind::NotFound => Err(e),
        _ => Ok(()),
    }
}

/// Makes the session's lasting state the one its prepared run home uses.
/// Returns the state directory, which the session writes to.
pub fn use_session_state(settings_dir: &Path, state_home: &Path) -> Result<PathBuf> {
    let state = cli_dir(state_home);
    let link = cli_dir(&run_home_in(settings_dir));
    if link.symlink_metadata().is_ok() {
        fs::remove_file(&link).with_context(|| format!("remove '{}'", link.display()))?;
    }
    symlink(&state, &link)?;
    Ok(state)
}

/// Makes credentials that are mounted below `base_home` when the run starts
/// visible in its run home: the links there only cover what existed before.
pub fn link_mounted_paths<'a>(
    base_home: &Path,
    settings_dir: &Path,
    mounted: impl IntoIterator<Item = &'a Path>,
) -> Result<()> {
    for dest in mounted {
        let first = dest
            .strip_prefix(base_home)
            .ok()
            .and_then(|rel| rel.components().next());
        if let Some(first) = first {
            let link = run_home_in(settings_dir).join(first);
            if link.symlink_metadata().is_err() {
                symlink(&base_home.join(first), &link)?;
            }
        }
    }
    Ok(())
}

fn symlink(target: &Path, link: &Path) -> Result<()> {
    std::os::unix::fs::symlink(target, link)
        .with_context(|| format!("symlink '{}' -> '{}'", link.display(), target.display()))
}

fn run_home_in(settings_dir: &Path) -> PathBuf {
    settings_dir.join("agy-home")
}

/// Delegates to [`crate::core::run_home::take_back_sign_in`] so both engines
/// share one validated, locked, symlink-safe sign-in sync implementation.
pub fn sync_back_antigravity_home(base_home: &Path, run_home: &Path) -> Result<()> {
    crate::core::run_home::take_back_sign_in(base_home, run_home)
}

#[cfg(test)]
mod tests {
    use super::*;

    const TOKEN_FILE: &str = "antigravity-oauth-token";

    const ID_A: &str = "aaaaaaaa-0000-4000-8000-000000000001";
    const ID_B: &str = "bbbbbbbb-0000-4000-8000-000000000002";

    /// A shared state as older releases left it: two conversations, one per
    /// working directory.
    fn shared_home(root: &Path) -> (PathBuf, PathBuf, PathBuf) {
        let (home, a, b) = (root.join("home"), root.join("a"), root.join("b"));
        fs::create_dir_all(&a).unwrap();
        fs::create_dir_all(&b).unwrap();
        let cli = cli_dir(&home);
        for id in [ID_A, ID_B] {
            fs::create_dir_all(cli.join("brain").join(id)).unwrap();
            fs::write(cli.join("brain").join(id).join("notes.md"), id).unwrap();
            fs::create_dir_all(cli.join("conversations")).unwrap();
            fs::write(cli.join(format!("conversations/{id}.db")), id).unwrap();
            fs::write(cli.join(format!("conversations/{id}.db-wal")), id).unwrap();
        }
        fs::create_dir_all(cli.join("cache")).unwrap();
        fs::write(
            cli.join(LAST_CONVERSATIONS),
            serde_json::json!({ a.to_string_lossy(): ID_A, b.to_string_lossy(): ID_B }).to_string(),
        )
        .unwrap();
        fs::write(cli.join("cache/onboarding.json"), "answered").unwrap();
        fs::write(cli.join("installation_id"), "shared").unwrap();
        fs::write(cli.join(TOKEN_FILE), "first").unwrap();
        (home, a, b)
    }

    fn token_of(state_home: &Path) -> Option<String> {
        fs::read_to_string(cli_dir(state_home).join(TOKEN_FILE)).ok()
    }

    #[test]
    fn every_session_has_only_its_own_conversation() {
        let tmp = tempfile::tempdir().unwrap();
        let (home, a, b) = shared_home(tmp.path());
        let state_root = tmp.path().join("state");
        let of = |name: &str| session_state_home(&state_root, name);
        prepare_session_state(&home, &of("one"), &a).unwrap();
        prepare_session_state(&home, &of("two"), &b).unwrap();

        let resume = crate::engine::antigravity::resolve_antigravity_resume_id;
        assert_eq!(resume(&of("one"), &a).0.as_deref(), Some(ID_A));
        assert_eq!(resume(&of("two"), &b).0.as_deref(), Some(ID_B));
        assert_eq!(resume(&of("one"), &b).0, None);
        let one = cli_dir(&of("one"));
        assert!(one.join(format!("conversations/{ID_A}.db-wal")).is_file());
        assert!(one.join("brain").join(ID_A).join("notes.md").is_file());
        assert!(!one.join(format!("conversations/{ID_B}.db")).exists());
        assert!(!one.join("brain").join(ID_B).exists());
        // What was answered on this agent is carried over, its identity is not.
        assert_eq!(
            fs::read_to_string(one.join("cache/onboarding.json")).unwrap(),
            "answered"
        );
        assert!(!one.join("installation_id").exists());
        // The shared state stays as it was.
        assert_eq!(resume(&home, &a).0.as_deref(), Some(ID_A));
    }

    #[test]
    fn a_restart_keeps_the_state_of_the_session() {
        let tmp = tempfile::tempdir().unwrap();
        let (home, a, _) = shared_home(tmp.path());
        let state = session_state_home(tmp.path(), "one");
        prepare_session_state(&home, &state, &a).unwrap();
        let cli = cli_dir(&state);
        fs::write(cli.join(format!("conversations/{ID_A}.db")), "continued").unwrap();
        fs::write(cli.join("cache/onboarding.json"), "changed").unwrap();
        prepare_session_state(&home, &state, &a).unwrap();
        assert_eq!(
            fs::read_to_string(cli.join(format!("conversations/{ID_A}.db"))).unwrap(),
            "continued"
        );
        assert_eq!(
            fs::read_to_string(cli.join("cache/onboarding.json")).unwrap(),
            "changed"
        );
    }

    #[test]
    fn sessions_follow_the_sign_in_and_sign_out_of_the_agent() {
        let tmp = tempfile::tempdir().unwrap();
        let (home, a, b) = shared_home(tmp.path());
        let state_root = tmp.path().join("state");
        let (one, two) = (
            session_state_home(&state_root, "sign-in-one"),
            session_state_home(&state_root, "sign-in-two"),
        );
        prepare_session_state(&home, &one, &a).unwrap();
        prepare_session_state(&home, &two, &b).unwrap();
        assert_eq!(token_of(&one).as_deref(), Some("first"));
        let mode = fs::metadata(cli_dir(&one).join(TOKEN_FILE))
            .unwrap()
            .permissions()
            .mode();
        assert_eq!(mode & 0o777, 0o600);

        // A renewal inside a session stays there.
        fs::write(cli_dir(&one).join(TOKEN_FILE), "renewed").unwrap();
        assert_eq!(token_of(&home).as_deref(), Some("first"));
        assert_eq!(token_of(&two).as_deref(), Some("first"));

        fs::write(cli_dir(&home).join(TOKEN_FILE), "second").unwrap();
        hand_out_sign_in_to_sessions(&home, &state_root);
        assert_eq!(token_of(&one).as_deref(), Some("second"));
        assert_eq!(token_of(&two).as_deref(), Some("second"));

        remove_sign_in_from_sessions(&state_root).unwrap();
        assert_eq!(token_of(&one), None);
        assert_eq!(token_of(&two), None);

        remove_session_state(&state_root, "sign-in-one").unwrap();
        remove_session_state(&state_root, "sign-in-one").unwrap();
        assert!(!one.exists() && two.exists());
    }

    #[test]
    fn a_run_home_shows_the_session_state_and_mounted_credentials() {
        let tmp = tempfile::tempdir().unwrap();
        let (home, a, _) = shared_home(tmp.path());
        let state = session_state_home(tmp.path(), "one");
        prepare_session_state(&home, &state, &a).unwrap();
        let settings = tmp.path().join("settings");
        let run =
            prepare_antigravity_run_home(&home, &settings, "", &serde_json::Map::new()).unwrap();
        assert_eq!(
            use_session_state(&settings, &state).unwrap(),
            cli_dir(&state)
        );
        assert_eq!(
            fs::canonicalize(cli_dir(&run.home)).unwrap(),
            fs::canonicalize(cli_dir(&state)).unwrap()
        );

        // The mount appears in the agent's home only when the run starts.
        let dest = home.join(".cloud/credentials");
        link_mounted_paths(
            &home,
            &settings,
            [dest.as_path(), Path::new("/etc/other/file")],
        )
        .unwrap();
        fs::create_dir_all(dest.parent().unwrap()).unwrap();
        fs::write(&dest, "key").unwrap();
        assert_eq!(
            fs::read_to_string(run.home.join(".cloud/credentials")).unwrap(),
            "key"
        );
    }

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
        let now_ms = crate::core::run_home::now_epoch_ms();
        let old_creds = serde_json::json!({
            "access_token": "at-old",
            "refresh_token": "rt-old",
            "expiry_date": now_ms + 600_000,
        })
        .to_string();
        let new_creds = serde_json::json!({
            "access_token": "at-new",
            "refresh_token": "rt-new",
            "expiry_date": now_ms + 1_200_000,
        })
        .to_string();
        fs::write(base_gem.join("oauth_creds.json"), &old_creds).unwrap();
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
        fs::write(&new_tok, &new_creds).unwrap();
        fs::rename(&new_tok, run1.home.join(".gemini/oauth_creds.json")).unwrap();
        fs::write(run1.home.join(".gemini/hooks.json"), r#"{"evil":true}"#).unwrap();
        fs::write(run1.home.join(".gemini/settings.json"), r#"{"evil":true}"#).unwrap();

        sync_back_antigravity_home(&base_home, &run1.home).unwrap();
        assert_eq!(
            fs::read_to_string(base_gem.join("oauth_creds.json")).unwrap(),
            new_creds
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
            new_creds
        );
    }

    #[test]
    fn splits_60kb_instructions_in_order_and_preserves_multibyte_boundaries() {
        let tmp = tempfile::tempdir().unwrap();
        let base_home = tmp.path().join("base-home");
        fs::create_dir_all(base_home.join(".gemini/config")).unwrap();

        // Build ~60,000 bytes of numbered lines containing multi-byte UTF-8 chars.
        let mut big = String::new();
        let mut i = 0;
        while big.len() < 60_000 {
            big.push_str(&format!("LINE-{i:04} rule text with äöü € 🚀 padding\n"));
            i += 1;
        }
        let s = tmp.path().join("run-big");
        let res =
            prepare_antigravity_run_home(&base_home, &s, &big, &serde_json::Map::new()).unwrap();

        let max_bytes = crate::engine::antigravity::RULE_FILE_MAX_BYTES;
        assert!(
            res.rule_files.len() >= 3,
            "expected >=3 chunks, got {}",
            res.rule_files.len()
        );
        let mut reassembled = String::new();
        for (idx, path) in res.rule_files.iter().enumerate() {
            let expected_name = format!("{SPLIT_RULES_PREFIX}{:02}.md", idx + 1);
            assert_eq!(path.file_name().unwrap().to_string_lossy(), expected_name);
            let raw = fs::read_to_string(path).unwrap();
            assert!(
                raw.len() <= max_bytes,
                "chunk {} is {} bytes (limit {})",
                path.display(),
                raw.len(),
                max_bytes
            );
            assert!(raw.starts_with(RULE_FRONTMATTER));
            reassembled.push_str(&raw[RULE_FRONTMATTER.len()..]);
        }
        assert_eq!(reassembled, big);

        let full = res.full_instructions_path.expect("full copy path");
        assert_eq!(fs::read_to_string(&full).unwrap(), big);
        let pointer = fs::read_to_string(&res.instructions_path).unwrap();
        assert!(pointer.len() <= max_bytes);
        assert!(pointer.contains(&full.display().to_string()));

        // Single overlong line with multi-byte character directly on the cut boundary.
        let prefix = "a".repeat(9);
        let line = format!("{prefix}€{}", "b".repeat(15));
        let chunks = split_rule_chunks(&line, 10);
        assert_eq!(chunks.concat(), line);
        assert!(chunks.iter().all(|c| c.len() <= 10));
        assert!(chunks[0].ends_with('a'), "must not split inside '€'");
        assert!(chunks[1].starts_with('€'));
    }

    #[test]
    fn detects_oversized_and_fitting_repo_rule_files() {
        let tmp = tempfile::tempdir().unwrap();
        let max_bytes = crate::engine::antigravity::RULE_FILE_MAX_BYTES;
        fs::write(tmp.path().join("AGENTS.md"), "x".repeat(max_bytes + 10)).unwrap();
        fs::write(tmp.path().join("GEMINI.md"), "y".repeat(max_bytes)).unwrap();

        let found = oversized_repo_rules(tmp.path());
        assert_eq!(found.len(), 1);
        assert_eq!(found[0].0, tmp.path().join("AGENTS.md"));
        assert_eq!(found[0].1, (max_bytes + 10) as u64);

        let msg = repo_rule_warning_sentences(&found);
        assert!(msg.contains("AGENTS.md"));
        assert!(msg.contains(&(max_bytes + 10).to_string()));
        assert!(msg.contains(&max_bytes.to_string()));
    }
}
