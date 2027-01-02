//! Internal git-sync replacement: periodic, atomic, optionally-shallow sync
//! of one or more read-only repositories. One process handles all repos;
//! each `<root>` is the git repo itself (git-sync v4.7.1 layout), per-commit
//! worktrees live at `<root>/.worktrees/<sha>`, a read-only checkout is
//! exposed through an atomically-flipped relative symlink `link`, and stale
//! worktrees are pruned by [`cleanup`]. Port of kubernetes/git-sync v4.7.1
//! adapted to "one process for all repos from one TOML" (out of scope: hooks,
//! HTTP/metrics, sparse/partial clone, pid1, SSH/cookie/GitHub
//! app auth, `env.go` flags; see DOCS.md).
//!
//! One cycle per repo (under a flock): store credentials, [`init_repo`], read
//! the linked worktree, [`fetch_ref`], resolve `FETCH_HEAD^{}`, and if changed
//! publish a new worktree ([`ensure_worktree`]) and flip the link
//! ([`publish_symlink`]).
//!
//! The repository is the source of the sessions and jobs of the workspace:
//! they borrow its objects (git alternates) instead of copying them. So an
//! object is never deleted: the depth applies to the first fetch only and later
//! ones continue from there ([`history_args`]), housekeeping keeps what no ref
//! names any more ([`cleanup`]), and a damaged repository is repaired in place
//! ([`repair_repo`]). All branches are kept as `refs/remotes/origin/*`.
//!
//! `--once` runs one cycle per repo (a missing checkout
//! exits, so an initial clone at pod start fails visibly); `--loop` retries a
//! failing repository with capped exponential backoff (base 30 s, doubling,
//! never longer than the repository's period) — a broken repository never
//! delays the others — and never gives up unless `max_failures` is positive. Tokens come only from `token_env`/
//! `token_file` (re-read every cycle), never argv/config/logs; git runs with
//! `GIT_TERMINAL_PROMPT=0` and a private `GIT_CONFIG_GLOBAL` from
//! [`setup_git_defaults`]. Remote URLs are stored without userinfo.
//!
//! The checkouts lie on the workspace volume, so nothing found there is
//! trusted: git gets the hardening of [`crate::core::git`], an environment
//! without tokens and a private `HOME` ([`git_base_command`]), and the
//! configuration of a repository is written by repo-sync before every cycle
//! ([`own_git_dir`]).

use std::collections::{HashMap, HashSet};
use std::fs;
use std::os::unix::fs::PermissionsExt;
use std::path::{Path, PathBuf};
use std::process::{Command, Stdio};
use std::time::{Duration, Instant};

use anyhow::{bail, Context, Result};
use serde::Deserialize;

use crate::core::source::{answer_requests, open_requests, DEPTH_FILE};

pub const DEFAULT_ROOT_TEMPLATE: &str = "/workspace/.roots/{name}";
pub const DEFAULT_REF: &str = "main";
pub const DEFAULT_PERIOD_SECS: u64 = 300;
pub const MIN_PERIOD_SECS: u64 = 30;
pub const DEFAULT_DEPTH: u32 = 0;
/// Non-current worktrees kept as a grace period before pruning.
pub const DEFAULT_KEEP_PREV: usize = 2;
/// Base delay for a failing repository's first retry (then doubles, capped at
/// the repository's period).
pub const RETRY_BASE_SECS: u64 = 30;
/// How often the loop looks for requests ([`crate::core::source`]).
const REQUEST_POLL: Duration = Duration::from_millis(250);
/// Config file when the env var is unset (used only if it exists).
pub const DEFAULT_CONFIG_FILE: &str = "/etc/kubeadp-agent/repo-sync.toml";
pub const DEFAULT_FETCH_TIMEOUT_SECS: u64 = 300;

pub const CONFIG_FILE_ENV: &str = "KUBEADP_REPO_SYNC_CONFIG";
pub const TOKEN_ENV_ENV: &str = "KUBEADP_REPO_SYNC_TOKEN_ENV";
pub const TOKEN_FILE_ENV: &str = "KUBEADP_REPO_SYNC_TOKEN_FILE";
pub const PERIOD_ENV: &str = "KUBEADP_REPO_SYNC_PERIOD_SECS";
pub const FETCH_TIMEOUT_ENV: &str = "KUBEADP_REPO_SYNC_FETCH_TIMEOUT_SECS";
pub const MAX_FAILURES_ENV: &str = "KUBEADP_REPO_SYNC_MAX_FAILURES";

pub const GIT_USERNAME: &str = "git-sync";
const REDACTED: &str = "REDACTED";
pub const LOCK_FILE: &str = ".repo-sync.lock";
pub const WORKTREES_DIR: &str = ".worktrees";

#[derive(Debug, Clone, Deserialize, Default)]
#[serde(deny_unknown_fields)]
pub struct RepoSyncFile {
    #[serde(default)]
    pub repos: Vec<RepoFile>,
    /// Consecutive failures per repo before `run_loop` aborts: `0` (default) and negative = never give up (retry with backoff); a positive `N` aborts after `N` consecutive failures of one repository. Overridden by `KUBEADP_REPO_SYNC_MAX_FAILURES`.
    #[serde(default)]
    pub max_failures: Option<i64>,
    /// Name of the env var holding the token (highest-precedence secret source; never a literal token).
    #[serde(default)]
    pub token_env: Option<String>,
    /// Path of a file whose trimmed content is the token.
    #[serde(default)]
    pub token_file: Option<String>,
    /// Name of the env var holding the git username (optional; unset or empty falls back to `git-sync`).
    #[serde(default)]
    pub username_env: Option<String>,
}

impl RepoSyncFile {
    pub fn new() -> Self {
        RepoSyncFile {
            repos: Vec::new(),
            token_env: None,
            token_file: None,
            username_env: None,
            max_failures: None,
        }
    }
}

#[derive(Debug, Clone, Deserialize, Default)]
#[serde(deny_unknown_fields)]
pub struct RepoFile {
    pub name: String,
    pub url: String,
    #[serde(default)]
    pub r#ref: Option<String>,
    #[serde(default)]
    pub root: Option<String>,
    /// Absolute path of the symlink the pod exposes (e.g. `/workspace/<name>`).
    pub link: Option<String>,
    #[serde(default)]
    pub period_secs: Option<u64>,
    #[serde(default)]
    pub depth: Option<u32>,
    /// Name of the env var holding THIS repo's token (never a literal token); overrides the file-level
    /// `token_env`/`token_file`, so repos on different Git hosts can use different tokens.
    #[serde(default)]
    pub token_env: Option<String>,
    /// Name of the env var holding THIS repo's git username (optional; overrides file-level `username_env`).
    #[serde(default)]
    pub username_env: Option<String>,
    /// Recursively initialize and update Git submodules in each checkout.
    #[serde(default)]
    pub recurse_submodules: bool,
}

#[derive(Debug, Clone)]
pub struct Repo {
    pub name: String,
    pub url: String,
    pub reference: String,
    pub root: PathBuf,
    pub link: PathBuf,
    pub period: Duration,
    /// Commits of each branch the first fetch brings; 0 = the full history. See [`history_args`].
    pub depth: u32,
    /// Per-fetch command timeout (env `KUBEADP_REPO_SYNC_FETCH_TIMEOUT_SECS` always wins; default [`DEFAULT_FETCH_TIMEOUT_SECS`]).
    pub fetch_timeout: Duration,
    /// Env var holding this repo's own token (see [`RepoFile::token_env`]); `None` uses the file-level token.
    pub token_env: Option<String>,
    /// Env var holding this repo's own git username; `None` uses the file-level `username_env`.
    pub username_env: Option<String>,
    /// Whether to recursively populate Git submodules in each checkout.
    pub recurse_submodules: bool,
}

impl Repo {
    fn worktrees(&self) -> PathBuf {
        self.root.join(WORKTREES_DIR)
    }

    /// The worktree value for the given hash (git-sync `worktreeFor`).
    fn worktree_for(&self, hash: &str) -> Worktree {
        Worktree(self.worktrees().join(hash))
    }
}

/// A per-commit git worktree (git-sync `worktree`): a directory under `<root>/.worktrees` whose basename is the commit hash it checks out. It may or may not exist on disk.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Worktree(PathBuf);

impl Worktree {
    /// The (intended) commit hash this worktree checks out.
    pub fn hash(&self) -> String {
        self.0
            .file_name()
            .map(|s| s.to_string_lossy().into_owned())
            .unwrap_or_default()
    }

    /// The absolute on-disk path of this worktree.
    pub fn path(&self) -> &Path {
        &self.0
    }
}

#[derive(Debug, Clone, Default)]
pub struct RepoSyncConfig {
    pub repos: Vec<Repo>,
    /// Consecutive failures per repo before `run_loop` aborts: `<= 0` never gives up; a positive `N` aborts after `N`.
    pub max_failures: i64,
    pub token_env: Option<String>,
    pub token_file: Option<String>,
    pub username_env: Option<String>,
}

/// A resolved credential. The token string lives only in this struct (and on the stdin of a `git credential approve` child), never argv/config/logs.
#[derive(Clone)]
pub struct TokenCtx {
    username: String,
    value: String,
}

impl std::fmt::Debug for TokenCtx {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("TokenCtx")
            .field("value", &"[REDACTED]")
            .finish()
    }
}

#[derive(Debug)]
pub struct AnotherInstance(pub PathBuf);

impl std::fmt::Display for AnotherInstance {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(
            f,
            "another repo-sync instance is running for root {}",
            self.0.display()
        )
    }
}

impl std::error::Error for AnotherInstance {}

#[derive(Debug, Clone, PartialEq, Eq)]
pub enum CycleOutcome {
    /// The symlink was flipped to a new commit.
    Updated {
        old_sha: Option<String>,
        new_sha: String,
        elapsed: Duration,
    },
    /// The fetched commit already matches the symlink target.
    UpToDate { sha: String, elapsed: Duration },
}

/// RAII flock guard on a repo root. One process per root; a second acquisition returns immediately with [`AnotherInstance`] instead of blocking.
#[derive(Debug)]
pub struct RootLock {
    _file: fs::File,
}

impl RootLock {
    pub fn try_acquire(root: &Path) -> Result<Option<RootLock>> {
        fs::create_dir_all(root)
            .with_context(|| format!("failed to create repo-sync root {}", root.display()))?;
        let path = root.join(LOCK_FILE);
        let file = fs::OpenOptions::new()
            .create(true)
            .truncate(false)
            .read(true)
            .write(true)
            .open(&path)
            .with_context(|| format!("failed to open lock file {}", path.display()))?;
        // SAFETY: `flock` is safe to call on a valid fd we own; EWOULDBLOCK is the non-blocking "held elsewhere" signal.
        let rc = unsafe {
            libc::flock(
                std::os::unix::io::AsRawFd::as_raw_fd(&file),
                libc::LOCK_EX | libc::LOCK_NB,
            )
        };
        if rc == 0 {
            Ok(Some(RootLock { _file: file }))
        } else {
            let err = std::io::Error::last_os_error();
            match err.raw_os_error() {
                Some(e) if e == libc::EWOULDBLOCK || e == libc::EAGAIN => Ok(None),
                _ => Err(err).with_context(|| format!("failed to lock {}", path.display())),
            }
        }
    }
}

/// Resolves a repo root value (default, `~`, `{workspace_root}`, `{name}`) to an absolute path.
fn resolve_root(raw: &str, name: &str, workspace_root: &Path) -> PathBuf {
    let with_name = raw.replace("{name}", name);
    let expanded = crate::core::config::expand_path(&with_name, workspace_root);
    if expanded.is_absolute() {
        expanded
    } else {
        std::env::current_dir()
            .unwrap_or_else(|_| PathBuf::from("/"))
            .join(expanded)
    }
}

/// Parses a `[repo_sync]` TOML document; `source` is used only for messages.
pub fn parse_config_document(source: &str, content: &str) -> Result<RepoSyncConfig> {
    let parsed: toml::Value = toml::from_str(content).map_err(|e| {
        anyhow::anyhow!(
            "Invalid TOML in repo-sync config '{source}' at {}:{}: {}",
            e.span().map(|s| s.start).unwrap_or(0),
            e.span().map(|s| s.end).unwrap_or(0),
            e.message(),
        )
    })?;
    let table = parsed.as_table().ok_or_else(|| {
        anyhow::anyhow!("Invalid repo-sync config '{source}': the document root must be a table")
    })?;
    // The file may use either a bare top-level table (`repos = [...]`, `token_env = ...`) or the conventional `[repo_sync]` section wrapper. Only the `repo_sync` section name is accepted.
    let section = if let Some(envelope) = table.get("repo_sync") {
        if table.len() != 1 {
            bail!(
                "Invalid repo-sync config '{source}': a '[repo_sync]' section must be the only top-level table"
            );
        }
        for (key, _) in table {
            if key != "repo_sync" {
                bail!(
                    "Invalid repo-sync config '{source}': unknown top-level key '{key}' (expected nothing next to '[repo_sync]')"
                );
            }
        }
        envelope.as_table().ok_or_else(|| {
            anyhow::anyhow!("Invalid repo-sync config '{source}': '[repo_sync]' must be a table")
        })?
    } else {
        table
    };
    let parsed: RepoSyncFile = RepoSyncFile::deserialize(section.clone())
        .map_err(|e| anyhow::anyhow!("Invalid repo-sync config '{source}': {e}"))?;
    resolve_file_config(parsed)
}

