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

/// Sign-in file below `.gemini/antigravity-cli`.
const TOKEN_FILE: &str = "antigravity-oauth-token";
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
    let from = cli_dir(base_home).join(TOKEN_FILE);
    let token = match fs::read(&from) {
        Ok(token) if !token.is_empty() => token,
        Ok(_) => return Ok(()),
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(()),
        Err(e) => return Err(e).with_context(|| format!("read '{}'", from.display())),
    };
    let dir = cli_dir(state_home);
    let to = dir.join(TOKEN_FILE);
    // A temporary file is created with mode 0600.
    let mut tmp = tempfile::NamedTempFile::new_in(&dir)
        .with_context(|| format!("create a file in '{}'", dir.display()))?;
    std::io::Write::write_all(&mut tmp, &token)?;
    tmp.persist(&to)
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

/// After a new sign-in on the agent: every session gets it.
pub fn hand_out_sign_in_to_sessions(base_home: &Path, state_root: &Path) {
    for name in sessions_with_state(state_root) {
        if let Err(e) = hand_out_sign_in(base_home, &session_state_home(state_root, &name)) {
            tracing::warn!(
                component = "antigravity-home",
                session = %name,
                error = %format!("{e:#}"),
                action = "retry",
                "the new sign-in did not reach the session; it gets it at its next start"
            );
        }
    }
}

/// After a sign-out on the agent: no session keeps a copy.
pub fn remove_sign_in_from_sessions(state_root: &Path) -> Result<()> {
    for name in sessions_with_state(state_root) {
        let mut copies = vec![cli_dir(&session_state_home(state_root, &name)).join(TOKEN_FILE)];
        if let Ok(dir) = session_run_dir(&name) {
            copies.push(run_home_in(&dir.join("settings")).join(".gemini/oauth_creds.json"));
        }
        for copy in copies {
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
