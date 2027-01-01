// Copyright Contributors to the kubeadp project

//! Per-run credentials delivered by the operator (`Project.spec.credentials`,
//! `Job.spec.credentials`, `AgentSession.spec.credentials`).
//!
//! Uses the exact same private per-run directory as [`crate::core::access_token`]
//! (`access_root()/{jobs|sessions}/{id}/creds/`). Secret values are never stored
//! in the state database, never returned by an API, and never logged.

use std::collections::{BTreeMap, HashSet};
use std::fs::{self, OpenOptions};
use std::io::{self, Write};
use std::os::unix::fs::PermissionsExt;
use std::path::{Component, Path, PathBuf};

use base64::Engine as _;
use serde::{Deserialize, Serialize};

use crate::core::access_token::{
    ensure_dir, job_access_dir, session_access_dir, write_file_atomic,
};

/// Maximum HTTP body size for per-run credential delivery and session apply.
/// Comfortably holds base64-encoded 1 MiB Kubernetes Secrets plus JSON overhead.
pub const MAX_CREDS_BODY_BYTES: usize = 8 * 1024 * 1024;

const CREDS_SUBDIR: &str = "creds";
const ENV_SUBDIR: &str = "env";
const FILES_SUBDIR: &str = "files";
const MANIFEST_FILE: &str = "manifest.json";
const SETTINGS_FILE: &str = "settings.json";
const DEFAULT_FILE_MODE: u32 = 0o600;

const DENIED_ENV_EXACT: &[&str] = &[
    "PATH",
    "HOME",
    "SHELL",
    "USER",
    "LOGNAME",
    "TMPDIR",
    "TERM",
    "IFS",
    "ENV",
    "BASH_ENV",
    "CDPATH",
    "NODE_OPTIONS",
    "NODE_PATH",
    "PYTHONPATH",
    "PYTHONHOME",
    "PYTHONSTARTUP",
    "RUBYOPT",
    "PERL5OPT",
    "KUBECONFIG",
    "HTTPS_PROXY",
    "HTTP_PROXY",
    "NO_PROXY",
    "https_proxy",
    "http_proxy",
    "no_proxy",
    // Engine sign-in and provider keys stay on Agent.spec.credentials.
    "ANTHROPIC_API_KEY",
    "ANTHROPIC_AUTH_TOKEN",
    "CLAUDE_CODE_OAUTH_TOKEN",
    "CLAUDE_CODE_USE_BEDROCK",
    "CLAUDE_CODE_USE_VERTEX",
    "OPENAI_API_KEY",
    "GOOGLE_API_KEY",
    "GEMINI_API_KEY",
    "OPENROUTER_API_KEY",
    "OPENCODE_API_KEY",
    "ANTIGRAVITY_API_KEY",
];

const DENIED_ENV_PREFIXES: &[&str] = &["LD_", "KUBEADP_", "AGENT_RUN_", "GIT_CONFIG_"];

const ALLOWED_MOUNT_ROOTS: &[&str] = &[
    "/etc/ssl/certs",
    "/etc/kubeadp-run",
    "/run/secrets",
    "/home/agent/.ssh",
    "/home/agent/.config",
    "/home/agent/.docker",
    "/home/agent/.kube",
    "/home/agent/.aws",
    "/home/agent/.gnupg",
];

#[derive(Clone, Deserialize)]
pub struct RunCredEntry {
    pub name: String,
    #[serde(default)]
    pub env: String,
    #[serde(default)]
    pub mount_path: String,
    #[serde(default)]
    pub file_mode: Option<u32>,
    #[serde(default)]
    pub value_b64: Option<String>,
    #[serde(default)]
    pub files_b64: BTreeMap<String, String>,
}

impl std::fmt::Debug for RunCredEntry {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("RunCredEntry")
            .field("name", &self.name)
            .field("env", &self.env)
            .field("mount_path", &self.mount_path)
            .field("file_mode", &self.file_mode)
            .field("value_b64", &self.value_b64.as_ref().map(|_| "[REDACTED]"))
            .field("files_count", &self.files_b64.len())
            .finish()
    }
}

#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct RunGrantsPayload {
    #[serde(default)]
    pub ro_paths: Vec<String>,
    #[serde(default)]
    pub rw_paths: Vec<String>,
    #[serde(default)]
    pub env: Vec<String>,
}

#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct RunGitSource {
    pub repository: String,
    #[serde(default, rename = "ref")]
    pub git_ref: String,
    #[serde(default)]
    pub path: String,
    #[serde(default)]
    pub depth: Option<u32>,
    #[serde(default)]
    pub recurse_submodules: bool,
    #[serde(default)]
    pub names: Vec<String>,
}

#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct RunSkillEntry {
    pub name: String,
    #[serde(default)]
    pub git: Option<RunGitSource>,
}