/// Resolves a parsed file config into [`RepoSyncConfig`] with defaults/validation.
fn resolve_file_config(file: RepoSyncFile) -> Result<RepoSyncConfig> {
    let workspace_root = Path::new(crate::core::config::DEFAULT_WORKSPACE_ROOT);
    let mut repos = Vec::with_capacity(file.repos.len());
    let mut names: HashSet<String> = HashSet::new();
    for r in file.repos {
        let name = r.name.trim().to_string();
        if name.is_empty() {
            bail!("repo-sync config: a repo entry has an empty 'name'");
        }
        if !names.insert(name.clone()) {
            bail!("repo-sync config: duplicate repo name '{name}'");
        }
        let url = r.url.trim().to_string();
        if url.is_empty() {
            bail!("repo-sync config: repo '{name}' has an empty 'url'");
        }
        // Strip any embedded userinfo NOW, before the URL is ever logged or persisted: a credential in the URL must never reach argv, the repo config or an error message.
        let url = strip_url_userinfo(&url);
        let reference = r
            .r#ref
            .as_deref()
            .map(str::trim)
            .filter(|s| !s.is_empty())
            .unwrap_or(DEFAULT_REF)
            .to_string();
        let root = resolve_root(
            r.root.as_deref().unwrap_or(DEFAULT_ROOT_TEMPLATE),
            &name,
            workspace_root,
        );
        let link_raw = r.link.as_deref().map(str::trim).filter(|s| !s.is_empty())
            .ok_or_else(|| {
                anyhow::anyhow!(
                    "repo-sync config: repo '{name}' is missing its 'link' (absolute symlink path the pod exposes)"
                )
            })?;
        let link = PathBuf::from(link_raw);
        if !link.is_absolute() {
            bail!(
                "repo-sync config: repo '{name}' link '{}' must be an absolute path",
                link.display()
            );
        }
        let period_secs = r.period_secs.unwrap_or(DEFAULT_PERIOD_SECS);
        if period_secs < MIN_PERIOD_SECS {
            bail!(
                "repo-sync config: repo '{name}' period_secs {period_secs} is below the minimum {MIN_PERIOD_SECS}"
            );
        }
        // depth 0 = "full history", git-sync semantics (>= 0; an auto `--unshallow` un-shallows a repo that was fetched shallowly earlier).
        let depth = r.depth.unwrap_or(DEFAULT_DEPTH);
        repos.push(Repo {
            name,
            url,
            reference,
            root,
            link,
            period: Duration::from_secs(period_secs),
            depth,
            fetch_timeout: Duration::from_secs(DEFAULT_FETCH_TIMEOUT_SECS),
            token_env: r
                .token_env
                .as_deref()
                .map(str::trim)
                .filter(|s| !s.is_empty())
                .map(str::to_string),
            username_env: r
                .username_env
                .as_deref()
                .map(str::trim)
                .filter(|s| !s.is_empty())
                .map(str::to_string),
            recurse_submodules: r.recurse_submodules,
        });
    }
    if repos.is_empty() {
        bail!("repo-sync config: no repositories configured under [repo_sync] 'repos'");
    }
    Ok(RepoSyncConfig {
        repos,
        max_failures: file.max_failures.unwrap_or(0),
        token_env: file.token_env,
        token_file: file.token_file,
        username_env: file
            .username_env
            .as_deref()
            .map(str::trim)
            .filter(|s| !s.is_empty())
            .map(str::to_string),
    })
}

/// Loads config from env + config file (env overrides > file > defaults).
pub fn load_config() -> Result<RepoSyncConfig> {
    load_config_impl(&std::env::vars().collect())
}

fn load_config_impl(env: &HashMap<String, String>) -> Result<RepoSyncConfig> {
    let path = match env.get(CONFIG_FILE_ENV) {
        Some(p) if !p.trim().is_empty() => Some(p.trim().to_string()),
        Some(_) => bail!("{CONFIG_FILE_ENV} must not be empty"),
        None => {
            if Path::new(DEFAULT_CONFIG_FILE).exists() {
                Some(DEFAULT_CONFIG_FILE.to_string())
            } else {
                None
            }
        }
    };
    let mut cfg = match path {
        Some(p) if Path::new(&p).exists() => {
            let content = fs::read_to_string(&p)
                .with_context(|| format!("failed to read repo-sync config file '{p}'"))?;
            parse_config_document(&p, &content)?
        }
        _ => RepoSyncConfig::default(),
    };
    // Environment overrides, same "environment always wins" pattern.
    if let Some(v) = env.get(TOKEN_ENV_ENV) {
        cfg.token_env = Some(v.trim().to_string());
    }
    if let Some(v) = env.get(TOKEN_FILE_ENV) {
        cfg.token_file = Some(v.trim().to_string());
    }
    if let Some(v) = env
        .get(MAX_FAILURES_ENV)
        .map(|s| s.trim())
        .filter(|s| !s.is_empty())
    {
        cfg.max_failures = v.parse().with_context(|| {
            format!("invalid {MAX_FAILURES_ENV} value '{v}' (expected an integer)")
        })?;
    }
    if let Some(v) = env
        .get(PERIOD_ENV)
        .map(|s| s.trim())
        .filter(|s| !s.is_empty())
    {
        let secs: u64 = v.parse().with_context(|| {
            format!("invalid {PERIOD_ENV} value '{v}' (expected a positive integer)")
        })?;
        if secs < MIN_PERIOD_SECS {
            bail!("{PERIOD_ENV} value {secs} is below the minimum {MIN_PERIOD_SECS}");
        }
        for repo in &mut cfg.repos {
            repo.period = Duration::from_secs(secs);
        }
    }
    if let Some(v) = env
        .get(FETCH_TIMEOUT_ENV)
        .map(|s| s.trim())
        .filter(|s| !s.is_empty())
    {
        let secs: u64 = v.parse().with_context(|| {
            format!("invalid {FETCH_TIMEOUT_ENV} value '{v}' (expected a positive integer)")
        })?;
        if secs == 0 {
            bail!("{FETCH_TIMEOUT_ENV} value {secs} must be positive");
        }
        let timeout = Duration::from_secs(secs);
        for repo in &mut cfg.repos {
            repo.fetch_timeout = timeout;
        }
    }
    if cfg.repos.is_empty() {
        bail!(
            "repo-sync: no repositories configured (set {CONFIG_FILE_ENV} to a TOML file with a [repo_sync] section)"
        );
    }
    Ok(cfg)
}

fn resolve_username_env(env_name: Option<&str>) -> Result<String> {
    let Some(env_name) = env_name else {
        return Ok(GIT_USERNAME.to_string());
    };
    match std::env::var(env_name) {
        Ok(v) => {
            let trimmed = v.trim();
            if trimmed.is_empty() {
                return Ok(GIT_USERNAME.to_string());
            }
            if trimmed.contains('\n') || trimmed.contains('\r') {
                bail!("repo-sync: username_env '{env_name}' must not contain newlines");
            }
            Ok(trimmed.to_string())
        }
        Err(_) => Ok(GIT_USERNAME.to_string()),
    }
}

/// Resolves the credential of one repo: its own `token_env` when set (an unset or empty variable is an
/// error naming the variable, never a silent anonymous fetch of a private repo), else the file-level
/// token ([`refresh_token`]). Re-read every cycle.
pub fn refresh_repo_token(cfg: &RepoSyncConfig, repo: &Repo) -> Result<Option<TokenCtx>> {
    let username_env = repo.username_env.as_deref().or(cfg.username_env.as_deref());
    let Some(env_name) = repo.token_env.as_deref() else {
        let Some(mut tok) = refresh_token(cfg)? else {
            return Ok(None);
        };
        tok.username = resolve_username_env(username_env)?;
        return Ok(Some(tok));
    };
    match std::env::var(env_name) {
        Ok(v) if !v.trim().is_empty() => Ok(Some(TokenCtx {
            username: resolve_username_env(username_env)?,
            value: v.trim().to_string(),
        })),
        Ok(_) => bail!(
            "repo-sync: repo '{}' token_env '{env_name}' is empty",
            repo.name
        ),
        Err(_) => bail!(
            "repo-sync: repo '{}' token_env names environment variable '{env_name}' which is not set",
            repo.name
        ),
    }
}

/// Resolves the credential (env var or token file, trimmed); re-read every cycle.
pub fn refresh_token(cfg: &RepoSyncConfig) -> Result<Option<TokenCtx>> {
    let value = if let Some(env_name) = cfg.token_env.as_deref() {
        match std::env::var(env_name) {
            Ok(v) if !v.trim().is_empty() => Some(v.trim().to_string()),
            Ok(_) => None,
            Err(_) => {
                bail!(
                    "repo-sync: token_env names environment variable '{env_name}' which is not set"
                )
            }
        }
    } else {
        None
    };
    let value = match value {
        Some(v) => Some(v),
        None => match cfg.token_file.as_deref() {
            Some(path) => {
                let content = fs::read_to_string(path).map_err(|e| {
                    anyhow::anyhow!("repo-sync: failed to read token file '{}': {e}", path)
                })?;
                let trimmed = content.trim();
                if trimmed.is_empty() {
                    None
                } else {
                    Some(trimmed.to_string())
                }
            }
            None => None,
        },
    };
    let Some(value) = value else {
        return Ok(None);
    };
    let username = resolve_username_env(cfg.username_env.as_deref())?;
    Ok(Some(TokenCtx { username, value }))
}

fn strip_url_userinfo(url: &str) -> String {
    let Some(scheme_end) = url.find("://") else {
        return url.to_string();
    };
    let after = &url[scheme_end + 3..];
    if let Some(at) = after.rfind('@') {
        return format!("{}{}", &url[..scheme_end + 3], &after[at + 1..]);
    }
    url.to_string()
}

/// Redacts the password but keeps the username for logging (git-sync `redactURL`).
pub fn redact_url(url: &str) -> String {
    let Some(scheme_end) = url.find("://") else {
        return url.to_string();
    };
    let after = &url[scheme_end + 3..];
    let Some(at) = after.rfind('@') else {
        return url.to_string();
    };
    let userinfo = &after[..at];
    let host_and_path = &after[at + 1..];
    let username = userinfo.split(':').next().unwrap_or("");
    if userinfo.contains(':') {
        format!(
            "{}://{}:{REDACTED}@{host_and_path}",
            &url[..scheme_end],
            username
        )
    } else {
        format!("{}://{username}@{host_and_path}", &url[..scheme_end])
    }
}

/// The private per-process directory of repo-sync: its gitconfig and the
/// `HOME` of its git processes.
fn runtime_dir() -> Result<PathBuf> {
    use std::os::unix::fs::DirBuilderExt;
    let dir = std::env::var("KUBEADP_REPO_SYNC_RUNTIME_DIR")
        .map(PathBuf::from)
        .unwrap_or_else(|_| {
            std::env::temp_dir().join(format!(".repo-sync-{}", std::process::id()))
        });
    fs::DirBuilder::new()
        .recursive(true)
        .mode(0o700)
        .create(&dir)
        .with_context(|| format!("failed to create {}", dir.display()))?;
    Ok(dir)
}

/// Path of the private per-process gitconfig (git-sync private config).
fn private_gitconfig_path() -> Result<PathBuf> {
    let path = runtime_dir()?.join("gitconfig");
    if !path.exists() {
        fs::write(&path, "").with_context(|| format!("failed to create {}", path.display()))?;
    }
    Ok(path)
}

/// Writes git-sync's git defaults into the private gitconfig.
pub fn setup_git_defaults() -> Result<()> {
    let configs: [(&str, &str); 6] = [
        ("gc.autoDetach", "false"),
        ("gc.auto", "0"),
        ("gc.pruneExpire", "never"),
        ("credential.helper", "cache --timeout 3600"),
        ("core.askPass", "true"),
        ("safe.directory", "*"),
    ];
    for (key, val) in configs {
        run_git(
            git_base_command()?.args(["config", "--global", key, val]),
            &format!("config --global {key} {val}"),
        )
        .with_context(|| format!("error configuring git {key} {val}"))?;
    }
    Ok(())
}

/// The environment variables repo-sync passes on to git. Everything else is
/// dropped: the tokens (a credential reaches git only on stdin, see
/// [`store_credentials`]) and every variable that redirects git.
fn git_env_allowed(name: &str) -> bool {
    matches!(
        name,
        "PATH"
            | "LANG"
            | "TZ"
            | "TMPDIR"
            | "SSL_CERT_FILE"
            | "SSL_CERT_DIR"
            | "CURL_CA_BUNDLE"
            | "GIT_SSL_CAINFO"
            | "GIT_SSL_CAPATH"
            | "GIT_SSL_NO_VERIFY"
    ) || name.starts_with("LC_")
        || matches!(
            name.to_ascii_lowercase().as_str(),
            "http_proxy" | "https_proxy" | "all_proxy" | "no_proxy"
        )
}

/// Base `git` command: hardened like the git of the worker, with the private
/// gitconfig and a private `HOME`. The home of the agent is shared with jobs
/// and sessions; the socket of the credential cache must not lie there.
fn git_base_command() -> Result<Command> {
    let mut cmd = Command::new("git");
    crate::core::git::git_hardening_flags(&mut cmd);
    cmd.env_clear()
        .envs(std::env::vars_os().filter(|(k, _)| k.to_str().is_some_and(git_env_allowed)))
        .env("HOME", runtime_dir()?)
        .env("GIT_TERMINAL_PROMPT", "0")
        .env("GIT_CONFIG_GLOBAL", private_gitconfig_path()?)
        .env("GIT_CONFIG_SYSTEM", "/dev/null");
    Ok(cmd)
}

fn run_git(cmd: &mut Command, context: &str) -> Result<()> {
    let out = run_git_with_timeout(cmd, Duration::from_secs(600))
        .with_context(|| format!("failed to execute 'git {context}'"))?;
    if out.status.success() {
        Ok(())
    } else {
        bail!(
            "git {context} failed: {}",
            String::from_utf8_lossy(&out.stderr).trim()
        );
    }
}

fn git_stdout(cmd: &mut Command) -> Option<String> {
    let out = run_git_with_timeout(cmd, Duration::from_secs(600)).ok()?;
    if !out.status.success() {
        return None;
    }
    let text = String::from_utf8_lossy(&out.stdout).trim().to_string();
    if text.is_empty() {
        None
    } else {
        Some(text)
    }
}

