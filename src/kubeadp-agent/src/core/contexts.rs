//! Contexts of a job: files and repositories written into its fresh worktree
//! before the engine starts.
//!
//! They are committed as the first commit of the job branch, which then is the
//! base of the job: its diff and its own commits show only its work.

use std::collections::BTreeMap;
use std::path::{Component, Path, PathBuf};

use anyhow::{Context, Result};
use serde::{Deserialize, Serialize};

use crate::core::error::AgentRunError;
use crate::core::git::{fresh_worktree_git, hardened_git};

/// Arguments for `git submodule update --init --recursive` with an optional
/// clone depth (`None` or `Some(0)` fetches full history).
pub(crate) fn submodule_update_args(depth: Option<u32>) -> Vec<String> {
    let mut args = vec![
        "submodule".to_string(),
        "-q".to_string(),
        "update".to_string(),
        "--init".to_string(),
        "--recursive".to_string(),
    ];
    if let Some(d) = depth.filter(|&d| d > 0) {
        args.push(format!("--depth={d}"));
    }
    args
}

/// Validates a submodule path from `.gitmodules` so it never leaves `worktree`
/// and never addresses `.git`.
pub(crate) fn validate_submodule_path(
    worktree: &Path,
    sub_name: &str,
    raw_path: &str,
) -> Result<PathBuf> {
    if raw_path.is_empty() {
        return Err(invalid(format!("submodule '{sub_name}' has an empty path")));
    }
    if raw_path.starts_with('/')
        || raw_path.contains('\\')
        || raw_path.chars().any(char::is_control)
    {
        return Err(invalid(format!(
            "submodule '{sub_name}' has an invalid path '{raw_path}'"
        )));
    }
    let rel = Path::new(raw_path);
    let mut clean = PathBuf::new();
    for component in rel.components() {
        match component {
            Component::Normal(part) => {
                if part == ".git" {
                    return Err(invalid(format!(
                        "submodule '{sub_name}' path '{raw_path}' must not contain '.git'"
                    )));
                }
                clean.push(part);
            }
            _ => {
                return Err(invalid(format!(
                    "submodule '{sub_name}' path '{raw_path}' must be a relative path inside the checkout"
                )));
            }
        }
    }
    if clean.as_os_str().is_empty() {
        return Err(invalid(format!("submodule '{sub_name}' has an empty path")));
    }
    // Check existing prefixes so a symlink inside the checkout cannot redirect
    // the submodule path outside `worktree`.
    if let Ok(root) = worktree.canonicalize() {
        let mut cursor = worktree.to_path_buf();
        for component in clean.components() {
            cursor.push(component.as_os_str());
            if let Ok(meta) = std::fs::symlink_metadata(&cursor) {
                if meta.file_type().is_symlink() {
                    let target = cursor.canonicalize().map_err(|e| {
                        invalid(format!(
                            "submodule '{sub_name}' path '{raw_path}' traverses an unreadable symlink: {e}"
                        ))
                    })?;
                    if !target.starts_with(&root) {
                        return Err(invalid(format!(
                            "submodule '{sub_name}' path '{raw_path}' escapes the checkout"
                        )));
                    }
                }
            }
        }
    }
    Ok(clean)
}

/// Validates a submodule URL from `.gitmodules`. Only relative URLs (`./`,
/// `../`) and the network protocols allowed for repositories (`https://`,
/// `http://`, `ssh://`, `git://`, or SCP-like `user@host:path`) are accepted;
/// `file://`, `ext::`, and local paths are rejected.
pub(crate) fn validate_submodule_url(sub_name: &str, raw_url: &str) -> Result<()> {
    let url = raw_url.trim();
    if url.is_empty() {
        return Err(invalid(format!("submodule '{sub_name}' has an empty URL")));
    }
    if url.starts_with('-') || url.chars().any(char::is_control) {
        return Err(invalid(format!(
            "submodule '{sub_name}' has an invalid URL '{url}'"
        )));
    }
    if url.starts_with("./") || url.starts_with("../") {
        return Ok(());
    }
    let lower = url.to_ascii_lowercase();
    if lower.starts_with("https://")
        || lower.starts_with("http://")
        || lower.starts_with("ssh://")
        || lower.starts_with("git://")
    {
        return Ok(());
    }
    // SCP-like SSH syntax: `user@host:path` (no `/` before `:`, no `ext::`).
    if let Some((left, right)) = url.split_once(':') {
        if !lower.starts_with("ext:")
            && !lower.starts_with("file:")
            && left.contains('@')
            && !left.contains('/')
            && !left.chars().any(char::is_whitespace)
            && !right.is_empty()
            && !right.starts_with(':')
        {
            return Ok(());
        }
    }
    Err(invalid(format!(
        "submodule '{sub_name}' uses disallowed URL '{url}' (allowed: https, http, ssh, git, or relative)"
    )))
}