#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
pub struct RunMCPServerEntry {
    pub name: String,
    pub package: String,
    #[serde(default)]
    pub args: Vec<String>,
    #[serde(default)]
    pub env: BTreeMap<String, String>,
}

#[derive(Clone, Default, Serialize, Deserialize)]
pub struct RunInstructionEntry {
    #[serde(default)]
    pub origin: String,
    #[serde(default)]
    pub content: String,
}

impl std::fmt::Debug for RunInstructionEntry {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("RunInstructionEntry")
            .field("origin", &self.origin)
            .field("len", &self.content.len())
            .finish()
    }
}

#[derive(Clone, Default, Deserialize)]
pub struct RunCredsPayload {
    #[serde(default)]
    pub items: Vec<RunCredEntry>,
    #[serde(default)]
    pub grants: Option<RunGrantsPayload>,
    #[serde(default)]
    pub skills: Vec<RunSkillEntry>,
    #[serde(default)]
    pub mcp_servers: Vec<RunMCPServerEntry>,
    #[serde(default)]
    pub instructions: Vec<RunInstructionEntry>,
}

impl std::fmt::Debug for RunCredsPayload {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("RunCredsPayload")
            .field("items", &self.items)
            .field("has_grants", &self.grants.is_some())
            .field("skills_count", &self.skills.len())
            .field("mcp_servers_count", &self.mcp_servers.len())
            .field("instructions_count", &self.instructions.len())
            .finish()
    }
}

/// Non-secret resolved run settings persisted inside the per-run tmpfs directory
/// (`creds/settings.json`). Secret credential values are never stored here.
#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct StoredRunSettings {
    #[serde(default)]
    pub grants: Option<RunGrantsPayload>,
    #[serde(default)]
    pub skills: Vec<RunSkillEntry>,
    #[serde(default)]
    pub mcp_servers: Vec<RunMCPServerEntry>,
    #[serde(default)]
    pub instructions: Vec<RunInstructionEntry>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
struct CredBindManifest {
    source_name: String,
    dest: String,
    is_dir: bool,
}

#[derive(Debug, Default, Serialize, Deserialize)]
struct CredsManifest {
    #[serde(default)]
    env_vars: Vec<String>,
    #[serde(default)]
    files: Vec<String>,
    #[serde(default)]
    binds: Vec<CredBindManifest>,
}

/// Decodes standard base64 (RFC 4648 §4) using the `base64` crate.
pub fn decode_base64(input: &str) -> io::Result<Vec<u8>> {
    base64::engine::general_purpose::STANDARD
        .decode(input.trim())
        .map_err(|e| io::Error::new(io::ErrorKind::InvalidInput, format!("invalid base64: {e}")))
}

fn validate_plain_name(name: &str, label: &str) -> io::Result<()> {
    let mut parts = Path::new(name).components();
    match (parts.next(), parts.next()) {
        (Some(Component::Normal(part)), None) if part == name && !name.contains('\\') => Ok(()),
        _ => Err(io::Error::new(
            io::ErrorKind::InvalidInput,
            format!("invalid {label} '{name}'"),
        )),
    }
}

pub fn validate_env_name(name: &str) -> io::Result<()> {
    let mut chars = name.chars();
    let Some(first) = chars.next() else {
        return Err(io::Error::new(
            io::ErrorKind::InvalidInput,
            "env name must not be empty",
        ));
    };
    if !(first.is_ascii_alphabetic() || first == '_')
        || !chars.all(|c| c.is_ascii_alphanumeric() || c == '_')
    {
        return Err(io::Error::new(
            io::ErrorKind::InvalidInput,
            format!("invalid env name '{name}'"),
        ));
    }
    if DENIED_ENV_EXACT.contains(&name) {
        return Err(io::Error::new(
            io::ErrorKind::InvalidInput,
            format!("env name '{name}' is reserved"),
        ));
    }
    for prefix in DENIED_ENV_PREFIXES {
        if name.starts_with(prefix) {
            return Err(io::Error::new(
                io::ErrorKind::InvalidInput,
                format!("env name '{name}' uses reserved prefix '{prefix}'"),
            ));
        }
    }
    Ok(())
}

fn validate_env_bytes(raw: &[u8], env_name: &str) -> io::Result<String> {
    if raw.contains(&0) {
        return Err(io::Error::new(
            io::ErrorKind::InvalidInput,
            format!("env '{env_name}' value contains a NUL byte"),
        ));
    }
    std::str::from_utf8(raw)
        .map(|s| s.to_string())
        .map_err(|_| {
            io::Error::new(
                io::ErrorKind::InvalidInput,
                format!("env '{env_name}' value is not valid UTF-8"),
            )
        })
}