/// Runs a command with piped stdio, killing it on timeout.
fn run_git_with_timeout(
    cmd: &mut Command,
    timeout: Duration,
) -> std::io::Result<std::process::Output> {
    run_git_with_io(cmd, timeout, None)
}

/// Like [`run_git_with_timeout`], feeding `stdin` to the child.
fn run_git_with_stdin(
    cmd: &mut Command,
    timeout: Duration,
    stdin: &str,
) -> std::io::Result<std::process::Output> {
    run_git_with_io(cmd, timeout, Some(stdin))
}

fn run_git_with_io(
    cmd: &mut Command,
    timeout: Duration,
    stdin: Option<&str>,
) -> std::io::Result<std::process::Output> {
    cmd.stdout(Stdio::piped()).stderr(Stdio::piped());
    if stdin.is_some() {
        cmd.stdin(Stdio::piped());
    }
    let mut child = cmd.spawn()?;
    if let Some(input) = stdin {
        use std::io::Write;
        if let Some(mut si) = child.stdin.take() {
            let _ = si.write_all(input.as_bytes());
        }
    }
    let deadline = Instant::now() + timeout;
    let status = loop {
        match child.try_wait() {
            Ok(Some(status)) => break status,
            Ok(None) => {
                if Instant::now() >= deadline {
                    let _ = child.kill();
                    let _ = child.wait();
                    return Err(std::io::Error::new(
                        std::io::ErrorKind::TimedOut,
                        format!("git command exceeded the {timeout:?} timeout"),
                    ));
                }
                std::thread::sleep(Duration::from_millis(20));
            }
            Err(e) => return Err(e),
        }
    };
    let mut stdout = Vec::new();
    let mut stderr = Vec::new();
    if let Some(mut s) = child.stdout.take() {
        use std::io::Read;
        let _ = s.read_to_end(&mut stdout);
    }
    if let Some(mut s) = child.stderr.take() {
        use std::io::Read;
        let _ = s.read_to_end(&mut stderr);
    }
    Ok(std::process::Output {
        status,
        stdout,
        stderr,
    })
}

fn store_credentials(url: &str, token: &TokenCtx) -> Result<()> {
    if token.username.contains('\n') || token.username.contains('\r') {
        bail!("repo-sync: git username must not contain newlines");
    }
    let creds = format!(
        "url={url}\nusername={}\npassword={}\n",
        token.username, token.value
    );
    let out = run_git_with_stdin(
        git_base_command()?.args(["credential", "approve"]),
        Duration::from_secs(30),
        &creds,
    )
    .context("failed to execute 'git credential approve'")?;
    if out.status.success() {
        Ok(())
    } else {
        bail!(
            "can't configure git credentials: {}",
            String::from_utf8_lossy(&out.stderr).trim()
        );
    }
}

fn dir_is_empty(dir: &Path) -> Result<bool> {
    if !dir.exists() {
        return Ok(true);
    }
    let mut entries = fs::read_dir(dir)
        .with_context(|| format!("can't list repo directory {}", dir.display()))?;
    Ok(entries.next().is_none())
}

fn has_git_lock_file(dir: &Path) -> Result<Option<PathBuf>> {
    let lock_file = dir.join(".git").join("shallow.lock");
    match fs::metadata(&lock_file) {
        Ok(_) => Ok(Some(lock_file)),
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => Ok(None),
        Err(e) => {
            Err(e).with_context(|| format!("error calling stat on file {}", lock_file.display()))
        }
    }
}

fn sanity_check_repo(repo: &Repo) -> bool {
    match dir_is_empty(&repo.root) {
        Err(e) => {
            tracing::warn!(
                component = "repo-sync",
                error = %format!("{e:#}"),
                action = "degraded",
                "can't list repo directory"
            );
            return false;
        }
        Ok(true) => return false,
        Ok(false) => {}
    }
    let root = repo.root.to_string_lossy();
    let toplevel = git_base_command()
        .ok()
        .and_then(|mut cmd| git_stdout(cmd.args(["-C", &root, "rev-parse", "--show-toplevel"])));
    match toplevel {
        Some(top) => {
            if top.trim() != repo.root.to_string_lossy().trim() {
                tracing::warn!(
                    component = "repo-sync",
                    root = %repo.root.display(),
                    toplevel = %top,
                    error = "repo directory is under another repo",
                    action = "degraded",
                    "repo directory is under another repo"
                );
                return false;
            }
        }
        None => {
            tracing::warn!(
                component = "repo-sync",
                root = %repo.root.display(),
                error = "rev-parse --show-toplevel returned empty output",
                action = "degraded",
                "can't get repo toplevel"
            );
            return false;
        }
    }
    let fsck = git_base_command().and_then(|mut cmd| {
        run_git(
            cmd.args(["-C", &root, "fsck", "--no-progress", "--connectivity-only"]),
            "fsck --no-progress --connectivity-only",
        )
    });
    if fsck.is_err() {
        return false;
    }
    match has_git_lock_file(&repo.root) {
        Err(e) => {
            tracing::warn!(
                component = "repo-sync",
                error = %format!("{e:#}"),
                action = "degraded",
                "repo check failed"
            );
            false
        }
        Ok(Some(path)) => {
            tracing::warn!(
                component = "repo-sync",
                root = %repo.root.display(),
                lock_file = %path.display(),
                error = "repo contains lock file",
                action = "degraded",
                "repo contains lock file"
            );
            false
        }
        Ok(None) => true,
    }
}

/// Clears a repository that failed its checks for a new `git init` and keeps
/// its history: the sessions and jobs that borrow the objects read them at this
/// path. The next fetch brings back what is missing; the kept boundary of the
/// shallow history makes it reach back as far as before. A pack that cannot be
/// read is removed, because git refuses to fetch over it.
fn repair_repo(repo: &Repo) -> Result<()> {
    let git_dir = repo.root.join(".git");
    let has_history = fs::symlink_metadata(&git_dir).is_ok_and(|m| m.is_dir())
        && fs::symlink_metadata(git_dir.join("objects")).is_ok_and(|m| m.is_dir());
    if !has_history {
        return remove_dir_contents(&repo.root, &[]);
    }
    tracing::warn!(
        component = "repo-sync",
        root = %repo.root.display(),
        error = "the repository failed its checks",
        action = "repair",
        "repairing the repository, its history is kept"
    );
    remove_dir_contents(&repo.root, &[".git"])?;
    remove_dir_contents(&git_dir, &["objects", "shallow", DEPTH_FILE])?;
    remove_empty_objects(&git_dir.join("objects"));
    let packs = git_dir.join("objects").join("pack");
    for entry in fs::read_dir(&packs).into_iter().flatten().flatten() {
        let pack = entry.path();
        if pack.extension().is_none_or(|e| e != "pack") {
            continue;
        }
        let index = pack.with_extension("idx");
        let readable = run_git(
            git_base_command()?.arg("verify-pack").arg(&index),
            "verify-pack",
        );
        if readable.is_ok() {
            continue;
        }
        tracing::warn!(
            component = "repo-sync",
            pack = %pack.display(),
            error = "unreadable pack",
            action = "removed",
            "removed a damaged pack; its content is fetched again"
        );
        for part in ["idx", "rev", "bitmap", "pack"] {
            let path = pack.with_extension(part);
            if path.exists() {
                fs::remove_file(&path)
                    .with_context(|| format!("failed to remove {}", path.display()))?;
            }
        }
    }
    Ok(())
}

/// Removes the empty object files a crash of the node can leave; git refuses to
/// fetch an object whose file exists.
fn remove_empty_objects(objects: &Path) {
    for dir in fs::read_dir(objects).into_iter().flatten().flatten() {
        if dir.file_name().len() != 2 {
            continue;
        }
        for object in fs::read_dir(dir.path()).into_iter().flatten().flatten() {
            if object.metadata().is_ok_and(|m| m.is_file() && m.len() == 0) {
                let _ = fs::remove_file(object.path());
            }
        }
    }
}

/// Removes everything in `dir` except the entries named in `keep`.
fn remove_dir_contents(dir: &Path, keep: &[&str]) -> Result<()> {
    let entries = fs::read_dir(dir).with_context(|| format!("failed to read {}", dir.display()))?;
    let mut first_error: Option<anyhow::Error> = None;
    for entry in entries.flatten() {
        if keep.iter().any(|k| entry.file_name() == *k) {
            continue;
        }
        let path = entry.path();
        let res = if entry.file_type().map(|t| t.is_dir()).unwrap_or(false) {
            remove_dir_all(&path)
        } else {
            fs::remove_file(&path).with_context(|| format!("failed to remove {}", path.display()))
        };
        if let Err(e) = res {
            tracing::warn!(
                component = "repo-sync",
                path = %path.display(),
                error = %format!("{e:#}"),
                action = "degraded",
                "failed to remove file"
            );
            if first_error.is_none() {
                first_error = Some(e);
            }
        }
    }
    match first_error {
        Some(e) => Err(e),
        None => Ok(()),
    }
}

/// Ensures `<root>` is a usable git repo with `origin` set (git-sync `initRepo`).
/// The complete configuration of a repository of repo-sync. The remote
/// "origin" has a special meaning (e.g. in relative-path submodules), exactly
/// like git-sync handles it.
fn repo_git_config(url: &str) -> Result<String> {
    if url.chars().any(char::is_control) {
        bail!("repo-sync: a repository URL must not contain control characters");
    }
    let quoted = url.replace('\\', "\\\\").replace('"', "\\\"");
    Ok(format!(
        "[core]\n\trepositoryformatversion = 0\n\tfilemode = true\n\tbare = false\n\tlogallrefupdates = true\n[remote \"origin\"]\n\turl = \"{quoted}\"\n\tfetch = +refs/heads/*:refs/remotes/origin/*\n"
    ))
}

/// Takes back control of the git directory of `repo` before git reads it: the
/// volume is shared, and a planted configuration would name programs that git
/// starts with the credentials of repo-sync (credential helper, ssh command,
/// filter, proxy) or another address for the token. The configuration is
/// replaced when it differs in any way, and the files that redirect git or
/// assign filters are removed. Returns false when `.git` is no directory of
/// its own (a link, a `gitdir:` file, missing).
fn own_git_dir(repo: &Repo) -> Result<bool> {
    let git_dir = repo.root.join(".git");
    if !fs::symlink_metadata(&git_dir).is_ok_and(|m| m.is_dir()) {
        return Ok(false);
    }
    for name in [
        "commondir",
        "config.worktree",
        "info/attributes",
        "objects/info/alternates",
    ] {
        let path = git_dir.join(name);
        match fs::symlink_metadata(&path) {
            Err(_) => continue,
            Ok(m) if m.is_dir() => remove_dir_all(&path)?,
            Ok(_) => fs::remove_file(&path)
                .with_context(|| format!("failed to remove {}", path.display()))?,
        }
        tracing::warn!(
            component = "repo-sync",
            path = %path.display(),
            error = "unexpected file in the git directory",
            action = "removed",
            "removed a file that repo-sync did not create"
        );
    }
    let wanted = repo_git_config(&strip_url_userinfo(&repo.url))?;
    let path = git_dir.join("config");
    let regular = fs::symlink_metadata(&path).is_ok_and(|m| m.is_file());
    if regular && fs::read(&path).is_ok_and(|have| have == wanted.as_bytes()) {
        return Ok(true);
    }
    // Renamed into place: a reader never sees half a file, and a planted link
    // is replaced instead of followed.
    let mut file = tempfile::Builder::new()
        .prefix(".repo-sync-config")
        .permissions(fs::Permissions::from_mode(0o644))
        .tempfile_in(&git_dir)
        .with_context(|| format!("failed to write in {}", git_dir.display()))?;
    std::io::Write::write_all(&mut file, wanted.as_bytes())?;
    if fs::symlink_metadata(&path).is_ok_and(|m| m.is_dir()) {
        remove_dir_all(&path)?;
    }
    file.persist(&path)
        .with_context(|| format!("failed to replace {}", path.display()))?;
    Ok(true)
}

fn init_repo(repo: &Repo) -> Result<()> {
    let mut need_git_init = false;

    match fs::metadata(&repo.root) {
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => {
            fs::create_dir_all(&repo.root)
                .with_context(|| format!("failed to create repo root {}", repo.root.display()))?;
            need_git_init = true;
        }
        Err(e) => return Err(e).with_context(|| format!("stat {} failed", repo.root.display())),
        Ok(m) if !m.is_dir() => {
            bail!(
                "repo root {} exists but is not a directory",
                repo.root.display()
            );
        }
        Ok(_) => {
            let own = own_git_dir(repo)?;
            if own {
                // Left by a git that was killed; the lock of the root is held,
                // so no other git writes here.
                cleanup_git_locks(&repo.root.join(".git"));
            }
            if !own || !sanity_check_repo(repo) {
                repair_repo(repo)?;
                need_git_init = true;
            }
        }
    }

    if need_git_init {
        // Running `git init` in an existing repo is safe (per git docs).
        let root = repo.root.to_string_lossy();
        run_git(
            git_base_command()?.args(["-C", &root, "init", "-b", "git-sync"]),
            "init -b git-sync",
        )
        .with_context(|| format!("failed to init repo {}", repo.root.display()))?;
        if !own_git_dir(repo)? || !sanity_check_repo(repo) {
            bail!(
                "can't initialize git repo directory {}",
                repo.root.display()
            );
        }
    }
    Ok(())
}

fn remove_dir_all(path: &Path) -> Result<()> {
    // Checkout trees are made read-only (write bits stripped); removing them requires write permission on the directories being emptied. Re-add the owner write bits first, then remove.
    if path.is_dir() {
        let _ = make_writable_recursively(path);
    }
    fs::remove_dir_all(path)
        .or_else(|e| {
            if e.kind() == std::io::ErrorKind::NotFound {
                Ok(())
            } else {
                Err(e)
            }
        })
        .with_context(|| format!("failed to remove {}", path.display()))
}