/// Reads `(name, path, url)` entries from `<worktree>/.gitmodules` safely using
/// `git config -f` (never follows a symlink `.gitmodules` and never runs hooks).
pub(crate) fn parse_gitmodules_entries(worktree: &Path) -> Result<Vec<(String, String, String)>> {
    let gm_path = worktree.join(".gitmodules");
    match std::fs::symlink_metadata(&gm_path) {
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(Vec::new()),
        Err(e) => return Err(e).with_context(|| format!("failed to stat {}", gm_path.display())),
        Ok(meta) if !meta.is_file() => {
            return Err(invalid(".gitmodules must be a regular file".to_string()));
        }
        Ok(_) => {}
    }
    // No run has started in the folder: it is a checkout of repo-sync or a
    // worktree that is being created.
    let mut cmd = fresh_worktree_git(worktree)?;
    cmd.arg("config")
        .arg("-f")
        .arg(&gm_path)
        .arg("--list")
        .arg("--null");
    let out = crate::core::reaper::output_tracked(&mut cmd)
        .with_context(|| format!("failed to parse {}", gm_path.display()))?;
    if !out.status.success() {
        return Err(invalid(format!(
            "failed to parse .gitmodules: {}",
            String::from_utf8_lossy(&out.stderr).trim()
        )));
    }
    let mut entries: BTreeMap<String, (Option<String>, Option<String>)> = BTreeMap::new();
    for raw in out.stdout.split(|&b| b == 0) {
        if raw.is_empty() {
            continue;
        }
        let line = String::from_utf8_lossy(raw);
        let Some((key, val)) = line.split_once('\n') else {
            continue;
        };
        let Some(rest) = key.strip_prefix("submodule.") else {
            continue;
        };
        if let Some(name) = rest.strip_suffix(".path") {
            entries.entry(name.to_string()).or_default().0 = Some(val.to_string());
        } else if let Some(name) = rest.strip_suffix(".url") {
            entries.entry(name.to_string()).or_default().1 = Some(val.to_string());
        }
    }
    let mut result = Vec::new();
    for (name, (path, url)) in entries {
        result.push((name, path.unwrap_or_default(), url.unwrap_or_default()));
    }
    Ok(result)
}

/// Validates every entry in `<worktree>/.gitmodules` and returns `(name, rel_path)` pairs.
pub(crate) fn validate_gitmodules(worktree: &Path) -> Result<Vec<(String, PathBuf)>> {
    let mut validated = Vec::new();
    for (name, raw_path, raw_url) in parse_gitmodules_entries(worktree)? {
        // The name becomes part of a `-c submodule.<name>.url=` option, which
        // git splits at the first '='.
        if name.contains('=') || name.chars().any(char::is_control) {
            return Err(invalid(format!("submodule '{name}' has an invalid name")));
        }
        let rel_path = validate_submodule_path(worktree, &name, &raw_path)?;
        validate_submodule_url(&name, &raw_url)?;
        validated.push((name, rel_path));
    }
    Ok(validated)
}

/// Resolves the gitdir of a submodule checkout inside `source_sub`.
fn resolve_submodule_gitdir(source_sub: &Path) -> Option<PathBuf> {
    let dot_git = source_sub.join(".git");
    let meta = std::fs::symlink_metadata(&dot_git).ok()?;
    if meta.is_dir() {
        return dot_git.canonicalize().ok();
    }
    if meta.is_file() {
        let content = std::fs::read_to_string(&dot_git).ok()?;
        let raw = content.lines().next()?.strip_prefix("gitdir:")?.trim();
        let target = Path::new(raw);
        let resolved = if target.is_absolute() {
            target.to_path_buf()
        } else {
            source_sub.join(target)
        };
        return resolved.canonicalize().ok();
    }
    None
}