pub fn validate_mount_path(raw: &str) -> io::Result<String> {
    if raw.is_empty() || raw.contains('\0') {
        return Err(io::Error::new(
            io::ErrorKind::InvalidInput,
            format!("mount_path '{raw}' must not be empty or contain NUL"),
        ));
    }
    let candidate = if let Some(rest) = raw.strip_prefix("~/") {
        format!("/home/agent/{rest}")
    } else {
        raw.to_string()
    };
    if !candidate.starts_with('/') {
        return Err(io::Error::new(
            io::ErrorKind::InvalidInput,
            format!("mount_path '{raw}' must be absolute or start with ~/"),
        ));
    }
    for comp in Path::new(&candidate).components() {
        if matches!(comp, Component::ParentDir) {
            return Err(io::Error::new(
                io::ErrorKind::InvalidInput,
                format!("mount_path '{raw}' must not contain '..'"),
            ));
        }
    }
    for root in ALLOWED_MOUNT_ROOTS {
        let prefix = format!("{root}/");
        if candidate.starts_with(&prefix) {
            let mut cursor = Path::new(&candidate);
            while !cursor.exists() {
                let Some(parent) = cursor.parent() else {
                    break;
                };
                cursor = parent;
            }
            if cursor.exists() {
                if let (Ok(canon_root), Ok(canon_cur)) =
                    (fs::canonicalize(root), fs::canonicalize(cursor))
                {
                    if !canon_cur.starts_with(&canon_root) {
                        return Err(io::Error::new(
                            io::ErrorKind::InvalidInput,
                            format!("mount_path '{raw}' escapes allowed root via symlink"),
                        ));
                    }
                }
            }
            return Ok(candidate);
        }
    }
    Err(io::Error::new(
        io::ErrorKind::InvalidInput,
        format!("mount_path '{raw}' is outside allowed roots"),
    ))
}

/// Rewrites a credential destination under `/home/agent/` or `~/` to the
/// run's actual `sandbox_home` so programs find `~/.ssh/id` or `~/.aws/credentials`.
pub fn expand_cred_mount_dest(dest: &Path, sandbox_home: &Path) -> PathBuf {
    let s = dest.to_string_lossy();
    if let Some(rest) = s.strip_prefix("~/") {
        return sandbox_home.join(rest);
    }
    if let Some(rest) = s.strip_prefix("/home/agent/") {
        return sandbox_home.join(rest);
    }
    dest.to_path_buf()
}

fn owner_only_mode(raw: Option<u32>) -> u32 {
    let m = raw.unwrap_or(DEFAULT_FILE_MODE) & 0o700;
    if m == 0 {
        DEFAULT_FILE_MODE
    } else {
        m
    }
}

fn write_bytes_atomic_mode(dir: &Path, name: &str, content: &[u8], mode: u32) -> io::Result<()> {
    let mut tmp = tempfile::NamedTempFile::new_in(dir)?;
    tmp.write_all(content)?;
    let target = dir.join(name);
    tmp.persist(&target)?;
    fs::set_permissions(&target, fs::Permissions::from_mode(mode))?;
    Ok(())
}

/// Writes raw bytes in-place (preserving inode) so single-file bind mounts
/// immediately observe renewed content inside a running sandbox.
fn write_bytes_in_place_mode(dir: &Path, name: &str, content: &[u8], mode: u32) -> io::Result<()> {
    let target = dir.join(name);
    // The mode of the last delivery may be read-only.
    match fs::set_permissions(&target, fs::Permissions::from_mode(DEFAULT_FILE_MODE)) {
        Err(e) if e.kind() != io::ErrorKind::NotFound => return Err(e),
        _ => {}
    }
    let mut file = OpenOptions::new()
        .create(true)
        .write(true)
        .truncate(true)
        .open(&target)?;
    file.write_all(content)?;
    file.sync_data()?;
    fs::set_permissions(&target, fs::Permissions::from_mode(mode))?;
    Ok(())
}

fn validate_payload(payload: &RunCredsPayload) -> io::Result<()> {
    let mut seen_env = HashSet::new();
    let mut seen_mount = HashSet::new();
    for entry in &payload.items {
        validate_plain_name(&entry.name, "credential name")?;
        if !entry.env.is_empty() {
            validate_env_name(&entry.env)?;
            if !seen_env.insert(entry.env.clone()) {
                return Err(io::Error::new(
                    io::ErrorKind::InvalidInput,
                    format!("duplicate env '{}'", entry.env),
                ));
            }
        }
        if !entry.mount_path.is_empty() {
            let clean = validate_mount_path(&entry.mount_path)?;
            if !seen_mount.insert(clean) {
                return Err(io::Error::new(
                    io::ErrorKind::InvalidInput,
                    format!("duplicate mount_path '{}'", entry.mount_path),
                ));
            }
        }
        if let Some(ref b64) = entry.value_b64 {
            let raw = decode_base64(b64)?;
            if !entry.env.is_empty() {
                validate_env_bytes(&raw, &entry.env)?;
            }
        } else {
            for (key, b64) in &entry.files_b64 {
                let raw = decode_base64(b64)?;
                if entry.mount_path.is_empty() {
                    validate_env_name(key)?;
                    validate_env_bytes(&raw, key)?;
                    if !seen_env.insert(key.clone()) {
                        return Err(io::Error::new(
                            io::ErrorKind::InvalidInput,
                            format!("duplicate env '{}'", key),
                        ));
                    }
                } else {
                    validate_plain_name(key, "credential file key")?;
                }
            }
        }
    }
    Ok(())
}