fn make_writable_recursively(path: &Path) -> std::io::Result<()> {
    let meta = fs::symlink_metadata(path)?;
    if meta.file_type().is_symlink() {
        return Ok(());
    }
    let mut perms = meta.permissions();
    perms.set_mode(meta.permissions().mode() | 0o700);
    fs::set_permissions(path, perms)?;
    if meta.is_dir() {
        for entry in fs::read_dir(path)? {
            let _ = make_writable_recursively(&entry?.path());
        }
    }
    Ok(())
}

fn strip_write_bits(path: &Path) -> std::io::Result<()> {
    let meta = fs::symlink_metadata(path)?;
    if meta.file_type().is_symlink() {
        return Ok(());
    }
    let mut perms = meta.permissions();
    perms.set_mode(perms.mode() & !0o222);
    fs::set_permissions(path, perms)?;
    if meta.is_dir() {
        for entry in fs::read_dir(path)? {
            strip_write_bits(&entry?.path())?;
        }
    }
    Ok(())
}

/// `<workspace>/<name>` was the link to a repository in an earlier release and
/// is the folder of a project now: the link makes room for the folder.
fn replace_legacy_link(contexts_dir: &Path) -> Result<()> {
    let is_contexts = contexts_dir
        .file_name()
        .is_some_and(|n| n == crate::core::workspace_layout::CONTEXTS_DIR);
    match contexts_dir.parent() {
        Some(project) if is_contexts && project.is_symlink() => fs::remove_file(project)
            .with_context(|| format!("failed to replace the link {}", project.display())),
        _ => Ok(()),
    }
}

/// Atomically points `link` at the relative `worktree` path (git-sync `publishSymlink`).
pub fn publish_symlink(repo: &Repo, worktree: &Worktree) -> Result<()> {
    let link_dir = repo
        .link
        .parent()
        .ok_or_else(|| anyhow::anyhow!("link '{}' has no parent", repo.link.display()))?;
    replace_legacy_link(link_dir)?;
    fs::create_dir_all(link_dir)
        .with_context(|| format!("failed to create symlink dir {}", link_dir.display()))?;

    let target = relative_path(link_dir, worktree.path()).with_context(|| {
        format!(
            "failed to compute relative link target for {}",
            worktree.path().display()
        )
    })?;

    const TMP_LINK: &str = "tmp-link";
    let tmp = link_dir.join(TMP_LINK);
    let _ = fs::remove_file(&tmp);
    std::os::unix::fs::symlink(&target, &tmp).with_context(|| {
        format!(
            "failed to create tmp symlink {} -> {}",
            tmp.display(),
            target.display()
        )
    })?;
    fs::rename(&tmp, &repo.link).with_context(|| {
        format!(
            "failed to flip symlink {} -> {}",
            repo.link.display(),
            target.display()
        )
    })?;
    Ok(())
}

/// Relative path of `target` from `base` (git-sync `filepath.Rel`).
pub fn relative_path(base: &Path, target: &Path) -> std::io::Result<PathBuf> {
    if base.is_absolute() != target.is_absolute() {
        return Err(std::io::Error::new(
            std::io::ErrorKind::InvalidInput,
            "cannot make relative path between absolute and relative paths",
        ));
    }
    let base = base.components().collect::<Vec<_>>();
    let target = target.components().collect::<Vec<_>>();
    let common = base
        .iter()
        .zip(target.iter())
        .take_while(|(b, t)| b == t)
        .count();
    let mut result = PathBuf::new();
    for _ in common..base.len() {
        result.push("..");
    }
    for c in &target[common..] {
        result.push(c.as_os_str());
    }
    Ok(result)
}

fn current_worktree(repo: &Repo) -> Result<Option<Worktree>> {
    let target = match fs::read_link(&repo.link) {
        Ok(t) => t,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return Ok(None),
        Err(e) => {
            return Err(e).with_context(|| format!("failed to read link {}", repo.link.display()))
        }
    };
    let resolved = if target.is_absolute() {
        target
    } else {
        let dir = repo
            .link
            .parent()
            .ok_or_else(|| anyhow::anyhow!("link '{}' has no parent", repo.link.display()))?;
        dir.join(&target)
    };
    // The resolved path may contain `..` components (the link target is relative); normalize it so the `starts_with` check is exact.
    let normalized = lexical_normalize(&resolved);
    if repo.worktrees().is_dir() && normalized.starts_with(repo.worktrees()) {
        Ok(Some(Worktree(normalized)))
    } else {
        Ok(None)
    }
}

fn lexical_normalize(path: &Path) -> PathBuf {
    use std::path::Component;
    let mut out = PathBuf::new();
    for c in path.components() {
        match c {
            Component::CurDir => {}
            Component::ParentDir => {
                // Pop the last normal component if present; never cross the root or a prefix.
                let popped = out.pop();
                if !popped {
                    out.push("..");
                }
            }
            other => out.push(other.as_os_str()),
        }
    }
    out
}

fn current_linked_sha(repo: &Repo) -> Option<String> {
    current_worktree(repo).ok().flatten().map(|w| w.hash())
}

/// The suffix of the folder a generated empty repository is moved to while its
/// link is published.
const GENERATED_SUFFIX: &str = ".kubeadp-generated";

/// The subject of the empty commit the start script of the Agent makes for a
/// project without repositories. The operator has the same text in
/// `initialCommitSubject`; its test reads this line.
pub const GENERATED_SUBJECT: &str = "kubeadp: initial commit for project ";

/// Output of a git command on the repository `git_dir`; a failure is an error,
/// never an empty answer.
fn git_answer(git_dir: &Path, args: &[&str]) -> Result<String> {
    let mut cmd = git_base_command()?;
    cmd.arg("--git-dir").arg(git_dir).args(args);
    let out = run_git_with_timeout(&mut cmd, Duration::from_secs(60))
        .with_context(|| format!("failed to execute 'git {}'", args.join(" ")))?;
    if !out.status.success() {
        bail!(
            "git {} failed: {}",
            args.join(" "),
            String::from_utf8_lossy(&out.stderr).trim()
        );
    }
    Ok(String::from_utf8_lossy(&out.stdout).trim().to_string())
}

/// What `dir` holds beyond the empty repository generated for `project`, or
/// `None` when it is untouched. The answer allows a deletion, so whatever
/// cannot be read is an error.
fn work_in_generated_repo(dir: &Path, project: &str) -> Result<Option<String>> {
    let found = |what: &str| Ok(Some(what.to_string()));
    let git_dir = dir.join(".git");
    for entry in fs::read_dir(dir).with_context(|| format!("cannot read {}", dir.display()))? {
        let name = entry
            .with_context(|| format!("cannot read {}", dir.display()))?
            .file_name();
        if name != ".git" {
            return Ok(Some(format!("the file or folder '{}'", name.display())));
        }
    }
    match fs::symlink_metadata(&git_dir) {
        Ok(m) if m.is_dir() => {}
        Ok(_) => return found("a .git that is not a folder"),
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return found("no Git repository"),
        Err(e) => return Err(e).with_context(|| format!("cannot read {}", git_dir.display())),
    }

    if git_answer(&git_dir, &["log", "-1", "--format=%s", "HEAD"])?
        != format!("{GENERATED_SUBJECT}{project}")
    {
        return found("commits");
    }
    if !git_answer(&git_dir, &["ls-tree", "HEAD"])?.is_empty() {
        return found("a commit with files");
    }
    if git_answer(&git_dir, &["worktree", "list", "--porcelain"])?
        .lines()
        .filter(|l| l.starts_with("worktree "))
        .count()
        != 1
    {
        return found("linked worktrees");
    }
    if git_answer(&git_dir, &["for-each-ref"])?.lines().count() != 1 {
        return found("a second branch, a tag or a stash");
    }
    // The object store as a whole, so that a commit that was reset away, a
    // dropped stash, a deleted branch and a staged file count as work too.
    let generated = [
        git_answer(&git_dir, &["rev-parse", "HEAD"])?,
        git_answer(&git_dir, &["rev-parse", "HEAD^{tree}"])?,
    ];
    let objects = git_answer(
        &git_dir,
        &[
            "cat-file",
            "--batch-all-objects",
            "--batch-check=%(objectname)",
        ],
    )?;
    if objects.lines().any(|o| !generated.iter().any(|g| g == o)) {
        return found("commits or files that no branch holds any more");
    }
    Ok(None)
}

/// Fails unless `dir` is the untouched generated repository of `project`.
fn require_untouched(repo: &Repo, dir: &Path, project: &str) -> Result<()> {
    let link = repo.link.display();
    let remedy = "move the folder to another place; the next cycle puts the repository there";
    match work_in_generated_repo(dir, project) {
        Ok(None) => Ok(()),
        Ok(Some(found)) => bail!(
            "the folder {link} is in the place of the repository '{}' and is kept, because it holds {found}; {remedy}",
            repo.name
        ),
        Err(e) => bail!(
            "the folder {link} is in the place of the repository '{}' and is kept, because it could not be checked for work ({e:#}); {remedy}",
            repo.name
        ),
    }
}

/// The project whose generated repository can stand at the link: the start
/// script creates it as `<project>/contexts/<project>`.
fn generated_project(link: &Path) -> Option<String> {
    let project = link.file_name()?.to_str()?;
    let contexts = link.parent()?;
    let generated = contexts.file_name()? == crate::core::workspace_layout::CONTEXTS_DIR
        && contexts.parent()?.file_name()? == project;
    generated.then(|| project.to_string())
}

fn is_folder(path: &Path) -> bool {
    fs::symlink_metadata(path).is_ok_and(|m| m.is_dir())
}

fn aside_path(repo: &Repo) -> PathBuf {
    PathBuf::from(format!("{}{GENERATED_SUFFIX}", repo.link.display()))
}

/// Ends a replacement that was interrupted: without a link the folder goes
/// back, otherwise it is removed when it is still untouched.
fn settle_interrupted_replacement(repo: &Repo, project: &str) -> Result<()> {
    let aside = aside_path(repo);
    if !is_folder(&aside) {
        return Ok(());
    }
    if let Err(e) = fs::symlink_metadata(&repo.link) {
        if e.kind() != std::io::ErrorKind::NotFound {
            return Err(e).with_context(|| format!("cannot read {}", repo.link.display()));
        }
        return fs::rename(&aside, &repo.link)
            .with_context(|| format!("failed to move {} back", aside.display()));
    }
    match work_in_generated_repo(&aside, project) {
        Ok(None) => remove_dir_all(&aside),
        other => {
            tracing::warn!(component = "repo-sync", repo = %repo.name, folder = %aside.display(), error = ?other, action = "kept", "a folder of an interrupted replacement is kept");
            Ok(())
        }
    }
}

/// Publishes the first link of a repository whose place is taken by the
/// generated repository of `project`. The folder is checked again after it was
/// moved, when nobody finds it at its path any more, and goes back when
/// anything fails.
fn publish_over_generated_repo(repo: &Repo, worktree: &Worktree, project: &str) -> Result<()> {
    let aside = aside_path(repo);
    fs::rename(&repo.link, &aside)
        .with_context(|| format!("failed to move {} aside", repo.link.display()))?;
    let published =
        require_untouched(repo, &aside, project).and_then(|()| publish_symlink(repo, worktree));
    if let Err(e) = published {
        fs::rename(&aside, &repo.link)
            .with_context(|| format!("failed to move {} back after: {e:#}", aside.display()))?;
        return Err(e);
    }
    // The link stands: a folder that cannot be removed is no failed sync.
    if let Err(e) = remove_dir_all(&aside) {
        tracing::warn!(component = "repo-sync", repo = %repo.name, folder = %aside.display(), error = %format!("{e:#}"), action = "kept", "the generated empty repository could not be removed");
    }
    Ok(())
}

/// Tells the worker whether a folder is in the place of the repository, so no
/// run starts in it. Runs before the worker starts and after each sync.
fn announce_place(repo: &Repo) -> Result<()> {
    let Some(marker) = crate::core::source::place_taken_marker(&repo.root) else {
        return Ok(());
    };
    if is_folder(&repo.link) {
        if let Some(dir) = marker.parent() {
            fs::create_dir_all(dir)
                .with_context(|| format!("failed to create {}", dir.display()))?;
        }
        return fs::write(&marker, "")
            .with_context(|| format!("failed to write {}", marker.display()));
    }
    // A real checkout stands: the marker goes, so runs may start. When no
    // checkout exists yet the marker is left in place (or written later by
    // a failed sync) so the reason survives.
    if !repo.link.exists() {
        return Ok(());
    }
    match fs::remove_file(&marker) {
        Err(e) if e.kind() != std::io::ErrorKind::NotFound => {
            Err(e).with_context(|| format!("failed to remove {}", marker.display()))
        }
        _ => Ok(()),
    }
}

/// Leaves the marker that says the checkout of `repo` is not in its place yet,
/// holding the one-line `reason` (no credential). `announce_place` removes it
/// after the first successful sync.
fn announce_no_checkout(repo: &Repo, reason: &str) -> Result<()> {
    let Some(marker) = crate::core::source::place_taken_marker(&repo.root) else {
        return Ok(());
    };
    if let Some(dir) = marker.parent() {
        fs::create_dir_all(dir).with_context(|| format!("failed to create {}", dir.display()))?;
    }
    let one_line = reason.split_whitespace().collect::<Vec<_>>().join(" ");
    fs::write(&marker, format!("{one_line}\n"))
        .with_context(|| format!("failed to write {}", marker.display()))
}