/// Populates submodules of `worktree` recursively from the already-fetched
/// `source_checkout` without credentials or network access, keeping every
/// submodule gitdir inside `worktree`'s own repository/worktree store.
///
/// When either checkout has no `.gitmodules`, or `source_checkout` has no
/// initialized submodules (`recurseSubmodules: false`), this does nothing.
/// Only for a worktree in which no run has started yet (`fresh_worktree_git`).
pub fn populate_submodules_from_checkout(worktree: &Path, source_checkout: &Path) -> Result<()> {
    if !worktree.join(".gitmodules").is_file() || !source_checkout.join(".gitmodules").is_file() {
        return Ok(());
    }
    let entries = validate_gitmodules(worktree)
        .with_context(|| format!("invalid .gitmodules in {}", worktree.display()))?;
    if entries.is_empty() {
        return Ok(());
    }
    let any_populated = entries
        .iter()
        .any(|(_, rel)| resolve_submodule_gitdir(&source_checkout.join(rel)).is_some());
    if !any_populated {
        return Ok(());
    }
    for (name, rel_path) in entries {
        let src_sub = source_checkout.join(&rel_path);
        let src_gitdir = resolve_submodule_gitdir(&src_sub).ok_or_else(|| {
            anyhow::anyhow!(
                "submodule '{name}' is not populated in source checkout {}",
                source_checkout.display()
            )
        })?;
        let mut cmd = fresh_worktree_git(worktree)?;
        cmd.arg("-c")
            .arg("protocol.file.allow=always")
            .arg("-c")
            // file:// copies the objects; a plain path would hard-link the
            // files of the shared store into a folder that the job can write.
            .arg(format!(
                "submodule.{name}.url=file://{}",
                src_gitdir.display()
            ))
            .args(["submodule", "-q", "update", "--init", "--"])
            .arg(&rel_path);
        let out = crate::core::reaper::output_tracked(&mut cmd).with_context(|| {
            format!(
                "failed to populate submodule '{name}' from {}",
                src_gitdir.display()
            )
        })?;
        if !out.status.success() {
            anyhow::bail!(
                "failed to populate submodule '{name}': {}",
                String::from_utf8_lossy(&out.stderr).trim()
            );
        }
        populate_submodules_from_checkout(&worktree.join(&rel_path), &src_sub)?;
    }
    Ok(())
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct JobContexts {
    #[serde(default)]
    pub files: Vec<ContextFile>,
    #[serde(default)]
    pub repositories: Vec<ContextRepository>,
    #[serde(default)]
    pub urls: Vec<ContextUrl>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ContextFile {
    /// Path below the worktree.
    pub path: String,
    pub content: String,
    /// Permission bits, 0644 when unset.
    #[serde(default)]
    pub mode: Option<u32>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ContextRepository {
    /// Path below the worktree.
    pub path: String,
    pub url: String,
    #[serde(default)]
    pub git_ref: Option<String>,
    /// File or directory of the repository to take instead of all of it.
    #[serde(default)]
    pub subpath: Option<String>,
    #[serde(default)]
    pub submodules: bool,
    /// Use the credential this worker has for the host of `url`.
    #[serde(default)]
    pub authenticate: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ContextUrl {
    /// Path below the worktree.
    pub path: String,
    pub url: String,
    #[serde(default)]
    pub headers: BTreeMap<String, String>,
    #[serde(default)]
    pub insecure: bool,
    #[serde(default)]
    pub timeout_seconds: Option<u32>,
    #[serde(default)]
    pub mode: Option<u32>,
}

const URL_TIMEOUT_SECONDS: u32 = 30;
const URL_MAX_BYTES: u32 = 10 * 1024 * 1024;

impl JobContexts {
    pub fn is_empty(&self) -> bool {
        self.files.is_empty() && self.repositories.is_empty() && self.urls.is_empty()
    }
}

fn invalid(message: String) -> anyhow::Error {
    AgentRunError::invalid("context_failed", message).into()
}

/// A path below a directory: relative, without `..` and not in `.git`.
fn relative(path: &str) -> Result<PathBuf> {
    let clean: PathBuf = Path::new(path)
        .components()
        .filter(|c| !matches!(c, Component::CurDir))
        .collect();
    let plain = clean
        .components()
        .all(|c| matches!(c, Component::Normal(_)));
    if clean.as_os_str().is_empty() || !plain || clean.starts_with(".git") {
        return Err(invalid(format!(
            "Context path '{path}' must be a path below the worktree"
        )));
    }
    Ok(clean)
}

/// Makes room for `path` below `worktree` and returns the absolute target. A
/// symlink in the repository must not lead the write out of the worktree.
fn target(worktree: &Path, path: &str) -> Result<PathBuf> {
    let target = worktree.join(relative(path)?);
    let parent = target.parent().unwrap_or(worktree);
    let existing = parent
        .ancestors()
        .find(|p| p.exists())
        .unwrap_or(worktree)
        .canonicalize()?;
    if !existing.starts_with(worktree.canonicalize()?) {
        return Err(invalid(format!(
            "Context path '{path}' leaves the worktree through a symlink"
        )));
    }
    std::fs::create_dir_all(parent)?;
    match std::fs::symlink_metadata(&target) {
        Ok(meta) if meta.is_dir() => std::fs::remove_dir_all(&target)?,
        Ok(_) => std::fs::remove_file(&target)?,
        Err(_) => {}
    }
    Ok(target)
}

fn git(dir: &Path, config: &[String], args: &[&str]) -> Result<()> {
    git_output(dir, config, args).map(|_| ())
}

fn git_output(dir: &Path, config: &[String], args: &[&str]) -> Result<String> {
    // A fresh job worktree (below the jobs root, in which no run has started
    // yet) uses the creation exception; the scratch state dir uses the
    // guarded plain command.
    let mut cmd = if crate::core::git::is_under_jobs_root(crate::core::git::worker_config()?, dir) {
        crate::core::git::fresh_worktree_git(dir)?
    } else {
        hardened_git(dir)?
    };
    let out = crate::core::reaper::output_tracked(cmd.args(config).args(args))
        .context("Failed to execute git")?;
    if !out.status.success() {
        anyhow::bail!("{}", String::from_utf8_lossy(&out.stderr).trim());
    }
    Ok(String::from_utf8_lossy(&out.stdout).trim().to_string())
}

fn fetch_repository(worktree: &Path, repo: &ContextRepository, scratch: &Path) -> Result<()> {
    let target = target(worktree, &repo.path)?;
    let git_ref = repo.git_ref.as_deref().unwrap_or("HEAD");
    if repo.url.starts_with('-') || git_ref.starts_with('-') {
        return Err(invalid(format!("Invalid repository '{}'", repo.url)));
    }
    let credentials = if repo.authenticate {
        crate::core::repos::credential_config_args(&repo.url)
    } else {
        Vec::new()
    };
    git(scratch, &[], &["init", "-q"])?;
    git(
        scratch,
        &credentials,
        &["fetch", "-q", "--depth=1", &repo.url, git_ref],
    )
    .and_then(|()| git(scratch, &[], &["checkout", "-q", "FETCH_HEAD"]))
    .and_then(|()| {
        if !repo.submodules {
            return Ok(());
        }
        git(scratch, &[], &["remote", "add", "origin", &repo.url])?;
        let sub_args = submodule_update_args(Some(1));
        let sub_refs: Vec<&str> = sub_args.iter().map(String::as_str).collect();
        git(scratch, &credentials, &sub_refs)
    })
    .map_err(|e| invalid(format!("Cannot fetch context repository {}: {e}", repo.url)))?;
    std::fs::remove_dir_all(scratch.join(".git"))?;
    let source = match repo.subpath.as_deref().map(|p| p.trim_matches('/')) {
        None | Some("") => scratch.to_path_buf(),
        Some(sub) => scratch.join(relative(sub)?),
    };
    if !source
        .canonicalize()
        .is_ok_and(|p| scratch.canonicalize().is_ok_and(|root| p.starts_with(root)))
    {
        return Err(invalid(format!(
            "Context repository {} has no path '{}'",
            repo.url,
            repo.subpath.as_deref().unwrap_or("")
        )));
    }
    crate::core::git::copy_tree_entry(&source, &target)
        .with_context(|| format!("Failed to copy context to {}", target.display()))
}

/// Fetches a [`crate::core::run_creds::RunGitSource`] into `dest` using
/// hardened git and the daemon's per-host credential configuration (same
/// mechanism as `repo-sync`).
pub fn fetch_git_source_to(
    dest: &Path,
    src: &crate::core::run_creds::RunGitSource,
    scratch: &Path,
) -> Result<()> {
    let git_ref = if src.git_ref.is_empty() {
        "HEAD"
    } else {
        src.git_ref.as_str()
    };
    if src.repository.starts_with('-') || git_ref.starts_with('-') {
        return Err(invalid(format!("Invalid repository '{}'", src.repository)));
    }
    let credentials = crate::core::repos::credential_config_args(&src.repository);
    let depth_arg = match src.depth {
        Some(0) => None,
        Some(d) => Some(format!("--depth={d}")),
        None => Some("--depth=1".to_string()),
    };
    git(scratch, &[], &["init", "-q"])?;
    let mut fetch_args = vec!["fetch", "-q"];
    if let Some(ref d) = depth_arg {
        fetch_args.push(d.as_str());
    }
    fetch_args.push(&src.repository);
    fetch_args.push(git_ref);
    git(scratch, &credentials, &fetch_args)
        .and_then(|()| git(scratch, &[], &["checkout", "-q", "FETCH_HEAD"]))
        .and_then(|()| {
            if !src.recurse_submodules {
                return Ok(());
            }
            git(scratch, &[], &["remote", "add", "origin", &src.repository])?;
            let depth = match src.depth {
                Some(0) => None,
                Some(d) => Some(d),
                None => Some(1),
            };
            let sub_args = submodule_update_args(depth);
            let sub_refs: Vec<&str> = sub_args.iter().map(String::as_str).collect();
            git(scratch, &credentials, &sub_refs)
        })
        .map_err(|e| invalid(format!("Cannot fetch repository {}: {e}", src.repository)))?;
    let _ = std::fs::remove_dir_all(scratch.join(".git"));
    let sub = src.path.trim_matches('/');
    let source = if sub.is_empty() {
        scratch.to_path_buf()
    } else {
        scratch.join(relative(sub)?)
    };
    if !source
        .canonicalize()
        .is_ok_and(|p| scratch.canonicalize().is_ok_and(|root| p.starts_with(root)))
    {
        return Err(invalid(format!(
            "Repository {} has no path '{}'",
            src.repository, src.path
        )));
    }
    if let Some(parent) = dest.parent() {
        std::fs::create_dir_all(parent)?;
    }
    match std::fs::symlink_metadata(dest) {
        Ok(meta) if meta.is_dir() => std::fs::remove_dir_all(dest)?,
        Ok(_) => std::fs::remove_file(dest)?,
        Err(_) => {}
    }
    crate::core::git::copy_tree_entry(&source, dest)
        .with_context(|| format!("Failed to copy repository contents to {}", dest.display()))
}

/// A quoted value of a curl config file.
fn curl_quote(value: &str) -> Result<String> {
    if value.contains(['\n', '\r']) {
        return Err(invalid("A context URL or header has a line break".into()));
    }
    Ok(format!(
        "\"{}\"",
        value.replace('\\', "\\\\").replace('"', "\\\"")
    ))
}

fn fetch_url(target: &Path, context: &ContextUrl, scratch: &Path) -> Result<()> {
    // The options go through a file: headers may hold a credential.
    let config_path = scratch.join("curl.conf");
    let timeout = context.timeout_seconds.unwrap_or(URL_TIMEOUT_SECONDS);
    let mut config = format!(
        "url = {}\noutput = {}\nmax-time = {timeout}\nmax-filesize = {URL_MAX_BYTES}\n",
        curl_quote(&context.url)?,
        curl_quote(&target.to_string_lossy())?,
    );
    for (name, value) in &context.headers {
        config += &format!("header = {}\n", curl_quote(&format!("{name}: {value}"))?);
    }
    if context.insecure {
        config += "insecure\n";
    }
    std::fs::write(&config_path, config)?;
    let mut curl = std::process::Command::new("curl");
    curl.args(["-q", "-fsSL", "--globoff", "--proto", "=http,https", "-K"])
        .arg(&config_path);
    let out = crate::core::reaper::output_tracked(&mut curl).context("Failed to execute curl")?;
    if !out.status.success() {
        return Err(invalid(format!(
            "Cannot fetch context {}: {}",
            context.url,
            String::from_utf8_lossy(&out.stderr).trim()
        )));
    }
    // An empty answer creates no file.
    if !target.exists() {
        std::fs::write(target, "")?;
    }
    Ok(())
}

/// Runs `fetch` with an empty private directory that is removed afterwards.
fn with_scratch(scratch: &Path, fetch: impl FnOnce() -> Result<()>) -> Result<()> {
    use std::os::unix::fs::DirBuilderExt;
    let _ = std::fs::remove_dir_all(scratch);
    std::fs::DirBuilder::new()
        .recursive(true)
        .mode(0o700)
        .create(scratch)
        .context("Failed to create a temporary directory")?;
    let fetched = fetch();
    let _ = std::fs::remove_dir_all(scratch);
    fetched
}

fn set_mode(target: &Path, mode: Option<u32>) -> Result<()> {
    use std::os::unix::fs::PermissionsExt;
    let mode = mode.unwrap_or(0o644) & 0o777;
    std::fs::set_permissions(target, std::fs::Permissions::from_mode(mode))?;
    Ok(())
}

/// Writes all context entries safely into `worktree` (refusing paths that
/// traverse symlinks outside `worktree`) and returns their relative paths.
fn write_entries(worktree: &Path, contexts: &JobContexts, scratch: &Path) -> Result<Vec<PathBuf>> {
    let mut paths = Vec::new();
    for file in &contexts.files {
        let target = target(worktree, &file.path)?;
        std::fs::write(&target, &file.content)
            .with_context(|| format!("Failed to write context {}", target.display()))?;
        set_mode(&target, file.mode)?;
        paths.push(relative(&file.path)?);
    }
    for repo in &contexts.repositories {
        with_scratch(scratch, || fetch_repository(worktree, repo, scratch))?;
        paths.push(relative(&repo.path)?);
    }
    for url in &contexts.urls {
        let target = target(worktree, &url.path)?;
        with_scratch(scratch, || fetch_url(&target, url, scratch))?;
        set_mode(&target, url.mode)?;
        paths.push(relative(&url.path)?);
    }
    Ok(paths)
}

/// The `info/exclude` file of a clone, with its folder created. `None` for a
/// workdir whose repository lies elsewhere: a session can write the `.git`
/// file and every link in the workdir, so none of them decides where the agent
/// writes.
fn git_info_exclude_path(worktree: &Path) -> Result<Option<PathBuf>> {
    let is_link = |path: &Path| std::fs::symlink_metadata(path).is_ok_and(|m| m.is_symlink());
    let git_dir = worktree.join(".git");
    let info = git_dir.join("info");
    let exclude = info.join("exclude");
    if !git_dir.is_dir() || [&git_dir, &info, &exclude].into_iter().any(|p| is_link(p)) {
        return Ok(None);
    }
    std::fs::create_dir_all(&info)?;
    Ok(Some(exclude))
}

/// Writes the contexts for a session WITHOUT creating a commit, appends the
/// written paths to `.git/info/exclude` of a clone, and never follows symlinks
/// outside `worktree`. The completion marker lives in `marker_dir` (the daemon's state
/// directory, never inside `.git` where the session could delete it).
pub fn write_without_commit(
    worktree: &Path,
    contexts: &JobContexts,
    scratch: &Path,
    marker_dir: &Path,
) -> Result<Vec<PathBuf>> {
    let marker = marker_dir.join("contexts-applied");
    if marker.exists() {
        return Ok(Vec::new());
    }
    let paths = write_entries(worktree, contexts, scratch)?;
    if paths.is_empty() {
        return Ok(paths);
    }
    if let Some(exclude_path) = git_info_exclude_path(worktree)? {
        let mut existing = std::fs::read_to_string(&exclude_path).unwrap_or_default();
        let mut changed = false;
        for p in &paths {
            let line = p.to_string_lossy();
            if !existing.lines().any(|l| l.trim() == line.as_ref()) {
                if !existing.is_empty() && !existing.ends_with('\n') {
                    existing.push('\n');
                }
                existing.push_str(&line);
                existing.push('\n');
                changed = true;
            }
        }
        if changed {
            std::fs::write(&exclude_path, existing)?;
        }
    }
    std::fs::create_dir_all(marker_dir)?;
    let _ = std::fs::write(&marker, b"");
    Ok(paths)
}

/// Writes the contexts and commits them; `scratch` is a directory of this job
/// that is removed afterwards. Returns the commit the job starts from.
pub fn write(worktree: &Path, contexts: &JobContexts, scratch: &Path) -> Result<String> {
    let paths = write_entries(worktree, contexts, scratch)?;

    let identity = [
        "-c",
        "user.name=kubeadp",
        "-c",
        "user.email=kubeadp@localhost",
    ]
    .map(String::from);
    let paths: Vec<_> = paths.iter().map(|p| p.to_string_lossy()).collect();
    let with_paths = |args: &[&'static str]| {
        let mut all: Vec<&str> = args.to_vec();
        all.push("--");
        all.extend(paths.iter().map(|p| p.as_ref()));
        all.into_iter().map(String::from).collect::<Vec<_>>()
    };
    let add = with_paths(&["--literal-pathspecs", "add", "-f"]);
    let commit = with_paths(&[
        "--literal-pathspecs",
        "commit",
        "-q",
        "--allow-empty",
        "-m",
        "Contexts of the job",
    ]);
    for (config, args) in [(&[][..], add), (&identity[..], commit)] {
        let args: Vec<&str> = args.iter().map(String::as_str).collect();
        git(worktree, config, &args).context("Failed to commit the contexts of the job")?;
    }
    // No run has started here yet: read with the same command as above, the
    // sandboxed one would refuse on a node without user namespaces.
    git_output(worktree, &[], &["rev-parse", "HEAD"])
        .context("Failed to read the base commit of the job")
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::git::worktree_head_sha;

    fn repo() -> tempfile::TempDir {
        let dir = tempfile::tempdir().unwrap();
        let id = ["-c", "user.name=t", "-c", "user.email=t@t"].map(String::from);
        git(dir.path(), &[], &["init", "-q"]).unwrap();
        std::fs::create_dir(dir.path().join("docs")).unwrap();
        std::fs::write(dir.path().join("docs/guide.md"), "guide").unwrap();
        std::os::unix::fs::symlink("/tmp", dir.path().join("out")).unwrap();
        git(dir.path(), &[], &["add", "."]).unwrap();
        git(dir.path(), &id, &["commit", "-q", "-m", "one"]).unwrap();
        dir
    }

    fn file(path: &str) -> JobContexts {
        JobContexts {
            files: vec![ContextFile {
                path: path.to_string(),
                content: "text".to_string(),
                mode: Some(0o755),
            }],
            ..Default::default()
        }
    }

    #[test]
    fn files_and_repositories_become_the_base_of_the_job() {
        let (worktree, other) = (repo(), repo());
        std::fs::write(worktree.path().join("carried.txt"), "own work").unwrap();
        let mut contexts = file("specs/api.md");
        for (path, subpath) in [("lib", None), ("GUIDE.md", Some("docs/guide.md"))] {
            contexts.repositories.push(ContextRepository {
                path: path.to_string(),
                url: other.path().to_string_lossy().to_string(),
                git_ref: None,
                subpath: subpath.map(String::from),
                submodules: false,
                authenticate: false,
            });
        }
        let scratch = tempfile::tempdir().unwrap();
        let base = write(worktree.path(), &contexts, &scratch.path().join("job")).unwrap();

        let read = |p: &str| std::fs::read_to_string(worktree.path().join(p)).unwrap();
        assert_eq!(read("specs/api.md"), "text");
        assert_eq!(read("lib/docs/guide.md"), "guide");
        assert_eq!(read("GUIDE.md"), "guide");
        assert!(!worktree.path().join("lib/.git").exists());
        assert_eq!(worktree_head_sha(worktree.path(), None), Some(base));
        let status = hardened_git(worktree.path())
            .unwrap()
            .args(["status", "--porcelain"])
            .output()
            .unwrap();
        assert_eq!(
            String::from_utf8_lossy(&status.stdout).trim(),
            "?? carried.txt"
        );
    }

    #[test]
    fn a_url_is_fetched_with_its_headers() {
        use std::io::{Read, Write};
        if std::process::Command::new("curl")
            .arg("-V")
            .output()
            .is_err()
        {
            return; // the image of the worker has curl, a build container may not
        }
        let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = listener.local_addr().unwrap();
        let server = std::thread::spawn(move || {
            let mut requests = Vec::new();
            for answer in ["200 OK", "404 Not Found"] {
                let (mut conn, _) = listener.accept().unwrap();
                let mut buf = [0u8; 4096];
                let n = conn.read(&mut buf).unwrap();
                requests.push(String::from_utf8_lossy(&buf[..n]).to_string());
                let head = format!("HTTP/1.1 {answer}\r\nContent-Length: 4\r\n");
                conn.write_all(format!("{head}Connection: close\r\n\r\nspec").as_bytes())
                    .unwrap();
            }
            requests
        });
        let (worktree, scratch) = (repo(), tempfile::tempdir().unwrap());
        let contexts = JobContexts {
            urls: vec![ContextUrl {
                path: "api/spec.json".to_string(),
                url: format!("http://{addr}/spec"),
                headers: [("X-Key".to_string(), "a \"b\" \\c".to_string())].into(),
                insecure: false,
                timeout_seconds: None,
                mode: None,
            }],
            ..Default::default()
        };
        let scratch = scratch.path().join("job");
        write(worktree.path(), &contexts, &scratch).unwrap();
        let content = std::fs::read_to_string(worktree.path().join("api/spec.json")).unwrap();
        assert_eq!(content, "spec");
        assert!(write(worktree.path(), &contexts, &scratch).is_err());
        assert!(!scratch.exists());
        assert!(server.join().unwrap()[0].contains("X-Key: a \"b\" \\c\r\n"));
    }

    #[test]
    fn a_context_stays_in_the_worktree() {
        let worktree = repo();
        for path in [
            "",
            ".",
            "/etc/x",
            "../x",
            "a/../../x",
            ".git/config",
            "out/x",
        ] {
            let written = write(worktree.path(), &file(path), Path::new("/nonexistent"));
            assert!(written.is_err(), "{path}");
        }
    }

    #[test]
    fn write_without_commit_works_for_clone_and_linked_worktree() {
        let base = repo();
        let before_head = worktree_head_sha(base.path(), None).unwrap();
        let scratch = tempfile::tempdir().unwrap();
        let marker_clone = tempfile::tempdir().unwrap();

        // 1. Regular clone: no commit, path added to .git/info/exclude, marker in state dir.
        let written = write_without_commit(
            base.path(),
            &file("notes/clone.md"),
            &scratch.path().join("s1"),
            marker_clone.path(),
        )
        .unwrap();
        assert_eq!(written, vec![PathBuf::from("notes/clone.md")]);
        assert_eq!(worktree_head_sha(base.path(), None).unwrap(), before_head);
        assert!(marker_clone.path().join("contexts-applied").exists());
        let excl = std::fs::read_to_string(base.path().join(".git/info/exclude")).unwrap();
        assert!(excl.contains("notes/clone.md"), "exclude={excl}");

        // Second call sees state-dir marker and does nothing.
        let again = write_without_commit(
            base.path(),
            &file("notes/second.md"),
            &scratch.path().join("s2"),
            marker_clone.path(),
        )
        .unwrap();
        assert!(again.is_empty());
        assert!(!base.path().join("notes/second.md").exists());

        // 2. Linked git worktree: `.git` is a file, not a directory.
        let wt_parent = tempfile::tempdir().unwrap();
        let wt_path = wt_parent.path().join("linked-wt");
        git(
            base.path(),
            &[],
            &[
                "worktree",
                "add",
                "-q",
                "-b",
                "wt-branch",
                wt_path.to_str().unwrap(),
            ],
        )
        .unwrap();
        assert!(wt_path.join(".git").is_file());
        let wt_head = worktree_head_sha(&wt_path, None).unwrap();
        let marker_wt = tempfile::tempdir().unwrap();
        let wt_written = write_without_commit(
            &wt_path,
            &file("notes/wt.md"),
            &scratch.path().join("s3"),
            marker_wt.path(),
        )
        .unwrap();
        assert_eq!(wt_written, vec![PathBuf::from("notes/wt.md")]);
        assert_eq!(worktree_head_sha(&wt_path, None).unwrap(), wt_head);
        assert!(wt_path.join("notes/wt.md").exists());
        // Its repository lies elsewhere: the `.git` file is not followed.
        assert!(git_info_exclude_path(&wt_path).unwrap().is_none());
        let excl = std::fs::read_to_string(base.path().join(".git/info/exclude")).unwrap();
        assert!(!excl.contains("notes/wt.md"));
    }

    #[test]
    fn a_planted_link_does_not_lead_the_exclude_file_elsewhere() {
        let foreign = tempfile::tempdir().unwrap();
        let link = |to: &Path| std::os::unix::fs::symlink(foreign.path(), to).unwrap();
        for part in [".git", ".git/info", ".git/info/exclude"] {
            let workdir = tempfile::tempdir().unwrap();
            let planted = workdir.path().join(part);
            std::fs::create_dir_all(planted.parent().unwrap()).unwrap();
            link(&planted);
            assert!(git_info_exclude_path(workdir.path()).unwrap().is_none());
        }
        assert_eq!(std::fs::read_dir(foreign.path()).unwrap().count(), 0);
    }
}