fn install_into_dir(base_dir: &Path, payload: &RunCredsPayload) -> io::Result<()> {
    validate_payload(payload)?;
    ensure_dir(base_dir)?;
    let creds_dir = base_dir.join(CREDS_SUBDIR);
    let env_dir = creds_dir.join(ENV_SUBDIR);
    let files_dir = creds_dir.join(FILES_SUBDIR);
    ensure_dir(&creds_dir)?;
    ensure_dir(&env_dir)?;
    ensure_dir(&files_dir)?;

    let mut manifest = CredsManifest::default();
    let mut keep_env = HashSet::new();
    let mut keep_files = HashSet::new();

    for entry in &payload.items {
        let mode = owner_only_mode(entry.file_mode);
        if let Some(ref b64) = entry.value_b64 {
            let raw = decode_base64(b64)?;
            if !entry.env.is_empty() {
                write_bytes_atomic_mode(&env_dir, &entry.env, &raw, 0o600)?;
                manifest.env_vars.push(entry.env.clone());
                keep_env.insert(entry.env.clone());
            }
            if !entry.mount_path.is_empty() {
                // Single-file bind mount: write in-place to preserve inode on renewal.
                write_bytes_in_place_mode(&files_dir, &entry.name, &raw, mode)?;
                manifest.files.push(entry.name.clone());
                manifest.binds.push(CredBindManifest {
                    source_name: entry.name.clone(),
                    dest: entry.mount_path.clone(),
                    is_dir: false,
                });
                keep_files.insert(entry.name.clone());
            }
        } else if entry.mount_path.is_empty() {
            for (k, b64) in &entry.files_b64 {
                let raw = decode_base64(b64)?;
                write_bytes_atomic_mode(&env_dir, k, &raw, 0o600)?;
                manifest.env_vars.push(k.clone());
                keep_env.insert(k.clone());
            }
        } else {
            let target_dir = files_dir.join(&entry.name);
            ensure_dir(&target_dir)?;
            let mut sub_keep = HashSet::new();
            for (k, b64) in &entry.files_b64 {
                let raw = decode_base64(b64)?;
                // Whole-Secret directory bind mount: atomic rename is visible through dir bind.
                write_bytes_atomic_mode(&target_dir, k, &raw, mode)?;
                sub_keep.insert(k.clone());
            }
            if let Ok(rd) = fs::read_dir(&target_dir) {
                for ent in rd.flatten() {
                    if let Some(name) = ent.file_name().to_str() {
                        if !sub_keep.contains(name) {
                            let _ = fs::remove_file(ent.path());
                        }
                    }
                }
            }
            manifest.files.push(entry.name.clone());
            manifest.binds.push(CredBindManifest {
                source_name: entry.name.clone(),
                dest: entry.mount_path.clone(),
                is_dir: true,
            });
            keep_files.insert(entry.name.clone());
        }
    }

    if let Ok(rd) = fs::read_dir(&env_dir) {
        for ent in rd.flatten() {
            if let Some(name) = ent.file_name().to_str() {
                if !keep_env.contains(name) {
                    let _ = fs::remove_file(ent.path());
                }
            }
        }
    }
    if let Ok(rd) = fs::read_dir(&files_dir) {
        for ent in rd.flatten() {
            if let Some(name) = ent.file_name().to_str() {
                if !keep_files.contains(name) {
                    let p = ent.path();
                    if p.is_dir() {
                        let _ = fs::remove_dir_all(p);
                    } else {
                        let _ = fs::remove_file(p);
                    }
                }
            }
        }
    }

    manifest.env_vars.sort();
    manifest.files.sort();
    let json = serde_json::to_string(&manifest).unwrap_or_else(|_| "{}".to_string());
    write_file_atomic(&creds_dir, MANIFEST_FILE, &json)?;

    // Persist non-secret run settings (grants, skills, mcp servers,
    // instructions) in the same per-run tmpfs directory. Context files use the
    // existing JobContexts path (`core/contexts.rs`).
    let has_settings = payload.grants.is_some()
        || !payload.skills.is_empty()
        || !payload.mcp_servers.is_empty()
        || !payload.instructions.is_empty();
    let settings_path = creds_dir.join(SETTINGS_FILE);
    if has_settings {
        let settings = StoredRunSettings {
            grants: payload.grants.clone(),
            skills: payload.skills.clone(),
            mcp_servers: payload.mcp_servers.clone(),
            instructions: payload.instructions.clone(),
        };
        let sjson = serde_json::to_string(&settings).map_err(|e| {
            io::Error::new(
                io::ErrorKind::InvalidData,
                format!("serialize settings: {e}"),
            )
        })?;
        write_file_atomic(&creds_dir, SETTINGS_FILE, &sjson)?;
    } else {
        let _ = fs::remove_file(settings_path);
    }
    Ok(())
}