/// Prunes worktrees beyond the keep-count grace period; returns count removed.
fn remove_stale_worktrees(repo: &Repo, keep_prev: usize) -> usize {
    let Ok(entries) = fs::read_dir(repo.worktrees()) else {
        return 0;
    };
    let mut dirs: Vec<(String, std::time::SystemTime)> = Vec::new();
    for entry in entries.flatten() {
        let name = entry.file_name();
        let name_str = name.to_string_lossy();
        if !entry.file_type().map(|t| t.is_dir()).unwrap_or(false) {
            continue;
        }
        let mtime = entry
            .metadata()
            .and_then(|m| m.modified())
            .unwrap_or(std::time::SystemTime::UNIX_EPOCH);
        dirs.push((name_str.into_owned(), mtime));
    }
    dirs.sort_by_key(|(_, mtime)| std::cmp::Reverse(*mtime));
    let linked = current_linked_sha(repo);
    let mut kept = 0usize;
    let mut removed = 0usize;
    for (name, _) in dirs {
        if Some(&name) == linked.as_ref() {
            kept += 1;
            continue;
        }
        if kept < keep_prev {
            kept += 1;
            continue;
        }
        if let Err(e) = remove_worktree(repo, &repo.worktree_for(&name)) {
            tracing::warn!(
                component = "repo-sync",
                worktree = %repo.worktrees().join(&name).display(),
                error = %format!("{e:#}"),
                action = "degraded",
                "failed to prune old worktree"
            );
        } else {
            removed += 1;
        }
    }
    removed
}

fn remove_worktree(repo: &Repo, worktree: &Worktree) -> Result<()> {
    let path = worktree.path();
    if path.exists() {
        let _ = make_writable_recursively(path);
        fs::remove_dir_all(path)
            .with_context(|| format!("failed to remove worktree directory {}", path.display()))?;
    }
    // `worktree prune` keeps a locked entry, and git would then read the
    // `commondir` of a planted one: the entry goes with its worktree.
    if let Some(name) = path.file_name() {
        let admin = repo.root.join(".git").join("worktrees").join(name);
        if fs::symlink_metadata(&admin).is_ok_and(|m| m.is_dir()) {
            remove_dir_all(&admin)?;
        }
    }
    run_git(
        git_base_command()?.args([
            "-C",
            &repo.root.to_string_lossy(),
            "worktree",
            "prune",
            "--verbose",
        ]),
        "worktree prune --verbose",
    )?;
    Ok(())
}

/// Housekeeping after a new checkout: prunes worktrees and packs the objects
/// into one file. No object is deleted, also none that no ref names any more: a
/// session or job may still stand on it.
fn cleanup(repo: &Repo) {
    if remove_stale_worktrees(repo, DEFAULT_KEEP_PREV) == 0 {
        return;
    }
    let root = repo.root.to_string_lossy();
    let steps: [&[&str]; 3] = [
        &["worktree", "prune", "--verbose"],
        &["pack-refs", "--all"],
        &["repack", "-q", "-a", "-d", "--keep-unreachable"],
    ];
    for step in steps {
        let done = git_base_command()
            .and_then(|mut cmd| run_git(cmd.args(["-C", &root]).args(step), &step.join(" ")));
        if let Err(e) = done {
            tracing::warn!(component = "repo-sync", error = %format!("{e:#}"), action = "retry", "repository housekeeping failed");
            return;
        }
    }
}

/// How much history a fetch asks for. The depth applies to the first fetch;
/// afterwards git continues from what is there, because a fetch with a depth
/// would cut the history off again and leave a session without a common ancestor
/// with the new commits. A larger depth in the configuration deepens the
/// history, 0 completes it, a smaller one changes nothing.
fn history_args(repo: &Repo) -> Result<Vec<String>> {
    let recorded = fs::read_to_string(repo.root.join(".git").join(DEPTH_FILE))
        .ok()
        .and_then(|s| s.trim().parse::<u32>().ok());
    if repo.depth == 0 {
        let shallow = is_shallow(repo)?;
        return Ok(shallow
            .then(|| "--unshallow".to_string())
            .into_iter()
            .collect());
    }
    if repo.root.join(".git").join("shallow").is_file() {
        return Ok(match recorded {
            Some(had) if had < repo.depth => vec![format!("--deepen={}", repo.depth - had)],
            Some(_) => Vec::new(),
            // A checkout of an earlier release (no record, refs of its own):
            // the first fetch of all branches sets the boundary for each.
            None if current_linked_sha(repo).is_some() => vec![format!("--depth={}", repo.depth)],
            // A repair: the kept boundary says how far back to go.
            None => Vec::new(),
        });
    }
    // No boundary: the history is complete, or a repair lost the record of it
    // and has to bring back everything.
    let root = repo.root.to_string_lossy();
    let has_refs = git_stdout(git_base_command()?.args([
        "-C",
        &root,
        "for-each-ref",
        "--count=1",
        "refs/remotes",
    ]))
    .is_some_and(|o| !o.is_empty());
    Ok(if has_refs || recorded.is_some() {
        Vec::new()
    } else {
        vec![format!("--depth={}", repo.depth)]
    })
}

/// Fetches the ref of the checkout and all branches. The ref comes first, so
/// `FETCH_HEAD` names it.
fn fetch_ref(repo: &Repo) -> Result<()> {
    let mut args: Vec<String> = vec![
        "-C".to_string(),
        repo.root.to_string_lossy().into_owned(),
        "fetch".to_string(),
        repo.url.clone(),
        repo.reference.clone(),
        "+refs/heads/*:refs/remotes/origin/*".to_string(),
        "--verbose".to_string(),
        "--no-progress".to_string(),
        "--prune".to_string(),
        "--no-auto-gc".to_string(),
    ];
    args.extend(history_args(repo)?);
    let out = run_git_with_timeout(git_base_command()?.args(&args), repo.fetch_timeout)
        .with_context(|| {
            format!(
                "failed to fetch '{}' from {} ({}s timeout)",
                repo.reference,
                redact_url(&repo.url),
                repo.fetch_timeout.as_secs()
            )
        })?;
    if !out.status.success() {
        cleanup_git_locks(&repo.root);
        bail!(
            "fetch '{}' from {} failed: {}",
            repo.reference,
            redact_url(&repo.url),
            String::from_utf8_lossy(&out.stderr).trim()
        );
    }
    cleanup_git_locks(&repo.root);
    let record = repo.root.join(".git").join(DEPTH_FILE);
    let depth = fs::read_to_string(&record)
        .ok()
        .and_then(|s| s.trim().parse::<u32>().ok())
        .map_or(repo.depth, |had| had.max(repo.depth));
    fs::write(&record, depth.to_string())
        .with_context(|| format!("failed to write {}", record.display()))?;
    Ok(())
}

fn is_shallow(repo: &Repo) -> Result<bool> {
    let root = repo.root.to_string_lossy();
    let out =
        git_stdout(git_base_command()?.args(["-C", &root, "rev-parse", "--is-shallow-repository"]))
            .ok_or_else(|| {
                anyhow::anyhow!(
                    "can't determine repo shallowness for {}",
                    repo.root.display()
                )
            })?;
    match out.as_str() {
        "true" => Ok(true),
        "false" => Ok(false),
        other => bail!("unparseable bool from git rev-parse --is-shallow-repository: {other:?}"),
    }
}

fn resolve_fetched_hash(repo: &Repo) -> Result<String> {
    let root = repo.root.to_string_lossy();
    git_stdout(git_base_command()?.args(["-C", &root, "rev-parse", "FETCH_HEAD^{}"])).ok_or_else(
        || {
            anyhow::anyhow!(
                "'{}' did not resolve to a commit after fetching from {}",
                repo.reference,
                redact_url(&repo.url)
            )
        },
    )
}

fn cleanup_git_locks(dir: &Path) {
    if !dir.is_dir() {
        return;
    }
    if let Ok(entries) = fs::read_dir(dir) {
        for entry in entries.flatten() {
            let path = entry.path();
            let name = entry.file_name();
            if name.to_string_lossy().ends_with(".lock") {
                let _ = fs::remove_file(&path);
            } else if entry.file_type().map(|t| t.is_dir()).unwrap_or(false) {
                cleanup_git_locks(&path);
            }
        }
    }
}

fn ensure_worktree(repo: &Repo, sha: &str) -> Result<()> {
    let worktrees = repo.worktrees();
    fs::create_dir_all(&worktrees)
        .with_context(|| format!("failed to create {}", worktrees.display()))?;
    let worktree = repo.worktree_for(sha);
    // A leftover dir (partial or complete) must go: `worktree add` refuses to proceed otherwise ("'...' already exists"). Removing also prunes the git admin dir, so a fresh add works.
    remove_worktree(repo, &worktree)?;

    let root = repo.root.to_string_lossy();
    run_git(
        git_base_command()?.args([
            "-C",
            &root,
            "worktree",
            "add",
            "--force",
            "--detach",
            &worktree.path().to_string_lossy(),
            sha,
            "--no-checkout",
        ]),
        &format!(
            "worktree add --force --detach {} {sha} --no-checkout",
            worktree.path().display()
        ),
    )
    .with_context(|| {
        format!(
            "failed to create worktree {} for commit {sha}",
            worktree.path().display()
        )
    })?;

    configure_worktree(repo, sha, &worktree)?;
    strip_write_bits(worktree.path()).with_context(|| {
        format!(
            "failed to make checkout {} read-only",
            worktree.path().display()
        )
    })?;
    Ok(())
}

fn configure_worktree(repo: &Repo, sha: &str, worktree: &Worktree) -> Result<()> {
    let rel = relative_path(worktree.path(), &repo.root).with_context(|| {
        format!(
            "failed to compute relative path for {}",
            repo.root.display()
        )
    })?;
    // git stores a per-worktree admin dir under `<root>/.git/worktrees/<sha>` (git's internal name is `worktrees`, regardless of where the worktree directories themselves live on disk).
    let git_dir_ref = format!(
        "gitdir: {}\n",
        rel.join(".git").join("worktrees").join(sha).display()
    );
    fs::write(worktree.path().join(".git"), git_dir_ref).with_context(|| {
        format!(
            "failed to rewrite .git of worktree {}",
            worktree.path().display()
        )
    })?;

    let wt = worktree.path().to_string_lossy();
    run_git(
        git_base_command()?.args(["-C", &wt, "reset", "--hard", sha, "--"]),
        &format!("reset --hard {sha} --"),
    )
    .with_context(|| {
        format!(
            "failed to reset worktree {} to commit {sha}",
            worktree.path().display()
        )
    })?;
    update_submodules(repo, worktree)?;
    Ok(())
}

/// Validates `.gitmodules` and recursively initializes submodules when
/// `repo.recurse_submodules` is enabled. When disabled, performs no git call.
fn update_submodules(repo: &Repo, worktree: &Worktree) -> Result<()> {
    if !repo.recurse_submodules {
        return Ok(());
    }
    let entries = crate::core::contexts::validate_gitmodules(worktree.path())
        .with_context(|| format!("invalid .gitmodules in repository '{}'", repo.name))?;
    if entries.is_empty() {
        return Ok(());
    }
    let wt = worktree.path().to_string_lossy();
    let depth = (repo.depth > 0).then_some(repo.depth);
    let sub_args = crate::core::contexts::submodule_update_args(depth);
    let mut cmd = git_base_command()?;
    cmd.arg("-C")
        .arg(wt.as_ref())
        .args([
            "-c",
            "protocol.file.allow=never",
            "-c",
            "protocol.ext.allow=never",
        ])
        .args(&sub_args);
    let out = run_git_with_timeout(&mut cmd, repo.fetch_timeout).with_context(|| {
        format!(
            "failed to update submodules for repository '{}' ({}s timeout)",
            repo.name,
            repo.fetch_timeout.as_secs()
        )
    })?;
    if !out.status.success() {
        bail!(
            "submodule update failed for repository '{}': {}",
            repo.name,
            String::from_utf8_lossy(&out.stderr).trim()
        );
    }
    Ok(())
}

/// Returns whether a linked worktree still needs submodule population when
/// `repo.recurse_submodules` is enabled (always `false` when disabled).
fn worktree_missing_submodules(repo: &Repo, worktree: &Worktree) -> bool {
    if !repo.recurse_submodules {
        return false;
    }
    let Ok(entries) = crate::core::contexts::validate_gitmodules(worktree.path()) else {
        return true;
    };
    entries
        .iter()
        .any(|(_, rel)| !worktree.path().join(rel).join(".git").exists())
}

/// Number of commits in `new` that are not reachable from `old`, i.e. the
/// commits this update brings in. `None` when it cannot be determined (for
/// example the range or the count fails); the sync itself is unaffected.
fn count_new_commits(repo: &Repo, old: Option<&str>, new: &str) -> Option<u64> {
    // Run in the repo root: the objects of the fetch live there.
    let mut cmd = git_base_command().ok()?;
    cmd.arg("-C").arg(&repo.root);
    match old {
        // First sync for the worktree: every commit of the fetched ref is new.
        None | Some("") => cmd.args(["rev-list", "--count", new]),
        Some(old) => cmd.args(["rev-list", "--count", &format!("{old}..{new}")]),
    };
    git_stdout(&mut cmd)?.trim().parse::<u64>().ok()
}

/// Logs a *successful update* of a repository: one line per changed sync, with
/// the repository, ref, old and new revision and the number of new commits.
/// A sync that produced no change logs nothing (an unchanged repository is not
/// a state change a person can use, so it is not worth a line).
fn status_line(repo: &Repo, old: Option<&str>, new: &str, elapsed: Duration) {
    let new_commits = count_new_commits(repo, old, new);
    tracing::info!(
        component = "repo-sync",
        repo = %repo.name,
        r#ref = %repo.reference,
        old_rev = old.unwrap_or("-"),
        new_rev = %new,
        new_commits = new_commits,
        elapsed_ms = elapsed.as_millis() as u64,
        "repository updated"
    );
}