fn load_settings_from_dir(base_dir: &Path) -> Option<StoredRunSettings> {
    let raw = fs::read_to_string(base_dir.join(CREDS_SUBDIR).join(SETTINGS_FILE)).ok()?;
    serde_json::from_str(&raw).ok()
}

/// Returns true if the payload contains any non-credential run settings.
pub fn payload_has_settings(payload: &RunCredsPayload) -> bool {
    payload.grants.is_some()
        || !payload.skills.is_empty()
        || !payload.mcp_servers.is_empty()
        || !payload.instructions.is_empty()
}

pub fn load_job_settings(job_id: &str) -> Option<StoredRunSettings> {
    job_access_dir(job_id)
        .ok()
        .and_then(|d| load_settings_from_dir(&d))
}

pub fn load_session_settings(session_id: &str) -> Option<StoredRunSettings> {
    session_access_dir(session_id)
        .ok()
        .and_then(|d| load_settings_from_dir(&d))
}

fn load_env_from_dir(base_dir: &Path) -> Vec<(String, String)> {
    let creds_dir = base_dir.join(CREDS_SUBDIR);
    let env_dir = creds_dir.join(ENV_SUBDIR);
    let Ok(raw) = fs::read_to_string(creds_dir.join(MANIFEST_FILE)) else {
        return Vec::new();
    };
    let Ok(manifest) = serde_json::from_str::<CredsManifest>(&raw) else {
        return Vec::new();
    };
    let mut out = Vec::new();
    for var in manifest.env_vars {
        if validate_env_name(&var).is_err() {
            continue;
        }
        if let Ok(val) = fs::read_to_string(env_dir.join(&var)) {
            out.push((var, val));
        }
    }
    out
}

fn load_binds_from_dir(base_dir: &Path) -> Vec<(PathBuf, PathBuf)> {
    let creds_dir = base_dir.join(CREDS_SUBDIR);
    let files_dir = creds_dir.join(FILES_SUBDIR);
    let Ok(raw) = fs::read_to_string(creds_dir.join(MANIFEST_FILE)) else {
        return Vec::new();
    };
    let Ok(manifest) = serde_json::from_str::<CredsManifest>(&raw) else {
        return Vec::new();
    };
    manifest
        .binds
        .into_iter()
        .map(|b| (files_dir.join(b.source_name), PathBuf::from(b.dest)))
        .collect()
}

fn has_creds_in_dir(base_dir: &Path) -> bool {
    base_dir.join(CREDS_SUBDIR).exists()
}

fn remove_creds_in_dir(base_dir: &Path) {
    let run_agy_home = base_dir
        .join(CREDS_SUBDIR)
        .join(crate::core::run_settings::RUN_SETTINGS_SUBDIR)
        .join("agy-home");
    if run_agy_home.is_dir() {
        let base_home = std::env::var_os("HOME")
            .map(PathBuf::from)
            .unwrap_or_else(|| PathBuf::from("/home/agent"));
        if let Err(e) =
            crate::core::antigravity_home::sync_back_antigravity_home(&base_home, &run_agy_home)
        {
            tracing::warn!(
                component = "antigravity-home",
                error = %e,
                action = "ignored",
                "failed to sync back refreshed oauth_creds.json"
            );
        }
    }
    let _ = fs::remove_dir_all(base_dir.join(CREDS_SUBDIR));
}

fn job_creds_marks_dir(state_root: &Path) -> PathBuf {
    state_root.join("creds-marks").join("jobs")
}

fn job_creds_expected_dir(state_root: &Path) -> PathBuf {
    state_root.join("creds-expected").join("jobs")
}

fn job_creds_awaiting_dir(state_root: &Path) -> PathBuf {
    state_root.join("creds-awaiting").join("jobs")
}

fn session_creds_expected_dir(state_root: &Path) -> PathBuf {
    state_root.join("creds-expected").join("sessions")
}

pub fn install_job_creds(
    state_root: &Path,
    job_id: &str,
    payload: &RunCredsPayload,
) -> io::Result<()> {
    let dir = job_access_dir(job_id)?;
    let marks = job_creds_marks_dir(state_root);
    let expected = job_creds_expected_dir(state_root);
    fs::create_dir_all(&marks)?;
    fs::create_dir_all(&expected)?;
    fs::write(marks.join(job_id), b"")?;
    fs::write(expected.join(job_id), b"")?;
    let _ = fs::remove_file(job_creds_awaiting_dir(state_root).join(job_id));
    install_into_dir(&dir, payload)
}