/// One sync cycle for one repo (git-sync `SyncRepo` order).
pub fn sync_one(repo: &Repo, token: Option<&TokenCtx>) -> Result<CycleOutcome> {
    let started = Instant::now();
    // Held until this cycle ends.
    let Some(_lock) = RootLock::try_acquire(&repo.root)? else {
        return Err(AnotherInstance(repo.root.clone()).into());
    };
    // git-sync SyncRepo order: credentials, init, current-worktree, fetch, resolve. Credentials only apply to real URLs (http/https/ssh): a scheme-less local-path remote needs none and `git credential approve` would reject it.
    if let Some(tok) = token {
        if repo.url.contains("://") {
            store_credentials(&repo.url, &tok.clone())?;
        }
    }
    init_repo(repo)?;
    // The project had no repositories before: its generated one may be in the
    // place of the link. Any other folder ends the cycle here.
    let project = generated_project(&repo.link);
    if let Some(project) = &project {
        settle_interrupted_replacement(repo, project)?;
    }
    let taken = is_folder(&repo.link);
    if taken {
        require_untouched(repo, &repo.link, project.as_deref().unwrap_or_default())?;
    }
    let current = if taken { None } else { current_worktree(repo)? };
    let old = current.as_ref().map(Worktree::hash);
    fetch_ref(repo)?;
    let sha = resolve_fetched_hash(repo)?;
    let elapsed = || started.elapsed();

    if old.as_deref() == Some(sha.as_str())
        && !current
            .as_ref()
            .is_some_and(|wt| worktree_missing_submodules(repo, wt))
    {
        // Already at the fetched commit; no update needed. Log nothing: an
        // unchanged sync is not a state change.
        return Ok(CycleOutcome::UpToDate {
            sha,
            elapsed: elapsed(),
        });
    }

    // Point the repo's own HEAD at the new ref so subsequent fetches are cheaper (git-sync `reset --soft <remoteHash> --`; the worktree itself is updated later).
    let root = repo.root.to_string_lossy();
    run_git(
        git_base_command()?.args(["-C", &root, "reset", "--soft", &sha, "--"]),
        &format!("reset --soft {sha} --"),
    )
    .with_context(|| {
        format!(
            "failed to reset repo {} to commit {sha}",
            repo.root.display()
        )
    })?;

    ensure_worktree(repo, &sha)?;
    let new_worktree = repo.worktree_for(&sha);
    match project.filter(|_| taken) {
        Some(project) => publish_over_generated_repo(repo, &new_worktree, &project),
        None => publish_symlink(repo, &new_worktree),
    }
    .with_context(|| {
        format!(
            "failed to flip symlink {} to commit {sha}",
            repo.link.display()
        )
    })?;
    announce_place(repo)?;
    status_line(repo, old.as_deref(), &sha, elapsed());
    Ok(CycleOutcome::Updated {
        old_sha: old,
        new_sha: sha,
        elapsed: elapsed(),
    })
}

/// Runs one cycle per repo (`repo-sync --once`, before the server starts).
/// Every repository is tried and none of them stops the start: a repository
/// that fails keeps its marker beside the source with the reason and is
/// retried by the loop, while the Agent starts with the checkouts it has.
/// Only an error that is not about one repository (git setup) still ends the
/// start.
pub fn run_once(cfg: &RepoSyncConfig) -> Result<()> {
    setup_git_defaults()?;
    for repo in &cfg.repos {
        announce_place(repo)?;
        match refresh_repo_token(cfg, repo).and_then(|token| sync_one(repo, token.as_ref())) {
            Ok(_) => cleanup(repo),
            Err(e) if e.downcast_ref::<AnotherInstance>().is_some() => {
                tracing::info!(
                    component = "repo-sync",
                    root = %repo.root.display(),
                    "another instance is running for root; exiting"
                );
                return Ok(());
            }
            // `exists` follows the link: it is true only for a real checkout.
            // An existing checkout keeps the Agent; a missing one leaves the
            // marker with the reason. Either way the start moves on.
            Err(e) => {
                let err_msg = format!("{e:#}");
                tracing::warn!(
                    component = "repo-sync",
                    repo = %repo.name,
                    error = %err_msg,
                    action = "degraded",
                    "sync failed; the agent starts and the repository is retried"
                );
                if !repo.link.exists() {
                    announce_no_checkout(repo, &err_msg)?;
                }
            }
        }
    }
    Ok(())
}

/// Per-repository loop state: when it was last attempted and how many
/// consecutive failures it has accumulated (a success resets the count).
#[derive(Debug, Clone, Default)]
pub struct RepoState {
    pub last_attempt: Option<Instant>,
    pub consecutive_failures: u32,
}

impl RepoState {
    /// Whether the repository is due for an attempt at `now`: never attempted,
    /// or at least [`retry_interval`] (period, or backoff after failures) has
    /// elapsed since the last attempt.
    pub fn is_due(&self, now: Instant, period: Duration) -> bool {
        match self.last_attempt {
            None => true,
            Some(last) => {
                now.duration_since(last) >= retry_interval(period, self.consecutive_failures)
            }
        }
    }

    /// Records a successful attempt: the failure count resets, so the next
    /// attempt returns to the normal `period`.
    pub fn succeed(&mut self, now: Instant) {
        self.consecutive_failures = 0;
        self.last_attempt = Some(now);
    }

    /// Records a failed attempt: the consecutive count increases, so the next
    /// attempt is pushed back by the capped backoff.
    pub fn fail(&mut self, now: Instant) {
        self.consecutive_failures = self.consecutive_failures.saturating_add(1);
        self.last_attempt = Some(now);
    }
}

/// Whether `failures` consecutive failures of one repository should abort the
/// loop: only when `max_failures` is positive and the count has reached it.
/// `max_failures <= 0` (the default `0` and any negative value) never aborts,
/// so a single transient failure never takes the sidecar down.
pub fn should_abort(failures: u32, max_failures: i64) -> bool {
    max_failures > 0 && failures as i64 >= max_failures
}

/// The retry delay after `failures` consecutive failures:
/// `RETRY_BASE_SECS * 2^(failures-1)`, capped at the repository's own `period`
/// so a failing repository never stays stale longer than a healthy one. The
/// first retry comes after 30 s, then doubles, and never exceeds `period`.
pub fn backoff_delay(period: Duration, failures: u32) -> Duration {
    let base = Duration::from_secs(RETRY_BASE_SECS);
    let shift = failures.saturating_sub(1);
    let mut secs = base.as_secs();
    for _ in 0..shift {
        secs = secs.saturating_mul(2);
    }
    let delay = Duration::from_secs(secs);
    delay.min(period)
}

/// The wait before the next attempt for a repository with `failures`
/// consecutive failures: its normal `period` while healthy, a capped
/// exponential backoff after failures (base 30 s, doubling, never longer than
/// the period).
pub fn retry_interval(period: Duration, failures: u32) -> Duration {
    if failures == 0 {
        period
    } else {
        backoff_delay(period, failures)
    }
}

static END: std::sync::atomic::AtomicBool = std::sync::atomic::AtomicBool::new(false);

extern "C" fn request_end(_: libc::c_int) {
    END.store(true, std::sync::atomic::Ordering::SeqCst);
}

fn ended() -> bool {
    END.load(std::sync::atomic::Ordering::SeqCst)
}

/// Ends the loop on SIGTERM and SIGINT, after a sync in progress. The process is
/// PID 1 of its container: without a handler the kernel drops the signal and the
/// pod stays until the end of its grace period.
fn end_on_signal() {
    let handler = request_end as *const () as libc::sighandler_t;
    // SAFETY: the handler only stores to an atomic, which is async-signal-safe.
    unsafe {
        libc::signal(libc::SIGTERM, handler);
        libc::signal(libc::SIGINT, handler);
    }
}

/// Periodic loop (`repo-sync --loop`). Each repository is retried on its own
/// period; a failing repository backs off with capped exponential backoff
/// (base 30 s, doubling, never longer than its period), so one broken
/// repository never delays the others. The loop only aborts when
/// `max_failures` is positive and one repository reaches it; otherwise it never
/// gives up.
pub fn run_loop(cfg: &RepoSyncConfig) -> Result<()> {
    end_on_signal();
    setup_git_defaults()?;
    let mut states: HashMap<String, RepoState> = HashMap::new();
    loop {
        let now = Instant::now();
        for repo in &cfg.repos {
            if ended() {
                return Ok(());
            }
            let st = states.entry(repo.name.clone()).or_default();
            // Taken before the fetch: a request that comes in meanwhile may
            // want a commit this fetch does not see.
            let requests = open_requests(&repo.root);
            if requests.is_empty() && !st.is_due(now, repo.period) {
                continue;
            }
            let synced =
                refresh_repo_token(cfg, repo).and_then(|token| sync_one(repo, token.as_ref()));
            answer_requests(&requests, synced.is_ok());
            match synced {
                Ok(_) => {
                    crate::logging::succeeded(&format!("repo-sync:{}", repo.name));
                    st.succeed(Instant::now());
                    cleanup(repo);
                }
                Err(e) if e.downcast_ref::<AnotherInstance>().is_some() => {
                    tracing::info!(
                        component = "repo-sync",
                        root = %repo.root.display(),
                        "another instance is running for root; exiting"
                    );
                    return Ok(());
                }
                Err(e) => {
                    st.fail(Instant::now());
                    let err_msg = format!("{e:#}");
                    // A repository without a checkout never counts toward the
                    // abort: it is expected to keep retrying until the
                    // credential works, so it must not take the sidecar down.
                    let has_checkout = repo.link.exists();
                    if !has_checkout {
                        announce_no_checkout(repo, &err_msg)?;
                    }
                    let action = if has_checkout
                        && should_abort(st.consecutive_failures, cfg.max_failures)
                    {
                        "gave-up"
                    } else {
                        "retry"
                    };
                    let key = format!("repo-sync:{}", repo.name);
                    let decision = crate::logging::rate_check(
                        &key,
                        &crate::logging::FailureContext {
                            component: "repo-sync",
                            msg: "sync failed",
                            object_name: Some(&repo.name),
                            ..Default::default()
                        },
                        &err_msg,
                    );
                    if decision.should_log {
                        let suppressed = (decision.suppressed > 0).then_some(decision.suppressed);
                        tracing::warn!(
                            component = "repo-sync",
                            repo = %repo.name,
                            consecutive_failures = st.consecutive_failures,
                            error = %err_msg,
                            action = %action,
                            suppressed = suppressed,
                            "sync failed"
                        );
                    }
                    if has_checkout && should_abort(st.consecutive_failures, cfg.max_failures) {
                        return Err(anyhow::anyhow!(
                            "too many consecutive failures for '{}' ({} >= {}), aborting",
                            repo.name,
                            st.consecutive_failures,
                            cfg.max_failures
                        ));
                    }
                }
            }
        }
        sleep_until_next_due(cfg, &states);
        if ended() {
            return Ok(());
        }
    }
}