/// How long a job may wait for its per-run credentials to be (re-)delivered
/// after a restart before the wait is given up and the job is ended with a
/// reason. The operator re-delivers on every reconcile once the worker is back,
/// so this is a safety net for a credential Secret that is gone and never comes.
pub const CREDS_AWAITING_TIMEOUT: i64 = 10 * 60;

/// The state of a job's wait for its per-run credentials after a restart.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum JobCredsAwaiting {
    /// No awaiting mark; the job is not waiting for credentials.
    None,
    /// Waiting for credentials and still within the bound.
    Waiting,
    /// Waiting longer than [`CREDS_AWAITING_TIMEOUT`].
    Expired,
}

fn now_epoch_secs() -> i64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_secs() as i64)
        .unwrap_or(0)
}

pub fn set_job_creds_awaiting(state_root: &Path, job_id: &str) {
    let awaiting = job_creds_awaiting_dir(state_root);
    if fs::create_dir_all(&awaiting).is_ok() {
        // The marker holds the epoch seconds the wait started so the bound can
        // be enforced; a pre-existing empty marker falls back to its mtime.
        let _ = fs::write(awaiting.join(job_id), now_epoch_secs().to_string());
    }
}

pub fn clear_job_creds_awaiting(state_root: &Path, job_id: &str) {
    let _ = fs::remove_file(job_creds_awaiting_dir(state_root).join(job_id));
}

pub fn is_job_creds_awaiting(state_root: &Path, job_id: &str) -> bool {
    job_creds_awaiting_dir(state_root).join(job_id).exists()
}

/// When a job started waiting for its credentials, from the marker's timestamp
/// or, for a pre-existing empty marker, the marker's mtime.
fn job_creds_awaiting_since(marker: &Path) -> Option<i64> {
    let mtime = fs::metadata(marker)
        .ok()?
        .modified()
        .ok()?
        .duration_since(std::time::UNIX_EPOCH)
        .ok()?;
    if let Ok(text) = fs::read_to_string(marker) {
        if let Ok(secs) = text.trim().parse::<i64>() {
            return Some(secs);
        }
    }
    Some(mtime.as_secs() as i64)
}

/// Whether the job is waiting for its per-run credentials and, if so, whether
/// that wait has run past [`CREDS_AWAITING_TIMEOUT`].
pub fn job_creds_awaiting(state_root: &Path, job_id: &str) -> JobCredsAwaiting {
    let marker = job_creds_awaiting_dir(state_root).join(job_id);
    let Some(since) = job_creds_awaiting_since(&marker) else {
        return JobCredsAwaiting::None;
    };
    if now_epoch_secs().saturating_sub(since) > CREDS_AWAITING_TIMEOUT {
        JobCredsAwaiting::Expired
    } else {
        JobCredsAwaiting::Waiting
    }
}

pub fn has_job_creds_expected(state_root: &Path, job_id: &str) -> bool {
    job_creds_expected_dir(state_root).join(job_id).exists()
}

#[cfg(test)]
pub fn set_job_creds_expected_for_test(state_root: &Path, job_id: &str) {
    let dir = job_creds_expected_dir(state_root);
    fs::create_dir_all(&dir).unwrap();
    fs::write(dir.join(job_id), b"").unwrap();
}

pub fn clear_job_creds_expected(state_root: &Path, job_id: &str) {
    let _ = fs::remove_file(job_creds_expected_dir(state_root).join(job_id));
}

pub fn set_session_creds_expected(state_root: &Path, session_id: &str) {
    let dir = session_creds_expected_dir(state_root);
    if fs::create_dir_all(&dir).is_ok() {
        let _ = fs::write(dir.join(session_id), b"");
    }
}

pub fn clear_session_creds_expected(state_root: &Path, session_id: &str) {
    let _ = fs::remove_file(session_creds_expected_dir(state_root).join(session_id));
}

pub fn has_session_creds_expected(state_root: &Path, session_id: &str) -> bool {
    session_creds_expected_dir(state_root)
        .join(session_id)
        .exists()
}

pub fn has_session_creds(session_id: &str) -> bool {
    session_access_dir(session_id)
        .map(|d| has_creds_in_dir(&d))
        .unwrap_or(false)
}

pub fn has_job_creds(job_id: &str) -> bool {
    job_access_dir(job_id)
        .map(|d| has_creds_in_dir(&d))
        .unwrap_or(false)
}

pub fn remove_job_creds(job_id: &str) {
    if let Ok(dir) = job_access_dir(job_id) {
        remove_creds_in_dir(&dir);
    }
}