/// Sleeps until the next repository is due (its period, or its backoff after
/// failures). Backoff is computed per repository, so a broken repository never
/// holds up the others.
fn sleep_until_next_due(cfg: &RepoSyncConfig, states: &HashMap<String, RepoState>) {
    let now = Instant::now();
    // No repository can wait longer than its own period, so the largest period
    // is a safe initial bound.
    let mut wait = cfg
        .repos
        .iter()
        .map(|r| r.period)
        .max()
        .unwrap_or(Duration::from_secs(DEFAULT_PERIOD_SECS));
    for repo in &cfg.repos {
        let st = states.get(&repo.name);
        let failures = st.map(|st| st.consecutive_failures).unwrap_or(0);
        let interval = retry_interval(repo.period, failures);
        let due = match st.and_then(|st| st.last_attempt) {
            None => now,
            Some(last) => last + interval,
        };
        wait = wait.min(due.checked_duration_since(now).unwrap_or(Duration::ZERO));
    }
    if wait.is_zero() {
        wait = Duration::from_millis(10);
    }
    // A start of a session or job waits for the answer to its request.
    let until = now + wait;
    while let Some(left) = until.checked_duration_since(Instant::now()) {
        if ended() || cfg.repos.iter().any(|r| !open_requests(&r.root).is_empty()) {
            return;
        }
        std::thread::sleep(left.min(REQUEST_POLL));
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn file_cfg(repos: Vec<RepoFile>) -> RepoSyncFile {
        RepoSyncFile {
            repos,
            ..RepoSyncFile::new()
        }
    }

    #[test]
    fn should_abort_zero_and_negative_never_give_up() {
        // 0 (the default) and any negative value must never abort, so a single
        // transient failure never takes the sidecar down.
        assert!(!should_abort(1, 0), "max_failures 0 must never abort");
        assert!(!should_abort(100, 0), "max_failures 0 must never abort");
        assert!(
            !should_abort(1, -1),
            "negative max_failures must never abort"
        );
        assert!(
            !should_abort(1000, -100),
            "negative max_failures must never abort"
        );
        // No failures at all never aborts, regardless of the threshold.
        assert!(!should_abort(0, 3));
    }

    #[test]
    fn should_abort_positive_threshold() {
        // A positive N aborts exactly once a repository reaches N consecutive
        // failures, and not before.
        assert!(!should_abort(0, 1));
        assert!(should_abort(1, 1), "one failure must abort at threshold 1");
        assert!(
            !should_abort(1, 2),
            "one failure must not abort at threshold 2"
        );
        assert!(should_abort(2, 2), "two failures must abort at threshold 2");
        assert!(should_abort(5, 3), "more than the threshold aborts");
    }

    #[test]
    fn backoff_delay_doubles_from_base_and_caps_at_period() {
        // The first retry comes after 30 s, then doubles, and never waits
        // longer than the repository's own period.
        let period = Duration::from_secs(300);
        assert_eq!(backoff_delay(period, 1), Duration::from_secs(30));
        assert_eq!(backoff_delay(period, 2), Duration::from_secs(60));
        assert_eq!(backoff_delay(period, 3), Duration::from_secs(120));
        assert_eq!(backoff_delay(period, 4), Duration::from_secs(240));
        // From the fifth failure on the delay is capped at the period.
        assert_eq!(backoff_delay(period, 5), Duration::from_secs(300));
        assert_eq!(backoff_delay(period, 6), Duration::from_secs(300));
        assert_eq!(backoff_delay(period, 100), Duration::from_secs(300));
        // A short period caps the delay immediately: the retry delay is never
        // longer than the period.
        let short = Duration::from_secs(30);
        assert_eq!(backoff_delay(short, 1), Duration::from_secs(30));
        assert_eq!(backoff_delay(short, 2), Duration::from_secs(30));
        assert_eq!(backoff_delay(short, 10), Duration::from_secs(30));
    }

    #[test]
    fn backoff_delay_is_finite_for_zero_failures() {
        // Zero consecutive failures is not an error: the delay must be the
        // base 30 s (capped by the period), never an underflow.
        assert_eq!(
            backoff_delay(Duration::from_secs(300), 0),
            Duration::from_secs(30)
        );
    }

    #[test]
    fn retry_interval_uses_period_when_healthy_then_backoff() {
        let period = Duration::from_secs(300);
        assert_eq!(
            retry_interval(period, 0),
            period,
            "healthy repo keeps its period"
        );
        // First retry after 30 s, then doubling, capped at the period.
        assert_eq!(retry_interval(period, 1), Duration::from_secs(30));
        assert_eq!(retry_interval(period, 2), Duration::from_secs(60));
        assert_eq!(retry_interval(period, 4), Duration::from_secs(240));
        assert_eq!(retry_interval(period, 5), Duration::from_secs(300));
    }

    #[test]
    fn repo_state_due_success_resets_and_failure_backs_off() {
        let period = Duration::from_secs(300);
        let start = Instant::now();
        let mut st = RepoState::default();
        // Never attempted: due immediately.
        assert!(st.is_due(start, period));

        // A failure pushes the next attempt back 30 s (the base retry delay).
        st.fail(start);
        assert_eq!(st.consecutive_failures, 1);
        assert!(
            !st.is_due(start, period),
            "right after a failure it is not due"
        );
        assert!(
            st.is_due(start + Duration::from_secs(30), period),
            "after the base retry delay (30 s) it is due again"
        );

        // A further failure doubles the backoff to 60 s.
        st.fail(start + Duration::from_secs(30));
        assert_eq!(st.consecutive_failures, 2);
        assert!(
            !st.is_due(start + Duration::from_secs(60), period),
            "the second failure doubles the backoff to 60 s"
        );
        assert!(
            st.is_due(start + Duration::from_secs(90), period),
            "after the 60 s backoff it is due again"
        );

        // A success resets the count, so the next attempt returns to the period.
        st.succeed(start + Duration::from_secs(90));
        assert_eq!(st.consecutive_failures, 0);
        assert!(
            !st.is_due(start + Duration::from_secs(90), period),
            "a success is not immediately re-due"
        );
        assert!(
            st.is_due(start + Duration::from_secs(390), period),
            "after a success the normal period applies again"
        );
    }

    #[test]
    fn max_failures_default_is_never_give_up() {
        // The default config (max_failures unset) resolves to 0, which must be
        // a never-give-up threshold: even a large run of failures never aborts.
        let cfg = resolve_file_config(file_cfg(vec![RepoFile {
            name: "p".to_string(),
            url: "u".to_string(),
            link: Some("/l".to_string()),
            ..Default::default()
        }]))
        .unwrap();
        assert_eq!(cfg.max_failures, 0, "unset max_failures must default to 0");
        assert!(
            !should_abort(50, cfg.max_failures),
            "default must never abort"
        );
    }

    struct DirtyEnv;

    impl Drop for DirtyEnv {
        fn drop(&mut self) {
            std::env::remove_var("KUBEADP_REPO_SYNC_TOKEN");
            std::env::remove_var("GIT_TERMINAL_PROMPT");
            std::env::remove_var("KUBEADP_REPO_SYNC_RUNTIME_DIR");
            std::env::remove_var("KUBEADP_REPO_SYNC_TOKEN_ENV");
        }
    }

    fn token_for(value: &str) -> TokenCtx {
        TokenCtx {
            username: GIT_USERNAME.to_string(),
            value: value.to_string(),
        }
    }

    fn assert_token_not_in_argv(cmd: &Command, token: &str) {
        use std::os::unix::ffi::OsStrExt;
        let argv = cmd.get_args().map(|a| a.as_bytes().to_vec());
        for arg in argv {
            assert!(
                !arg.windows(token.len()).any(|w| w == token.as_bytes()),
                "the token leaked into git argv: {:?}",
                cmd.get_args().collect::<Vec<_>>()
            );
        }
    }

    /// Sets up an isolated runtime dir so the private gitconfig lives under a
    /// temp dir (never the real user's config).
    ///
    /// The runtime dir is a process-global env var, so all tests that touch it
    /// are serialized through the shared test env mutex.
    fn with_runtime_dir<F: FnOnce(&Path)>(f: F) {
        let _guard = crate::core::lock_test_env();
        let _d = DirtyEnv;
        let dir = tempfile::tempdir().unwrap();
        std::env::set_var(
            "KUBEADP_REPO_SYNC_RUNTIME_DIR",
            dir.path().to_string_lossy().to_string(),
        );
        f(dir.path());
    }

    #[test]
    fn store_credentials_feeds_token_only_via_stdin() {
        with_runtime_dir(|_| {
            let token = "sekrit-token-xyz";
            let ctx = token_for(token);
            // The `git credential approve` command never carries the token in
            // argv or the environment.
            let mut cmd = git_base_command().unwrap();
            cmd.args(["credential", "approve"]);
            assert_token_not_in_argv(&cmd, token);
            let envs = cmd.get_envs().collect::<Vec<_>>();
            for (k, v) in envs {
                assert!(
                    v.map(|v| v.to_string_lossy())
                        .map(|v| !v.contains(token))
                        .unwrap_or(true),
                    "the token leaked into the command environment via {k:?}"
                );
            }

            // Running it pipes the credential on stdin and succeeds.
            let url = "https://example.com/x.git";
            let res = store_credentials(url, &ctx);
            assert!(res.is_ok(), "credential approve must succeed: {res:?}");
        });
    }

    #[test]
    fn refresh_token_reads_file_each_call_and_trims() {
        let _lock = crate::core::lock_test_env();
        let _d = DirtyEnv;
        let dir = tempfile::tempdir().unwrap();
        let file = dir.path().join("token");
        std::fs::write(&file, " first-secret \n").unwrap();
        let cfg = RepoSyncConfig {
            token_file: Some(file.to_string_lossy().to_string()),
            ..RepoSyncConfig::default()
        };
        let t1 = refresh_token(&cfg).unwrap().expect("token");
        assert_eq!(t1.value, "first-secret");

        // Rotation: the same configuration re-reads the file.
        std::fs::write(&file, "second-secret").unwrap();
        let t2 = refresh_token(&cfg).unwrap().expect("token");
        assert_eq!(t2.value, "second-secret");
    }

    #[test]
    fn per_repo_token_env_is_parsed_and_overrides_the_file_level_token() {
        let cfg = parse_config_document(
            "test",
            r#"
[repo_sync]
token_env = "FILE_LEVEL_TOKEN"

[[repo_sync.repos]]
name = "gh"
url = "https://github.com/o/a.git"
link = "/workspace/a"
token_env = "KUBEADP_GIT_TOKEN_0"

[[repo_sync.repos]]
name = "gl"
url = "https://gitlab.example.com/o/b.git"
link = "/workspace/b"
token_env = "KUBEADP_GIT_TOKEN_1"

[[repo_sync.repos]]
name = "plain"
url = "https://example.com/o/c.git"
link = "/workspace/c"
"#,
        )
        .unwrap();
        assert_eq!(
            cfg.repos[0].token_env.as_deref(),
            Some("KUBEADP_GIT_TOKEN_0")
        );
        assert_eq!(
            cfg.repos[1].token_env.as_deref(),
            Some("KUBEADP_GIT_TOKEN_1")
        );
        assert_eq!(cfg.repos[2].token_env, None);

        let _lock = crate::core::lock_test_env();
        std::env::set_var("KUBEADP_GIT_TOKEN_0", "github-token");
        std::env::set_var("KUBEADP_GIT_TOKEN_1", "gitlab-token");
        std::env::set_var("FILE_LEVEL_TOKEN", "fallback-token");
        let tok = |i: usize| {
            refresh_repo_token(&cfg, &cfg.repos[i])
                .unwrap()
                .expect("token")
                .value
        };
        assert_eq!(tok(0), "github-token");
        assert_eq!(tok(1), "gitlab-token");
        assert_eq!(
            tok(2),
            "fallback-token",
            "a repo without token_env uses the file-level token"
        );
        for v in [
            "KUBEADP_GIT_TOKEN_0",
            "KUBEADP_GIT_TOKEN_1",
            "FILE_LEVEL_TOKEN",
        ] {
            std::env::remove_var(v);
        }
    }

    #[test]
    fn a_missing_per_repo_token_is_an_error_not_an_anonymous_fetch() {
        let cfg = parse_config_document(
            "test",
            "[repo_sync]\n[[repo_sync.repos]]\nname = \"gh\"\nurl = \"https://github.com/o/a.git\"\nlink = \"/workspace/a\"\ntoken_env = \"KUBEADP_TEST_ONLY_MISSING_TOKEN\"\n",
        )
        .unwrap();
        let _lock = crate::core::lock_test_env();
        std::env::remove_var("KUBEADP_TEST_ONLY_MISSING_TOKEN");
        let err = refresh_repo_token(&cfg, &cfg.repos[0])
            .unwrap_err()
            .to_string();
        assert!(
            err.contains("KUBEADP_TEST_ONLY_MISSING_TOKEN") && err.contains("not set"),
            "{err}"
        );
        std::env::set_var("KUBEADP_TEST_ONLY_MISSING_TOKEN", "  ");
        let err = refresh_repo_token(&cfg, &cfg.repos[0])
            .unwrap_err()
            .to_string();
        assert!(err.contains("is empty"), "{err}");
        std::env::remove_var("KUBEADP_TEST_ONLY_MISSING_TOKEN");
    }

    #[test]
    fn refresh_token_reads_from_env_var() {
        let _lock = crate::core::lock_test_env();
        std::env::set_var("KUBEADP_REPO_SYNC_TEST_ONLY_REFRESH_TOKEN", "env-secret");
        let cfg = RepoSyncConfig {
            token_env: Some("KUBEADP_REPO_SYNC_TEST_ONLY_REFRESH_TOKEN".to_string()),
            username_env: None,
            ..RepoSyncConfig::default()
        };
        let t = refresh_token(&cfg).unwrap().expect("token");
        assert_eq!(t.value, "env-secret");
        assert!(
            !format!("{t:?}").contains("env-secret"),
            "Debug must not leak the token"
        );
        std::env::remove_var("KUBEADP_REPO_SYNC_TEST_ONLY_REFRESH_TOKEN");
    }

    #[test]
    fn redact_url_masks_passwords_but_keeps_usernames() {
        assert_eq!(
            redact_url("https://git:tok@example.com/x.git"),
            "https://git:REDACTED@example.com/x.git"
        );
        assert_eq!(
            redact_url("https://example.com/x.git"),
            "https://example.com/x.git"
        );
        assert_eq!(redact_url("/local/path"), "/local/path");
        assert_eq!(
            redact_url("https://plain@example.com/x"),
            "https://plain@example.com/x"
        );
    }

    #[test]
    fn redact_url_never_leaks_token_into_log_text() {
        let token = "sp3c-al-t0ken";
        let redacted = redact_url(&format!("https://user:{token}@example.com/x.git"));
        assert!(!redacted.contains(token), "redaction failed: {redacted}");
    }

    #[test]
    fn setup_git_defaults_writes_into_private_gitconfig() {
        with_runtime_dir(|dir| {
            setup_git_defaults().unwrap();
            let config = dir.join("gitconfig");
            let contents = std::fs::read_to_string(&config).unwrap();
            for needle in [
                "[gc]",
                "autoDetach = false",
                "pruneExpire = never",
                "helper = cache --timeout 3600",
                "askPass = true",
                "directory = *",
            ] {
                assert!(contents.contains(needle), "missing {needle} in {contents}");
            }
        });
    }

    #[test]
    fn init_repo_initializes_and_sets_stripped_origin() {
        with_runtime_dir(|dir| {
            let root = dir.join("roots").join("r");
            let repo = Repo {
                name: "r".to_string(),
                url: "https://git:tok@example.com/x.git".to_string(),
                reference: "main".to_string(),
                root: root.clone(),
                link: dir.join("out").join("r"),
                period: Duration::from_secs(300),
                depth: 0,
                fetch_timeout: Duration::from_secs(DEFAULT_FETCH_TIMEOUT_SECS),
                token_env: None,
                username_env: None,
                recurse_submodules: false,
            };
            init_repo(&repo).unwrap();
            assert!(root.join(".git").is_dir(), ".git must exist after init");
            assert!(sanity_check_repo(&repo), "fresh repo must pass sanity");
            let origin = git_stdout(git_base_command().unwrap().args([
                "-C",
                &root.to_string_lossy(),
                "remote",
                "get-url",
                "origin",
            ]))
            .expect("origin");
            assert_eq!(origin, "https://example.com/x.git");

            // Idempotent: a second init leaves a valid repo with the same origin.
            init_repo(&repo).unwrap();
            assert!(sanity_check_repo(&repo));
        });
    }

    #[test]
    fn git_gets_neither_tokens_nor_the_shared_home() {
        with_runtime_dir(|dir| {
            std::env::set_var("KUBEADP_REPO_SYNC_TOKEN", "sekrit-token-xyz");
            let env = git_stdout(git_base_command().unwrap().args([
                "-c",
                "alias.show-env=!env",
                "show-env",
            ]))
            .expect("git runs the alias");
            assert!(!env.contains("sekrit-token-xyz"), "{env}");
            let home = format!("HOME={}", dir.display());
            assert!(env.lines().any(|l| l == home), "{env}");
        });
    }

    #[test]
    fn repository_urls_are_quoted_in_the_configuration() {
        with_runtime_dir(|dir| {
            let url = "https://example.com/a\"b\\c;d#e.git";
            let config = dir.join("config");
            std::fs::write(&config, repo_git_config(url).unwrap()).unwrap();
            let read = git_stdout(git_base_command().unwrap().args([
                "config",
                "--file",
                &config.to_string_lossy(),
                "remote.origin.url",
            ]));
            assert_eq!(read.as_deref(), Some(url));
            assert!(repo_git_config("https://example.com/x\n[core]").is_err());
        });
    }

    #[test]
    fn init_repo_wipes_unusable_root_and_reinitializes() {
        with_runtime_dir(|dir| {
            let root = dir.join("roots").join("r");
            std::fs::create_dir_all(&root).unwrap();
            std::fs::write(root.join("junk"), "not a repo").unwrap();
            let repo = Repo {
                name: "r".to_string(),
                url: "https://example.com/x.git".to_string(),
                reference: "main".to_string(),
                root: root.clone(),
                link: dir.join("out").join("r"),
                period: Duration::from_secs(300),
                depth: 0,
                fetch_timeout: Duration::from_secs(DEFAULT_FETCH_TIMEOUT_SECS),
                token_env: None,
                username_env: None,
                recurse_submodules: false,
            };
            assert!(!sanity_check_repo(&repo), "garbage dir must fail sanity");
            init_repo(&repo).unwrap();
            assert!(sanity_check_repo(&repo), "after wipe+init it must be valid");
            assert!(!root.join("junk").exists(), "the junk file must be gone");
        });
    }

    #[test]
    fn changed_sync_logs_one_line_unchanged_sync_logs_none() {
        // A sync that brings new commits logs one `repository updated` line with
        // the repo, ref, revisions and commit count; an unchanged sync logs
        // nothing. This is what item 3 of the task mandates.
        with_runtime_dir(|dir| {
            // A real local origin with one commit on `main`, plus a second commit
            // we add later to force a change on the second round-trip.
            let origin = dir.join("origin");
            std::fs::create_dir_all(&origin).unwrap();
            run_git(
                git_base_command().unwrap().args([
                    "-C",
                    &origin.to_string_lossy(),
                    "init",
                    "-b",
                    "main",
                ]),
                "init origin",
            )
            .unwrap();
            let ident = ["-c", "user.name=t", "-c", "user.email=t@t"];
            let mut c = git_base_command().unwrap();
            c.args(["-C", &origin.to_string_lossy()]).args(ident);
            c.args(["commit", "--allow-empty", "-m", "one"]);
            run_git(&mut c, "origin commit one").unwrap();

            let root = dir.join("roots").join("r");
            let repo = Repo {
                name: "r".to_string(),
                url: origin.to_string_lossy().into_owned(),
                reference: "main".to_string(),
                root: root.clone(),
                link: dir.join("out").join("r"),
                period: Duration::from_secs(300),
                depth: 0,
                fetch_timeout: Duration::from_secs(DEFAULT_FETCH_TIMEOUT_SECS),
                token_env: None,
                username_env: None,
                recurse_submodules: false,
            };

            // First sync: the worktree has no checkout yet -> old is None -> the
            // update is a change and must log exactly one line.
            let first = crate::logging::capture_lines("repo-sync", "info", || {
                sync_one(&repo, None).unwrap();
            });
            assert_eq!(first.len(), 1, "one line for a changed sync: {first:?}");
            assert_eq!(first[0]["component"], "repo-sync");
            assert_eq!(first[0]["message"], "repository updated");
            assert_eq!(first[0]["repo"], "r");
            assert_eq!(first[0]["ref"], "main");
            assert_eq!(first[0]["old_rev"], "-");
            assert_eq!(first[0]["new_commits"], 1, "first sync brings 1 commit");

            // Second sync: already up to date -> nothing is logged.
            let second = crate::logging::capture_lines("repo-sync", "info", || {
                sync_one(&repo, None).unwrap();
            });
            assert!(
                second.is_empty(),
                "an unchanged sync must log nothing: {second:?}"
            );

            // A real change (a new commit on the origin) logs again, now with the
            // old revision filled in.
            let mut c = git_base_command().unwrap();
            c.args(["-C", &origin.to_string_lossy()]).args(ident);
            c.args(["commit", "--allow-empty", "-m", "two"]);
            run_git(&mut c, "origin commit two").unwrap();
            let third = crate::logging::capture_lines("repo-sync", "info", || {
                sync_one(&repo, None).unwrap();
            });
            assert_eq!(third.len(), 1, "a second change logs again: {third:?}");
            assert_eq!(
                third[0]["old_rev"], first[0]["new_rev"],
                "old_rev is the previous tip"
            );
            assert_eq!(third[0]["new_commits"], 1);
        });
    }

    #[test]
    fn config_defaults_and_validation() {
        let cfg = resolve_file_config(file_cfg(vec![RepoFile {
            name: "proj".to_string(),
            url: "https://example.com/proj.git".to_string(),
            link: Some("/workspace/proj".to_string()),
            ..Default::default()
        }]))
        .unwrap();
        let r = &cfg.repos[0];
        assert_eq!(r.name, "proj");
        assert_eq!(r.reference, "main");
        assert_eq!(r.root, PathBuf::from("/workspace/.roots/proj"));
        assert_eq!(r.period, Duration::from_secs(300));
        assert_eq!(r.depth, 0);

        // period below the minimum is rejected.
        let err = resolve_file_config(file_cfg(vec![RepoFile {
            name: "p".to_string(),
            url: "u".to_string(),
            link: Some("/l".to_string()),
            period_secs: Some(5),
            ..Default::default()
        }]));
        assert!(err.is_err());

        // missing link is rejected.
        let err = resolve_file_config(file_cfg(vec![RepoFile {
            name: "p".to_string(),
            url: "u".to_string(),
            ..Default::default()
        }]));
        assert!(err.is_err());

        // an unknown key is a parse-time error (deny_unknown_fields).
        let err = parse_config_document(
            "t",
            "[repo_sync]\nrepos = [{ name = \"p\", url = \"u\", link = \"/l\", bogus = 1 }]\n",
        );
        assert!(err.is_err(), "unknown keys must error");
    }

    #[test]
    fn url_userinfo_is_stripped() {
        assert_eq!(
            strip_url_userinfo("https://git:tok@example.com/x.git"),
            "https://example.com/x.git"
        );
        assert_eq!(
            strip_url_userinfo("https://example.com/x.git"),
            "https://example.com/x.git"
        );
        assert_eq!(strip_url_userinfo("/local/path"), "/local/path");
    }

    #[test]
    fn lock_second_acquisition_reports_held() {
        let root = tempfile::tempdir().unwrap();
        let _first = RootLock::try_acquire(root.path()).expect("first lock");
        // A second acquisition from another handle must report held.
        match RootLock::try_acquire(root.path()) {
            Ok(None) => {}
            other => panic!("second acquisition while held must be None, got: {other:?}"),
        }
        drop(_first);
        // After release, acquisition succeeds again. Another test thread may
        // have forked a child that briefly inherits the released descriptor
        // (it is close-on-exec, so it is gone after the exec); retry for a
        // short while instead of failing on that window.
        let mut reacquired = false;
        for _ in 0..100 {
            if matches!(RootLock::try_acquire(root.path()), Ok(Some(_))) {
                reacquired = true;
                break;
            }
            std::thread::sleep(std::time::Duration::from_millis(20));
        }
        assert!(
            reacquired,
            "after releasing the lock, acquisition must succeed"
        );
    }

    #[test]
    fn publish_symlink_is_never_dangling_and_uses_relative_target() {
        let dir = tempfile::tempdir().unwrap();
        let root = dir.path();
        // The worktrees live under the repo root (git-sync layout); the link
        // is elsewhere, so the relative target must point at the worktree
        // through `..` components.
        let repo_root = root.join("repo");
        let a = repo_root.join(".worktrees").join("aaa");
        let b = repo_root.join(".worktrees").join("bbb");
        fs::create_dir_all(&a).unwrap();
        fs::create_dir_all(&b).unwrap();
        let repo = Repo {
            name: "r".to_string(),
            url: "/dev/null".to_string(),
            reference: "main".to_string(),
            root: repo_root,
            link: root.join("out"),
            period: Duration::from_secs(300),
            depth: 0,
            fetch_timeout: Duration::from_secs(5),
            token_env: None,
            username_env: None,
            recurse_submodules: false,
        };
        // First publication is atomic too.
        publish_symlink(&repo, &Worktree(a.clone())).unwrap();
        // The target must be RELATIVE (volume-portable, git-sync).
        let target = fs::read_link(&repo.link).expect("the link must exist");
        assert!(
            !target.is_absolute(),
            "publish_symlink must target a relative path, got {target:?}"
        );
        let resolved = repo.link.parent().unwrap().join(&target);
        assert_eq!(resolved, a);

        let stop = std::sync::Arc::new(std::sync::atomic::AtomicBool::new(false));
        let stop2 = std::sync::Arc::clone(&stop);
        let link2 = repo.link.clone();
        let watch_a = a.clone();
        let watch_b = b.clone();
        let poller = std::thread::spawn(move || {
            while !stop2.load(std::sync::atomic::Ordering::SeqCst) {
                let target = fs::read_link(&link2).expect("the link must always exist");
                let resolved = link2.parent().unwrap().join(&target);
                assert!(
                    resolved == watch_a || resolved == watch_b,
                    "dangling or unexpected target: {resolved:?}"
                );
                std::thread::sleep(Duration::from_micros(50));
            }
        });
        for i in 0..200 {
            let target = if i % 2 == 0 { &b } else { &a };
            publish_symlink(&repo, &Worktree(target.clone())).unwrap();
        }
        stop.store(true, std::sync::atomic::Ordering::SeqCst);
        poller.join().unwrap();
    }

    #[test]
    fn strip_write_bits_clears_all_writers() {
        let dir = tempfile::tempdir().unwrap();
        let sub = dir.path().join("sub");
        fs::create_dir_all(&sub).unwrap();
        fs::write(sub.join("f"), "x").unwrap();
        fs::write(dir.path().join("g"), "y").unwrap();
        strip_write_bits(dir.path()).unwrap();
        for p in [dir.path(), &sub, &sub.join("f"), &dir.path().join("g")] {
            let mode = fs::metadata(p).unwrap().permissions().mode();
            assert_eq!(mode & 0o222, 0, "{p:?} still writable: {mode:o}");
        }
    }

    #[test]
    fn username_env_precedence_fallback_and_newline_rejection() {
        let toml = r#"
[repo_sync]
token_env = "KUBEADP_RS_TEST_FILE_TOK"
username_env = "KUBEADP_RS_TEST_FILE_USER"

[[repo_sync.repos]]
name = "repo-override"
url = "https://github.com/o/a.git"
link = "/workspace/a"
username_env = "KUBEADP_RS_TEST_REPO_USER"

[[repo_sync.repos]]
name = "repo-file-default"
url = "https://github.com/o/b.git"
link = "/workspace/b"

[[repo_sync.repos]]
name = "repo-unset-user"
url = "https://github.com/o/c.git"
link = "/workspace/c"
username_env = "KUBEADP_RS_TEST_UNSET_USER"
"#;
        let cfg = parse_config_document("test.toml", toml).unwrap();
        assert_eq!(
            cfg.username_env.as_deref(),
            Some("KUBEADP_RS_TEST_FILE_USER")
        );
        assert_eq!(
            cfg.repos[0].username_env.as_deref(),
            Some("KUBEADP_RS_TEST_REPO_USER")
        );
        assert_eq!(cfg.repos[1].username_env, None);

        std::env::set_var("KUBEADP_RS_TEST_FILE_TOK", "tok");
        std::env::set_var("KUBEADP_RS_TEST_FILE_USER", "file-user");
        std::env::set_var("KUBEADP_RS_TEST_REPO_USER", "repo-user");
        std::env::remove_var("KUBEADP_RS_TEST_UNSET_USER");

        let t0 = refresh_repo_token(&cfg, &cfg.repos[0]).unwrap().unwrap();
        assert_eq!(t0.username, "repo-user");

        let t1 = refresh_repo_token(&cfg, &cfg.repos[1]).unwrap().unwrap();
        assert_eq!(t1.username, "file-user");

        // Unset or empty username_env falls back to GIT_USERNAME, never an error.
        let t2 = refresh_repo_token(&cfg, &cfg.repos[2]).unwrap().unwrap();
        assert_eq!(t2.username, GIT_USERNAME);

        std::env::set_var("KUBEADP_RS_TEST_UNSET_USER", "   ");
        let t2_empty = refresh_repo_token(&cfg, &cfg.repos[2]).unwrap().unwrap();
        assert_eq!(t2_empty.username, GIT_USERNAME);

        // Newlines in username_env are rejected without leaking the value.
        std::env::set_var("KUBEADP_RS_TEST_REPO_USER", "bad\nuser");
        let err = refresh_repo_token(&cfg, &cfg.repos[0])
            .unwrap_err()
            .to_string();
        assert!(err.contains("must not contain newlines"), "err: {err}");
        assert!(!err.contains("bad\nuser"), "err leaked value: {err}");

        // store_credentials also rejects newlines in username.
        let bad_ctx = TokenCtx {
            username: "bad\r\nuser".to_string(),
            value: "tok".to_string(),
        };
        assert!(store_credentials("https://github.com/o/a.git", &bad_ctx).is_err());

        std::env::remove_var("KUBEADP_RS_TEST_FILE_TOK");
        std::env::remove_var("KUBEADP_RS_TEST_FILE_USER");
        std::env::remove_var("KUBEADP_RS_TEST_REPO_USER");
        std::env::remove_var("KUBEADP_RS_TEST_UNSET_USER");
    }
}