pub fn remove_job_creds_and_marks(state_root: &Path, job_id: &str) {
    remove_job_creds(job_id);
    let _ = fs::remove_file(job_creds_marks_dir(state_root).join(job_id));
    let _ = fs::remove_file(job_creds_expected_dir(state_root).join(job_id));
    let _ = fs::remove_file(job_creds_awaiting_dir(state_root).join(job_id));
}

/// Remove per-run credential files for jobs that no longer exist or have finished.
pub fn sweep_job_creds(state_root: &Path) -> usize {
    let Ok(entries) = fs::read_dir(job_creds_marks_dir(state_root)) else {
        return 0;
    };
    let mut removed = 0;
    for entry in entries.flatten() {
        let Some(job_id) = entry.file_name().to_str().map(|s| s.to_string()) else {
            continue;
        };
        let stale = match crate::core::job::JobMetadata::load(state_root, &job_id) {
            Ok(meta) => meta.status.is_some_and(|s| s.is_terminal()),
            Err(_) => true,
        };
        if stale {
            remove_job_creds(&job_id);
            let _ = fs::remove_file(job_creds_marks_dir(state_root).join(&job_id));
            removed += 1;
        }
    }
    removed
}

pub fn load_job_env(job_id: &str) -> Vec<(String, String)> {
    job_access_dir(job_id)
        .map(|d| load_env_from_dir(&d))
        .unwrap_or_default()
}

pub fn job_ro_binds(job_id: &str) -> Vec<(PathBuf, PathBuf)> {
    job_access_dir(job_id)
        .map(|d| load_binds_from_dir(&d))
        .unwrap_or_default()
}

pub fn job_creds_dir(job_id: &str) -> Option<PathBuf> {
    let dir = job_access_dir(job_id).ok()?;
    has_creds_in_dir(&dir).then_some(dir)
}

pub fn install_session_creds(session_id: &str, payload: &RunCredsPayload) -> io::Result<()> {
    install_into_dir(&session_access_dir(session_id)?, payload)
}

pub fn remove_session_creds(session_id: &str) {
    if let Ok(dir) = session_access_dir(session_id) {
        remove_creds_in_dir(&dir);
    }
}

pub fn load_session_env(session_id: &str) -> Vec<(String, String)> {
    session_access_dir(session_id)
        .map(|d| load_env_from_dir(&d))
        .unwrap_or_default()
}

pub fn session_ro_binds(session_id: &str) -> Vec<(PathBuf, PathBuf)> {
    session_access_dir(session_id)
        .map(|d| load_binds_from_dir(&d))
        .unwrap_or_default()
}

pub fn session_creds_dir(session_id: &str) -> Option<PathBuf> {
    let dir = session_access_dir(session_id).ok()?;
    has_creds_in_dir(&dir).then_some(dir)
}

#[cfg(test)]
mod tests {
    use super::*;

    fn encode_b64(input: &[u8]) -> String {
        base64::engine::general_purpose::STANDARD.encode(input)
    }

    fn with_access_root<T>(root: &Path, f: impl FnOnce() -> T) -> T {
        let _guard = crate::core::access_token::lock_access_root_env();
        let prev = std::env::var("KUBEADP_ACCESS_ROOT").ok();
        std::env::set_var("KUBEADP_ACCESS_ROOT", root);
        let res = f();
        match prev {
            Some(v) => std::env::set_var("KUBEADP_ACCESS_ROOT", v),
            None => std::env::remove_var("KUBEADP_ACCESS_ROOT"),
        }
        res
    }

    #[test]
    fn policy_matches_shared_fixture_and_allows_aws() {
        let fixture_path =
            Path::new(env!("CARGO_MANIFEST_DIR")).join("../../tests/run-creds-policy.json");
        let raw = fs::read_to_string(&fixture_path).expect("read shared policy fixture");
        let val: serde_json::Value = serde_json::from_str(&raw).unwrap();
        let to_vec = |key: &str| -> Vec<String> {
            val[key]
                .as_array()
                .unwrap()
                .iter()
                .map(|v| v.as_str().unwrap().to_string())
                .collect()
        };
        assert_eq!(
            DENIED_ENV_EXACT
                .iter()
                .map(|s| s.to_string())
                .collect::<Vec<_>>(),
            to_vec("denied_env_exact")
        );
        assert_eq!(
            DENIED_ENV_PREFIXES
                .iter()
                .map(|s| s.to_string())
                .collect::<Vec<_>>(),
            to_vec("denied_env_prefixes")
        );
        assert_eq!(
            ALLOWED_MOUNT_ROOTS
                .iter()
                .map(|s| s.to_string())
                .collect::<Vec<_>>(),
            to_vec("allowed_mount_roots")
        );
        for v in [
            "AWS_ACCESS_KEY_ID",
            "AWS_SECRET_ACCESS_KEY",
            "AWS_SESSION_TOKEN",
        ] {
            assert!(validate_env_name(v).is_ok(), "{v} should be allowed");
        }
    }

    #[test]
    fn expands_home_agent_and_tilde_to_sandbox_home() {
        let home = Path::new("/run/sandbox-home/j1");
        assert_eq!(
            expand_cred_mount_dest(Path::new("/home/agent/.ssh/id_rsa"), home),
            PathBuf::from("/run/sandbox-home/j1/.ssh/id_rsa")
        );
        assert_eq!(
            expand_cred_mount_dest(Path::new("~/.aws/credentials"), home),
            PathBuf::from("/run/sandbox-home/j1/.aws/credentials")
        );
        assert_eq!(
            expand_cred_mount_dest(Path::new("/etc/kubeadp-run/api.pem"), home),
            PathBuf::from("/etc/kubeadp-run/api.pem")
        );
        assert_eq!(
            validate_mount_path("~/.ssh/id_ed25519").unwrap(),
            "/home/agent/.ssh/id_ed25519"
        );
    }

    #[test]
    fn refuses_reserved_env_binary_env_and_bad_mount_paths() {
        for bad in [
            "PATH",
            "HOME",
            "LD_PRELOAD",
            "KUBEADP_API_TOKEN",
            "AGENT_RUN_FOO",
            "NODE_OPTIONS",
            "GIT_CONFIG_GLOBAL",
            "ANTHROPIC_API_KEY",
            "OPENAI_API_KEY",
        ] {
            assert!(validate_env_name(bad).is_err(), "{bad}");
        }
        assert!(validate_env_bytes(b"a\0b", "MY_ENV").is_err());
        assert!(validate_env_bytes(&[0xff, 0xfe], "MY_ENV").is_err());
        assert!(validate_mount_path("/etc/passwd").is_err());
        assert!(validate_mount_path("/etc/kubeadp-run/../passwd").is_err());
        assert!(validate_mount_path("/etc/kubeadp-run/cert.pem").is_ok());
    }

    #[test]
    fn installs_binary_in_place_renews_tracks_markers_and_redacts() {
        let tmp = tempfile::tempdir().unwrap();
        let state = tmp.path().join("state");
        let secret = b"super-secret-value-xyz";
        let bin = &[0x00u8, 0xff, 0xfe, 0x42];
        let payload = RunCredsPayload {
            items: vec![
                RunCredEntry {
                    name: "api".into(),
                    env: "SERVICE_TOKEN".into(),
                    mount_path: "/etc/kubeadp-run/token".into(),
                    file_mode: Some(0o400),
                    value_b64: Some(encode_b64(secret)),
                    files_b64: BTreeMap::new(),
                },
                RunCredEntry {
                    name: "ks".into(),
                    env: String::new(),
                    mount_path: "/etc/kubeadp-run/keystore.p12".into(),
                    file_mode: Some(0o400),
                    value_b64: Some(encode_b64(bin)),
                    files_b64: BTreeMap::new(),
                },
            ],
            ..Default::default()
        };
        let dbg = format!("{payload:?}");
        assert!(!dbg.contains("super-secret"));
        assert!(dbg.contains("[REDACTED]"));

        with_access_root(tmp.path().join("rt").as_path(), || {
            install_job_creds(&state, "job-1", &payload).unwrap();
            assert!(has_job_creds_expected(&state, "job-1"));
            assert!(has_job_creds("job-1"));
            assert_eq!(
                load_job_env("job-1"),
                vec![("SERVICE_TOKEN".into(), "super-secret-value-xyz".into())]
            );
            let binds = job_ro_binds("job-1");
            assert_eq!(binds.len(), 2);
            let ks_path = job_access_dir("job-1")
                .unwrap()
                .join("creds")
                .join("files")
                .join("ks");
            assert_eq!(fs::read(&ks_path).unwrap(), bin);

            // In-place renewal preserves inode for single-file bind mount.
            #[cfg(unix)]
            let inode_before =
                std::os::unix::fs::MetadataExt::ino(&fs::metadata(&ks_path).unwrap());
            let mut renewed = payload.clone();
            renewed.items[1].value_b64 = Some(encode_b64(&[0x01, 0x02]));
            install_job_creds(&state, "job-1", &renewed).unwrap();
            #[cfg(unix)]
            let inode_after = std::os::unix::fs::MetadataExt::ino(&fs::metadata(&ks_path).unwrap());
            #[cfg(unix)]
            assert_eq!(inode_before, inode_after);
            assert_eq!(fs::read(&ks_path).unwrap(), &[0x01, 0x02]);

            // Sweep removes stale job without spec.access marker.
            assert_eq!(sweep_job_creds(&state), 1);
            assert!(!has_job_creds("job-1"));
            // Expected marker remains for retry guard!
            assert!(has_job_creds_expected(&state, "job-1"));

            remove_job_creds_and_marks(&state, "job-1");
            assert!(!has_job_creds_expected(&state, "job-1"));
        });
    }
}
