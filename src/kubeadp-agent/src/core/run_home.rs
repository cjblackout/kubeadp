// Copyright Contributors to the kubeadp project

//! The home directory of one run.
//!
//! Every sandboxed job and session gets a `HOME` of its own. Nothing a run
//! leaves there (shell files, engine hooks, plugins, tool configuration)
//! reaches another run or the agent, whose own home a run can only read.
//!
//! The run home takes over what the agent, the operator or an administrator
//! put into the agent home: small files are copied, known folders are linked.
//! [`SHARED`] is the complete list of what stays writable for all runs.
//!
//! Between two starts the run could write everything below its home, so a
//! path there is never followed: it is replaced, or opened without links.

use std::collections::{HashMap, HashSet};
use std::ffi::{CString, OsStr};
use std::fs;
use std::io::{Read as _, Write as _};
use std::os::fd::{AsRawFd as _, FromRawFd as _, OwnedFd};
use std::os::unix::ffi::OsStrExt as _;
use std::os::unix::fs::{OpenOptionsExt as _, PermissionsExt as _};
use std::path::{Path, PathBuf};
use std::sync::{LazyLock, Mutex};
use std::time::{SystemTime, UNIX_EPOCH};

use anyhow::{bail, Context, Result};

/// Which sub-folders of an own folder are linked to those of the agent.
enum Links {
    All,
    Only(&'static [&'static str]),
}

/// Folders that exist in the run home itself, parents first. Their files are
/// copied from the agent at every start; the listed sub-folders are links.
const OWN: &[(&str, Links)] = &[
    (
        "",
        Links::Only(&[
            ".ssh",
            ".kube",
            ".aws",
            ".azure",
            ".docker",
            ".gnupg",
            ".terraform.d",
        ]),
    ),
    (
        ".claude",
        Links::Only(&[
            "agents",
            "commands",
            "hooks",
            "output-styles",
            "plugins",
            "rules",
            "skills",
        ]),
    ),
    (
        ".gemini",
        Links::Only(&["commands", "extensions", "policies", "skills"]),
    ),
    (".gemini/config", Links::All),
    (".gemini/antigravity-cli", Links::Only(&["mcp", "plugins"])),
    (".gemini/antigravity-cli/cache", Links::Only(&[])),
    (".config", Links::All),
    (".config/opencode", Links::All),
    (".cargo", Links::Only(&[])),
    (".npm", Links::Only(&[])),
    (".cache", Links::Only(&[])),
    ("go", Links::Only(&[])),
    ("go/pkg", Links::Only(&[])),
];

/// Folders of the agent home every run writes to, with the reason.
const SHARED: &[&str] = &[
    // The agent reads the transcripts and the state of a session, and a
    // retry or restart continues them.
    ".claude/projects",
    ".claude/sessions",
    ".gemini/antigravity-cli/brain",
    ".gemini/antigravity-cli/conversations",
    ".gemini/antigravity-cli/implicit",
    // Downloads and build results; the configuration beside them is not shared.
    ".cache/go-build",
    ".cache/pip",
    ".cache/uv",
    ".cargo/git",
    ".cargo/registry",
    ".npm/_cacache",
    "go/pkg/mod",
];

/// The conversations of OpenCode runs without data folders of their own:
/// sessions, and retries of jobs from before those folders existed.
const SHARED_OPENCODE: &[&str] = &[".local/share/opencode", ".local/state/opencode"];

/// Sign-in files an engine renews by itself. A renewed one goes back to the
/// agent, so that every running session, running job and the next run use it.
pub const SIGN_IN: &[&str] = &[
    ".claude/.credentials.json",
    ANTIGRAVITY_UNIFIED,
    ".gemini/oauth_creds.json",
    ANTIGRAVITY_TOKEN,
];

/// The sign-in of an Antigravity program before 1.6.7.
pub const ANTIGRAVITY_TOKEN: &str = ".gemini/antigravity-cli/antigravity-oauth-token";

/// The sign-in the program makes since 1.6.7. It counts only beside the empty
/// [`ANTIGRAVITY_UNIFIED_MARKER`]; with the marker the older file is ignored.
/// The two belong to different clients, so neither can be turned into the other.
pub const ANTIGRAVITY_UNIFIED: &str = ".gemini/antigravity-cli/antigravity-oauth-token-unified";
pub const ANTIGRAVITY_UNIFIED_MARKER: &str =
    ".gemini/antigravity-cli/antigravity-oauth-token-unified-session";

/// Sign-in files owned by Claude Code.
pub const CLAUDE_SIGN_IN: &[&str] = &[".claude/.credentials.json"];

/// Sign-in files owned by Antigravity.
pub const ANTIGRAVITY_SIGN_IN: &[&str] = &[
    ANTIGRAVITY_UNIFIED,
    ".gemini/oauth_creds.json",
    ANTIGRAVITY_TOKEN,
];

/// Lets the marker follow its file after `rel` was written to or removed from
/// `home`: a marker alone would hide the older sign-in.
fn settle_marker(home: &Path, rel: &str) -> Result<()> {
    if rel != ANTIGRAVITY_UNIFIED {
        return Ok(());
    }
    let marker = Path::new(ANTIGRAVITY_UNIFIED_MARKER);
    let marked = read_file(home, marker, MAX_SIGN_IN_BYTES).is_some();
    let signed_in = read_file(home, Path::new(rel), MAX_SIGN_IN_BYTES).is_some();
    match (signed_in, marked) {
        (true, false) => write_file_beneath_0600(home, marker, b"", SystemTime::now()),
        (false, true) => remove_beneath(home, marker).context("remove the sign-in marker"),
        _ => Ok(()),
    }
}

/// Per-agent lock table serialising all sign-in reads/writes/propagations so an
/// older copy can never replace a newer one.
static AGENT_SIGN_IN_LOCKS: LazyLock<Mutex<HashMap<PathBuf, &'static Mutex<()>>>> =
    LazyLock::new(|| Mutex::new(HashMap::new()));

/// Returns the process-wide mutex guarding sign-in files of `agent_home`.
pub(crate) fn agent_sign_in_lock(agent_home: &Path) -> &'static Mutex<()> {
    let key = fs::canonicalize(agent_home).unwrap_or_else(|_| agent_home.to_path_buf());
    let mut map = AGENT_SIGN_IN_LOCKS
        .lock()
        .unwrap_or_else(|e| e.into_inner());
    map.entry(key)
        .or_insert_with(|| Box::leak(Box::new(Mutex::new(()))))
}

/// Current epoch time in milliseconds.
pub(crate) fn now_epoch_ms() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_millis() as u64)
        .unwrap_or(0)
}

/// Parsed metadata of a complete, usable sign-in file.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct SignInMeta {
    /// Expiry timestamp in epoch milliseconds, when the format carries one.
    pub expires_at_ms: Option<u64>,
}

/// Parses a numeric JSON field as epoch milliseconds.
fn json_epoch_ms(value: &serde_json::Value) -> Option<u64> {
    value
        .as_u64()
        .or_else(|| value.as_i64().and_then(|v| (v > 0).then_some(v as u64)))
        .or_else(|| {
            value
                .as_f64()
                .filter(|v| v.is_finite() && *v > 0.0)
                .map(|v| v as u64)
        })
}

fn non_empty_str<'a>(obj: &'a serde_json::Value, key: &str) -> Option<&'a str> {
    obj.get(key)
        .and_then(|v| v.as_str())
        .map(str::trim)
        .filter(|s| !s.is_empty())
}

/// Validates that `content` holds a complete sign-in for `rel`.
///
/// Empty, malformed, signed-out, or incomplete payloads return `None`.
pub fn parse_complete_sign_in(rel: &str, content: &[u8]) -> Option<SignInMeta> {
    if content.is_empty() || content.len() as u64 > MAX_SIGN_IN_BYTES {
        return None;
    }
    match rel {
        ".claude/.credentials.json" => {
            let val: serde_json::Value = serde_json::from_slice(content).ok()?;
            let oauth = val.get("claudeAiOauth")?;
            non_empty_str(oauth, "accessToken")?;
            non_empty_str(oauth, "refreshToken")?;
            let expires_at_ms = json_epoch_ms(oauth.get("expiresAt")?)?;
            Some(SignInMeta {
                expires_at_ms: Some(expires_at_ms),
            })
        }
        ".gemini/oauth_creds.json" => {
            let val: serde_json::Value = serde_json::from_slice(content).ok()?;
            non_empty_str(&val, "access_token")?;
            non_empty_str(&val, "refresh_token")?;
            let expires_at_ms = match val.get("expiry_date") {
                Some(raw) => Some(json_epoch_ms(raw)?),
                None => None,
            };
            Some(SignInMeta { expires_at_ms })
        }
        ANTIGRAVITY_TOKEN | ANTIGRAVITY_UNIFIED => {
            let text = std::str::from_utf8(content).ok()?.trim();
            if text.is_empty() || text.starts_with('<') {
                return None;
            }
            if text.starts_with('{') {
                let val: serde_json::Value = serde_json::from_str(text).ok()?;
                let obj = val.as_object()?;
                if obj.is_empty() {
                    return None;
                }
                // The program keeps its credentials nested under `token`, with
                // the expiry as an RFC 3339 time.
                if let Some(token) = val.get("token").filter(|t| t.is_object()) {
                    if non_empty_str(token, "access_token").is_none()
                        && non_empty_str(token, "refresh_token").is_none()
                    {
                        return None;
                    }
                    let expires_at_ms = non_empty_str(token, "expiry")
                        .and_then(|t| chrono::DateTime::parse_from_rfc3339(t).ok())
                        .and_then(|t| u64::try_from(t.timestamp_millis()).ok());
                    return Some(SignInMeta { expires_at_ms });
                }
                // A JSON token blob must hold a credential field, never an
                // error payload or unrelated JSON object.
                let has_token = non_empty_str(&val, "access_token").is_some()
                    || non_empty_str(&val, "refresh_token").is_some()
                    || non_empty_str(&val, "token").is_some();
                if !has_token {
                    return None;
                }
                if let Some(exp) = obj.get("expiry_date").or_else(|| obj.get("expiresAt")) {
                    let ms = json_epoch_ms(exp)?;
                    return Some(SignInMeta {
                        expires_at_ms: Some(ms),
                    });
                }
            }
            Some(SignInMeta {
                expires_at_ms: None,
            })
        }
        _ => None,
    }
}

/// Outcome of reading a sign-in file from the agent's own home.
///
/// The agent's file may be a symlink (for example a mounted Secret or
/// ConfigMap). Only [`AgentFileState::Missing`] (`ErrorKind::NotFound`) means
/// the agent is signed out; [`AgentFileState::Unreadable`] (permission error,
/// transient replacement, I/O error, or oversized file) must never remove or
/// alter run copies.
enum AgentFileState {
    Missing,
    Present {
        content: Vec<u8>,
        modified: SystemTime,
    },
    Unreadable,
}

fn read_agent_file(agent_home: &Path, rel: &str, max: u64) -> AgentFileState {
    let path = agent_home.join(rel);
    let mut file = match fs::File::open(&path) {
        Ok(f) => f,
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => return AgentFileState::Missing,
        Err(_) => return AgentFileState::Unreadable,
    };
    let Ok(meta) = file.metadata() else {
        return AgentFileState::Unreadable;
    };
    if !meta.is_file() || meta.len() > max {
        return AgentFileState::Unreadable;
    }
    let Ok(modified) = meta.modified() else {
        return AgentFileState::Unreadable;
    };
    let mut content = Vec::new();
    if std::io::Read::take(&mut file, max + 1)
        .read_to_end(&mut content)
        .is_err()
    {
        return AgentFileState::Unreadable;
    }
    if content.len() as u64 > max {
        return AgentFileState::Unreadable;
    }
    AgentFileState::Present { content, modified }
}

/// Returns `true` when the agent home holds a complete sign-in for `rel`.
///
/// An expired access token accompanied by a valid refresh token is **normal**
/// (an idle program renews it on its next request) and still returns `true`.
/// Only a missing file or a file without valid tokens returns `false`.
pub fn has_agent_sign_in(agent_home: &Path, rel: &str) -> bool {
    match read_agent_file(agent_home, rel, MAX_SIGN_IN_BYTES) {
        AgentFileState::Present { content, .. } => parse_complete_sign_in(rel, &content).is_some(),
        AgentFileState::Missing | AgentFileState::Unreadable => false,
    }
}

/// Returns `true` when the sign-in file `rel` inside `home` carries a complete
/// sign-in whose expiry timestamp is in the past (`expires_at_ms <= now_ms`).
pub fn is_sign_in_expired(home: &Path, rel: &str, now_ms: u64) -> bool {
    let Some((content, _)) = read_file(home, Path::new(rel), MAX_SIGN_IN_BYTES) else {
        return false;
    };
    let Some(meta) = parse_complete_sign_in(rel, &content) else {
        return false;
    };
    meta.expires_at_ms.is_some_and(|exp| exp <= now_ms)
}

/// Returns a comparable stamp for the current sign-in on `agent_home`
/// (`(expires_at_ms, modified_secs, len)`), used to ensure at most one restart
/// per new sign-in.
pub fn sign_in_generation(agent_home: &Path, rel: &str) -> Option<(Option<u64>, u64, usize)> {
    let AgentFileState::Present { content, modified } =
        read_agent_file(agent_home, rel, MAX_SIGN_IN_BYTES)
    else {
        return None;
    };
    let meta = parse_complete_sign_in(rel, &content)?;
    let mtime = modified
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs())
        .unwrap_or(0);
    Some((meta.expires_at_ms, mtime, content.len()))
}

/// Checks that a candidate sign-in file without an expiry timestamp has the
/// same form as the agent's present sign-in file.
///
/// - If the agent file is a JSON object, the candidate must also be a JSON
///   object containing every non-empty string field present on the agent (with
///   non-empty values).
/// - If the agent file is plain text, the candidate must also be plain text
///   (no internal whitespace, same recognizable prefix if any, and a plausible
///   length).
/// - When the form cannot be established, returns `false` so the agent keeps
///   its own file.
fn same_sign_in_form(current_bytes: &[u8], candidate_bytes: &[u8]) -> bool {
    let (Ok(cur_raw), Ok(cand_raw)) = (
        std::str::from_utf8(current_bytes),
        std::str::from_utf8(candidate_bytes),
    ) else {
        return false;
    };
    let (cur, cand) = (cur_raw.trim(), cand_raw.trim());
    if cur.is_empty() || cand.is_empty() {
        return false;
    }

    if cur.starts_with('{') {
        let Ok(serde_json::Value::Object(cur_obj)) = serde_json::from_str::<serde_json::Value>(cur)
        else {
            return false;
        };
        let Ok(serde_json::Value::Object(cand_obj)) =
            serde_json::from_str::<serde_json::Value>(cand)
        else {
            return false;
        };
        if cur_obj.is_empty() {
            return false;
        }
        // Every non-empty string credential field present in the agent file
        // must also be present and non-empty in the candidate.
        for (k, v) in &cur_obj {
            if v.as_str().is_some_and(|s| !s.trim().is_empty())
                && !cand_obj
                    .get(k)
                    .and_then(|cv| cv.as_str())
                    .is_some_and(|s| !s.trim().is_empty())
            {
                return false;
            }
        }
        return true;
    }

    // Plain-text token blob: reject JSON, HTML, or whitespace-bearing text.
    if cand.starts_with('{') || cand.starts_with('<') || cand.chars().any(char::is_whitespace) {
        return false;
    }
    if cur.chars().any(char::is_whitespace) {
        return false;
    }
    // Recognizable token prefixes must match.
    for prefix in ["ya29.", "1//", "eyJ", "sk-"] {
        if cur.starts_with(prefix) && !cand.starts_with(prefix) {
            return false;
        }
    }
    // Plausible length: refuse truncated garbage or arbitrarily tiny values.
    let min_len = if cur.len() >= 16 {
        cur.len() / 2
    } else {
        cur.len()
    };
    let max_len = cur.len().saturating_mul(4).max(64);
    (min_len..=max_len).contains(&cand.len())
}

/// Decides whether `candidate` (from a run) should replace `current` (on the agent).
///
/// A run can NEVER degrade or remove the agent's sign-in:
/// - `candidate` must be a complete sign-in and not expired (`expires_at_ms > now_ms`).
/// - If `current` is missing/incomplete/expired, the valid `candidate` wins.
/// - If both have an expiry timestamp, `candidate.expires_at_ms` must be strictly
///   greater than `current.expires_at_ms`.
/// - If neither has an expiry timestamp, `candidate` must match the form of
///   `current` ([`same_sign_in_form`]), `candidate_mtime` must be strictly newer
///   than `current_mtime`, and the bytes must differ.
fn should_take_over(
    rel: &str,
    current_bytes: &[u8],
    current_mtime: SystemTime,
    candidate_bytes: &[u8],
    candidate_mtime: SystemTime,
    now_ms: u64,
) -> bool {
    if candidate_bytes == current_bytes {
        return false;
    }
    let Some(cand_meta) = parse_complete_sign_in(rel, candidate_bytes) else {
        return false;
    };
    if cand_meta.expires_at_ms.is_some_and(|exp| exp <= now_ms) {
        return false;
    }
    let cur_meta = parse_complete_sign_in(rel, current_bytes);
    match (cur_meta, cand_meta.expires_at_ms) {
        (None, _) => true,
        (Some(cur), Some(cand_exp)) => match cur.expires_at_ms {
            None => true,
            Some(cur_exp) => {
                if cur_exp <= now_ms {
                    true
                } else {
                    cand_exp > cur_exp
                }
            }
        },
        (Some(cur), None) => {
            if cur.expires_at_ms.is_some_and(|exp| exp > now_ms) {
                return false;
            }
            if !same_sign_in_form(current_bytes, candidate_bytes) {
                return false;
            }
            candidate_mtime > current_mtime
        }
    }
}

/// Files that belong to one run and are not taken over from the agent.
const NOT_COPIED: &[&str] = &[".gemini/antigravity-cli/cache/last_conversations.json"];

/// Larger files are data, no configuration. The `.claude.json` of a busy agent
/// reaches some megabytes; without it Claude Code shows its first-start screens.
const MAX_COPY_BYTES: u64 = 32 * 1024 * 1024;
const MAX_SIGN_IN_BYTES: u64 = 64 * 1024;

/// The prepared home of a run and what it may use outside of it.
#[derive(Debug, Clone)]
pub struct RunHome {
    pub home: PathBuf,
    /// Folders of the agent home the run writes to.
    pub shared: Vec<PathBuf>,
    /// Folders of the agent home the run only reads.
    pub linked: Vec<PathBuf>,
}

/// The home of a job: kept for its retries, removed with its data.
pub fn job_home(state_root: &Path, job_id: &str) -> PathBuf {
    crate::core::job_data::job_data_dir(state_root, job_id).join("home")
}

/// The folder with the data of all sessions.
pub fn session_data_root(state_root: &Path) -> PathBuf {
    state_root.join("session-data")
}

/// The home of a session: kept for its restarts, removed with the session.
pub fn session_home(state_root: &Path, session: &str) -> PathBuf {
    session_data_root(state_root).join(session).join("home")
}

/// Creates or updates the home of a run. No process of the run may be alive.
/// `opencode_data`: the run keeps its OpenCode conversations in the agent home.
pub fn prepare(agent_home: &Path, home: &Path, opencode_data: bool) -> Result<RunHome> {
    let _guard = agent_sign_in_lock(agent_home)
        .lock()
        .unwrap_or_else(|e| e.into_inner());
    let mut out = RunHome {
        home: home.to_path_buf(),
        shared: Vec::new(),
        linked: Vec::new(),
    };
    if let Some(parent) = home.parent() {
        fs::create_dir_all(parent).with_context(|| format!("create '{}'", parent.display()))?;
    }
    let shared: Vec<&str> = SHARED
        .iter()
        .chain(SHARED_OPENCODE.iter().filter(|_| opencode_data))
        .copied()
        .collect();

    for (rel, links) in OWN {
        let (from, to) = (agent_home.join(rel), home.join(rel));
        own_dir(&to)?;
        for name in SIGN_IN
            .iter()
            .filter(|s| Path::new(s).parent() == Some(Path::new(rel)))
        {
            // Signed out on the agent: no copy stays behind.
            if !agent_home.join(name).exists() {
                remove(&home.join(name))?;
                settle_marker(home, name)?;
            }
        }
        let Ok(entries) = fs::read_dir(&from) else {
            continue;
        };
        for entry in entries.flatten() {
            let name = entry.file_name();
            let path = Path::new(rel).join(&name);
            // A mounted Secret or ConfigMap shows its files as links.
            let Ok(meta) = fs::metadata(entry.path()) else {
                continue;
            };
            let listed = |list: &[&str]| list.iter().any(|p| Path::new(p) == path);
            if meta.is_file() {
                if meta.len() <= MAX_COPY_BYTES && !is_leftover(&name) && !listed(NOT_COPIED) {
                    copy_file(&entry.path(), &to.join(&name))?;
                }
            } else if meta.is_dir()
                && !shared.iter().any(|p| Path::new(p).starts_with(&path))
                && !OWN.iter().any(|(p, _)| Path::new(p) == path)
                && match links {
                    Links::All => true,
                    Links::Only(names) => names.iter().any(|n| OsStr::new(n) == name),
                }
            {
                link(&entry.path(), &to.join(&name))?;
                out.linked.push(entry.path());
            }
        }
    }
    for rel in shared {
        let (from, to) = (agent_home.join(rel), home.join(rel));
        fs::create_dir_all(&from).with_context(|| format!("create '{}'", from.display()))?;
        for parent in Path::new(rel)
            .ancestors()
            .skip(1)
            .collect::<Vec<_>>()
            .iter()
            .rev()
        {
            own_dir(&home.join(parent))?;
        }
        link(&from, &to)?;
        out.shared.push(from);
    }
    Ok(out)
}

/// Outcome of synchronising one run home against the agent home.
#[derive(Debug, Clone, Default, PartialEq, Eq)]
pub struct SignInSyncOutcome {
    /// Sign-in files taken over from the run into the agent home.
    pub taken_over: Vec<&'static str>,
    /// Sign-in files copied from the agent home into the run home.
    pub handed_out: Vec<&'static str>,
    /// Sign-in files removed from the run home because the agent is signed out.
    pub removed: Vec<&'static str>,
}

/// Takes a sign-in the run renewed over into the agent home. Only the files of
/// [`SIGN_IN`], only where the agent is signed in, and only a small regular
/// file with a complete, unexpired sign-in that is strictly newer than the one
/// of the agent.
///
/// If a run leaves an empty, signed-out, incomplete, expired, or older file,
/// it is ignored and the run receives the agent's copy instead.
pub fn take_back_sign_in(agent_home: &Path, home: &Path) -> Result<()> {
    let _guard = agent_sign_in_lock(agent_home)
        .lock()
        .unwrap_or_else(|e| e.into_inner());
    let _ = sync_one_run_locked(agent_home, home, None, SIGN_IN, now_epoch_ms())?;
    Ok(())
}

/// Synchronises a single run home with the agent home under the per-agent lock.
/// When `state_root` is provided and the run wins a renewal, the new sign-in
/// is immediately handed out to every other session and job home under
/// `state_root`.
pub fn sync_sign_in(
    agent_home: &Path,
    state_root: &Path,
    home: &Path,
    files: &[&'static str],
) -> Result<SignInSyncOutcome> {
    let _guard = agent_sign_in_lock(agent_home)
        .lock()
        .unwrap_or_else(|e| e.into_inner());
    sync_one_run_locked(agent_home, home, Some(state_root), files, now_epoch_ms())
}

/// Hands out the current sign-in files from `agent_home` to every active
/// session home, Antigravity session state home, and job home under
/// `state_root`. Emits one structured log line per file handed out (never a
/// token or fragment).
pub fn hand_out_sign_in_to_all_runs(agent_home: &Path, state_root: &Path, files: &[&'static str]) {
    let _guard = agent_sign_in_lock(agent_home)
        .lock()
        .unwrap_or_else(|e| e.into_inner());
    let counts = hand_out_locked(agent_home, state_root, files, None);
    for (rel, recipients) in counts {
        let expires_at_ms = match read_agent_file(agent_home, rel, MAX_SIGN_IN_BYTES) {
            AgentFileState::Present { content, .. } => {
                parse_complete_sign_in(rel, &content).and_then(|m| m.expires_at_ms)
            }
            _ => None,
        };
        tracing::info!(
            component = "sign-in",
            file = %rel,
            source = "agent-auth-page",
            expires_at_ms,
            recipients = recipients,
            "agent sign-in updated and handed out to runs"
        );
    }
}

/// File metadata stamp used by [`SignInWatcher`] to skip reading and parsing
/// sign-in files that have not changed since the previous poll.
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
struct FileStamp {
    len: u64,
    modified: SystemTime,
    ino: u64,
}

fn stamp_of(meta: &fs::Metadata) -> Option<FileStamp> {
    use std::os::unix::fs::MetadataExt as _;
    Some(FileStamp {
        len: meta.len(),
        modified: meta.modified().ok()?,
        ino: meta.ino(),
    })
}

/// Daemon-level watcher that synchronises sign-in copies between the agent
/// home and all session homes, Antigravity session state homes, and job homes.
///
/// Tracks the file stamp (`len`, `modified`, `ino`) of every observed file so
/// unchanged files are never read or parsed on idle ticks.
#[derive(Debug, Default)]
pub struct SignInWatcher {
    agent_stamps: HashMap<&'static str, Option<FileStamp>>,
    run_stamps: HashMap<(PathBuf, &'static str), Option<FileStamp>>,
    /// Runs that failed on their most recent sync attempt; warnings are logged
    /// once when a run enters this set and cleared once it succeeds again.
    failed_runs: HashSet<PathBuf>,
}

impl SignInWatcher {
    pub fn new() -> Self {
        Self::default()
    }

    /// Synchronises all runs whose sign-in file stamp changed, or all runs if
    /// an agent sign-in file stamp changed. Each run is handled independently:
    /// a failure in one run never blocks the others, logs one warning when it
    /// starts failing, and leaves its stamp un-updated so it is retried on the
    /// next tick. Stamps of deleted runs are pruned automatically.
    ///
    /// Returns the list of sign-in files that changed on the agent.
    pub fn sync_if_changed(
        &mut self,
        agent_home: &Path,
        state_root: &Path,
        files: &[&'static str],
    ) -> Result<Vec<&'static str>> {
        let mut agent_changed: Vec<&'static str> = Vec::new();
        // Changed since the last look; the first look finds every file "changed".
        let mut replaced: Vec<&'static str> = Vec::new();
        for &rel in files {
            let cur = fs::metadata(agent_home.join(rel))
                .ok()
                .and_then(|m| stamp_of(&m));
            let prev = self.agent_stamps.get(rel).copied();
            if prev != Some(cur) {
                agent_changed.push(rel);
                if prev.is_some() {
                    replaced.push(rel);
                }
            }
        }

        let runs = all_run_homes(state_root);
        let live_set: HashSet<&PathBuf> = runs.iter().collect();
        self.run_stamps.retain(|(p, _), _| live_set.contains(p));
        self.failed_runs.retain(|p| live_set.contains(p));

        let mut changed_runs: Vec<(PathBuf, Vec<&'static str>)> = Vec::new();
        for run_home in &runs {
            let mut rels = Vec::new();
            for &rel in files {
                let cur = fs::symlink_metadata(run_home.join(rel))
                    .ok()
                    .and_then(|m| stamp_of(&m));
                let key = (run_home.clone(), rel);
                let prev = self.run_stamps.get(&key).copied();
                if prev != Some(cur)
                    || agent_changed.contains(&rel)
                    || self.failed_runs.contains(run_home)
                {
                    rels.push(rel);
                }
            }
            if !rels.is_empty() {
                changed_runs.push((run_home.clone(), rels));
            }
        }

        if agent_changed.is_empty() && changed_runs.is_empty() {
            return Ok(Vec::new());
        }

        let _guard = agent_sign_in_lock(agent_home)
            .lock()
            .unwrap_or_else(|e| e.into_inner());
        let now_ms = now_epoch_ms();
        let mut promoted: Vec<&'static str> = Vec::new();
        let mut any_failed_for: HashSet<&'static str> = HashSet::new();
        for (run_home, rels) in changed_runs {
            match sync_one_run_locked(agent_home, &run_home, Some(state_root), &rels, now_ms) {
                Ok(out) => {
                    self.failed_runs.remove(&run_home);
                    for rel in out.taken_over {
                        if !promoted.contains(&rel) {
                            promoted.push(rel);
                        }
                    }
                    // Record stamps only after the sync for this run succeeded.
                    for &rel in &rels {
                        let cur = fs::symlink_metadata(run_home.join(rel))
                            .ok()
                            .and_then(|m| stamp_of(&m));
                        self.run_stamps.insert((run_home.clone(), rel), cur);
                    }
                }
                Err(e) => {
                    for &rel in &rels {
                        any_failed_for.insert(rel);
                    }
                    if self.failed_runs.insert(run_home.clone()) {
                        tracing::warn!(
                            component = "sign-in",
                            run_home = %run_home.display(),
                            error = %format!("{e:#}"),
                            action = "retry",
                            "failed to synchronise sign-in for run home; other runs continue"
                        );
                    }
                }
            }
        }

        // Refresh agent stamps only for files that had no failing run, and
        // refresh run stamps for any sibling run rewritten by a promotion.
        for &rel in files {
            if !any_failed_for.contains(rel) {
                let cur = fs::metadata(agent_home.join(rel))
                    .ok()
                    .and_then(|m| stamp_of(&m));
                self.agent_stamps.insert(rel, cur);
            }
        }
        if !promoted.is_empty() {
            for run_home in &runs {
                if self.failed_runs.contains(run_home) {
                    continue;
                }
                for &rel in &promoted {
                    let cur = fs::symlink_metadata(run_home.join(rel))
                        .ok()
                        .and_then(|m| stamp_of(&m));
                    self.run_stamps.insert((run_home.clone(), rel), cur);
                }
            }
        }

        // Log when the agent file changed from an external update (not already
        // logged by `sync_one_run_locked` on promotion).
        for rel in &replaced {
            if !promoted.contains(rel) {
                let expires_at_ms = match read_agent_file(agent_home, rel, MAX_SIGN_IN_BYTES) {
                    AgentFileState::Present { content, .. } => {
                        parse_complete_sign_in(rel, &content).and_then(|m| m.expires_at_ms)
                    }
                    _ => None,
                };
                tracing::info!(
                    component = "sign-in",
                    file = %rel,
                    source = "agent-home",
                    expires_at_ms,
                    "agent sign-in file changed; synchronised runs"
                );
            }
        }

        Ok(if !promoted.is_empty() {
            promoted
        } else {
            agent_changed
        })
    }
}

/// Human-readable source label for a run home path (never contains secrets).
fn run_source_label(home: &Path) -> String {
    let mut comps = home.components().rev();
    let leaf = comps.next().and_then(|c| c.as_os_str().to_str());
    let name = comps.next().and_then(|c| c.as_os_str().to_str());
    let kind = comps.next().and_then(|c| c.as_os_str().to_str());
    match (kind, name, leaf) {
        (Some("session-data"), Some(n), _) => format!("session/{n}"),
        (Some("job-data"), Some(n), _) => format!("job/{n}"),
        (_, Some(n), _) => format!("run/{n}"),
        _ => "run".to_string(),
    }
}

/// Removes the given sign-in files from every session home, Antigravity
/// session state home, and job home under `state_root` without following any
/// symlink inside a run home.
pub fn remove_sign_in_from_all_runs(state_root: &Path, files: &[&'static str]) -> Result<()> {
    for run_home in all_run_homes(state_root) {
        for rel in files {
            match remove_beneath(&run_home, Path::new(rel)) {
                Ok(()) => settle_marker(&run_home, rel)?,
                Err(e) if e.kind() == std::io::ErrorKind::NotFound => {}
                Err(e) => {
                    return Err(e).with_context(|| {
                        format!("remove sign-in '{}' from '{}'", rel, run_home.display())
                    });
                }
            }
        }
    }
    Ok(())
}

/// Lists all run homes under `state_root` that may hold sign-in copies:
/// - `<state_root>/session-data/<session>/home`
/// - `<state_root>/session-data/<session>/antigravity`
/// - `<state_root>/job-data/<job_id>/home`
pub fn all_run_homes(state_root: &Path) -> Vec<PathBuf> {
    let mut out = Vec::new();
    let sess_root = session_data_root(state_root);
    if let Ok(entries) = fs::read_dir(&sess_root) {
        for entry in entries.flatten() {
            let dir = entry.path();
            for sub in ["home", "antigravity"] {
                let candidate = dir.join(sub);
                if candidate.is_dir() {
                    out.push(candidate);
                }
            }
        }
    }
    let job_root = crate::core::job_data::job_data_root(state_root);
    if let Ok(entries) = fs::read_dir(&job_root) {
        for entry in entries.flatten() {
            let candidate = entry.path().join("home");
            if candidate.is_dir() {
                out.push(candidate);
            }
        }
    }
    out
}

fn hand_out_locked(
    agent_home: &Path,
    state_root: &Path,
    files: &[&'static str],
    skip_home: Option<&Path>,
) -> Vec<(&'static str, usize)> {
    let skip_canon = skip_home.and_then(|p| fs::canonicalize(p).ok());
    let mut counts: HashMap<&'static str, usize> = HashMap::new();
    for run_home in all_run_homes(state_root) {
        if let Some(ref skip) = skip_canon {
            if fs::canonicalize(&run_home).ok().as_ref() == Some(skip) {
                continue;
            }
        } else if let Some(skip) = skip_home {
            if run_home == skip {
                continue;
            }
        }
        for &rel in files {
            let target = agent_home.join(rel);
            let AgentFileState::Present {
                content: agent_bytes,
                modified: agent_mtime,
            } = read_agent_file(agent_home, rel, MAX_SIGN_IN_BYTES)
            else {
                continue;
            };
            if parse_complete_sign_in(rel, &agent_bytes).is_none() {
                continue;
            }
            // Skip runs that do not already hold the parent directory as a real
            // folder (for example, an OpenCode session without `.claude/`, or a
            // run that replaced the folder with a symlink).
            if let Some(parent) = Path::new(rel).parent() {
                if open_beneath(&run_home, parent).is_none() {
                    continue;
                }
            }
            // Never overwrite a strictly newer valid sign-in that this run
            // just wrote (simultaneous renewal race): leave it in place so it
            // is promoted into the agent home instead of lost.
            if let Some((ref run_bytes, run_mtime)) =
                read_file(&run_home, Path::new(rel), MAX_SIGN_IN_BYTES)
            {
                if should_take_over(
                    rel,
                    &agent_bytes,
                    agent_mtime,
                    run_bytes,
                    run_mtime,
                    now_epoch_ms(),
                ) {
                    continue;
                }
            }
            match write_file_beneath_0600(&run_home, Path::new(rel), &agent_bytes, agent_mtime)
                .and_then(|()| settle_marker(&run_home, rel))
            {
                Ok(()) => *counts.entry(rel).or_insert(0) += 1,
                Err(e) => {
                    tracing::warn!(
                        component = "run-home",
                        target = %target.display(),
                        run_home = %run_home.display(),
                        rel = %rel,
                        error = %format!("{e:#}"),
                        action = "retry",
                        "failed to hand out sign-in to run home"
                    );
                }
            }
        }
    }
    files
        .iter()
        .copied()
        .map(|rel| (rel, counts.get(rel).copied().unwrap_or(0)))
        .collect()
}

fn sync_one_run_locked(
    agent_home: &Path,
    home: &Path,
    state_root: Option<&Path>,
    files: &[&'static str],
    now_ms: u64,
) -> Result<SignInSyncOutcome> {
    let mut outcome = SignInSyncOutcome::default();
    let mut taken_rels: Vec<(&'static str, Option<u64>)> = Vec::new();

    for &rel in files {
        let target = agent_home.join(rel);
        let (current_bytes, current_mtime) =
            match read_agent_file(agent_home, rel, MAX_SIGN_IN_BYTES) {
                AgentFileState::Present { content, modified } => (content, modified),
                // The program of the run moved the older sign-in of the agent
                // to the newer form.
                AgentFileState::Missing
                    if rel == ANTIGRAVITY_UNIFIED
                        && files.contains(&ANTIGRAVITY_TOKEN)
                        && has_agent_sign_in(agent_home, ANTIGRAVITY_TOKEN) =>
                {
                    (Vec::new(), UNIX_EPOCH)
                }
                AgentFileState::Missing => {
                    // Agent is genuinely signed out (ENOENT): never accept a
                    // sign-in back from a run, and drop any stale copy left inside
                    // the run home.
                    if remove_beneath(home, Path::new(rel)).is_ok() {
                        outcome.removed.push(rel);
                        settle_marker(home, rel)?;
                    }
                    continue;
                }
                AgentFileState::Unreadable => {
                    // Transient read error, oversized file, or permission issue on
                    // the agent home: change nothing and never delete run copies.
                    continue;
                }
            };

        let candidate = read_file(home, Path::new(rel), MAX_SIGN_IN_BYTES);
        let took_over = match candidate {
            Some((ref cand_bytes, cand_mtime))
                if should_take_over(
                    rel,
                    &current_bytes,
                    current_mtime,
                    cand_bytes,
                    cand_mtime,
                    now_ms,
                ) =>
            {
                let new_exp = parse_complete_sign_in(rel, cand_bytes).and_then(|m| m.expires_at_ms);
                write_file(&target, cand_bytes)
                    .with_context(|| format!("take over the renewed sign-in '{rel}'"))?;
                settle_marker(agent_home, rel)?;
                // Preserve the newer modification time on the agent file.
                if let Ok(f) = fs::File::options().write(true).open(&target) {
                    let _ = f.set_modified(cand_mtime);
                }
                outcome.taken_over.push(rel);
                taken_rels.push((rel, new_exp));
                true
            }
            _ => false,
        };

        if !took_over {
            // The run's file was missing, invalid, expired, incomplete, older,
            // or a symlink: restore the agent's copy when it is complete and
            // differs from the run's copy.
            if parse_complete_sign_in(rel, &current_bytes).is_some() {
                let needs_copy = match candidate {
                    Some((ref cand_bytes, _)) => cand_bytes != &current_bytes,
                    None => true,
                };
                if needs_copy {
                    // Do not follow symlinks; only write if parent is a real dir.
                    let parent_is_real = Path::new(rel)
                        .parent()
                        .is_some_and(|p| open_beneath(home, p).is_some());
                    if parent_is_real {
                        write_file_beneath_0600(
                            home,
                            Path::new(rel),
                            &current_bytes,
                            current_mtime,
                        )?;
                        settle_marker(home, rel)?;
                        outcome.handed_out.push(rel);
                    }
                }
            } else if current_bytes.is_empty()
                && !candidate.is_some_and(|(c, _)| parse_complete_sign_in(rel, &c).is_some())
            {
                // The run has no usable newer form either: the older one counts.
                let _ = remove_beneath(home, Path::new(rel));
                settle_marker(home, rel)?;
            }
        }
    }

    if !taken_rels.is_empty() {
        let rel_list: Vec<&'static str> = taken_rels.iter().map(|(r, _)| *r).collect();
        let recipients = match state_root {
            Some(root) => hand_out_locked(agent_home, root, &rel_list, Some(home)),
            None => Vec::new(),
        };
        let source = run_source_label(home);
        for (rel, expires_at_ms) in taken_rels {
            let count = recipients
                .iter()
                .find(|(r, _)| *r == rel)
                .map(|(_, c)| *c)
                .unwrap_or(0);
            tracing::info!(
                component = "sign-in",
                file = %rel,
                source = %source,
                expires_at_ms,
                recipients = count,
                "agent sign-in updated and handed out to runs"
            );
        }
    }
    Ok(outcome)
}

/// Atomically writes `content` with mode `0600` to `root/rel` without
/// following any symlink below `root`. Preserves `modified` as the file mtime.
pub(crate) fn write_file_beneath_0600(
    root: &Path,
    rel: &Path,
    content: &[u8],
    modified: SystemTime,
) -> Result<()> {
    let (Some(parent), Some(name)) = (rel.parent(), rel.file_name()) else {
        bail!("'{}' has no parent folder or file name", rel.display());
    };
    let dir = open_beneath(root, parent).with_context(|| {
        format!(
            "parent '{}' below '{}' is missing or a symlink",
            parent.display(),
            root.display()
        )
    })?;
    let name_c = CString::new(name.as_bytes())
        .with_context(|| format!("invalid file name '{}'", name.to_string_lossy()))?;
    let tmp_name = format!(".tmp-signin-{}-{}", std::process::id(), now_epoch_ms());
    let tmp_c = CString::new(tmp_name.as_str()).context("invalid temp file name")?;
    // SAFETY: `dir` is an open directory descriptor and `tmp_c` is NUL-terminated.
    let fd = unsafe {
        libc::openat(
            dir.as_raw_fd(),
            tmp_c.as_ptr(),
            libc::O_WRONLY | libc::O_CREAT | libc::O_EXCL | libc::O_NOFOLLOW | libc::O_CLOEXEC,
            0o600 as libc::c_uint,
        )
    };
    if fd < 0 {
        return Err(std::io::Error::last_os_error())
            .with_context(|| format!("create temp sign-in file in '{}'", parent.display()));
    }
    // SAFETY: `openat` returned a fresh descriptor owned only by us.
    let mut file: fs::File = unsafe { OwnedFd::from_raw_fd(fd) }.into();
    let write_res = (|| -> std::io::Result<()> {
        file.write_all(content)?;
        file.set_modified(modified)?;
        file.sync_data()?;
        Ok(())
    })();
    drop(file);
    if let Err(e) = write_res {
        // SAFETY: best-effort cleanup of temp file we just created.
        unsafe { libc::unlinkat(dir.as_raw_fd(), tmp_c.as_ptr(), 0) };
        return Err(e).with_context(|| format!("write temp sign-in file '{}'", rel.display()));
    }
    // SAFETY: `dir` is an open directory descriptor; `tmp_c` and `name_c` are NUL-terminated.
    if unsafe {
        libc::renameat(
            dir.as_raw_fd(),
            tmp_c.as_ptr(),
            dir.as_raw_fd(),
            name_c.as_ptr(),
        )
    } != 0
    {
        let err = std::io::Error::last_os_error();
        unsafe { libc::unlinkat(dir.as_raw_fd(), tmp_c.as_ptr(), 0) };
        return Err(err).with_context(|| format!("replace sign-in file '{}'", rel.display()));
    }
    Ok(())
}

/// Temporary files an engine left behind when it was stopped, databases and
/// logs: nothing another run can use.
fn is_leftover(name: &OsStr) -> bool {
    let name = name.to_string_lossy();
    name.contains(".tmp.")
        || [".db", ".db-wal", ".db-shm", ".log"]
            .iter()
            .any(|end| name.ends_with(end))
}

/// Makes `path` a real folder, whatever the run put in its place.
fn own_dir(path: &Path) -> Result<()> {
    match fs::symlink_metadata(path) {
        Ok(meta) if meta.is_dir() => {}
        Ok(_) => {
            remove(path)?;
            fs::create_dir(path).with_context(|| format!("create '{}'", path.display()))?;
        }
        Err(_) => fs::create_dir(path).with_context(|| format!("create '{}'", path.display()))?,
    }
    fs::set_permissions(path, fs::Permissions::from_mode(0o700))
        .with_context(|| format!("chmod 0700 '{}'", path.display()))
}

fn remove(path: &Path) -> Result<()> {
    let removed = match fs::symlink_metadata(path) {
        Ok(meta) if meta.is_dir() => fs::remove_dir_all(path),
        Ok(_) => fs::remove_file(path),
        Err(_) => return Ok(()),
    };
    removed.with_context(|| format!("remove '{}'", path.display()))
}

fn link(target: &Path, path: &Path) -> Result<()> {
    if fs::read_link(path).is_ok_and(|old| old == target) {
        return Ok(());
    }
    remove(path)?;
    std::os::unix::fs::symlink(target, path)
        .with_context(|| format!("link '{}' to '{}'", path.display(), target.display()))
}

/// Copies with the modification time: it tells a renewed sign-in from the copy.
fn copy_file(from: &Path, to: &Path) -> Result<()> {
    let mut source = fs::File::open(from).with_context(|| format!("open '{}'", from.display()))?;
    let meta = source.metadata()?;
    remove(to)?;
    let mut copy = fs::OpenOptions::new()
        .write(true)
        .create_new(true)
        .mode(0o600 | (meta.permissions().mode() & 0o100))
        .open(to)
        .with_context(|| format!("create '{}'", to.display()))?;
    std::io::copy(&mut source, &mut copy)
        .with_context(|| format!("copy '{}' to '{}'", from.display(), to.display()))?;
    copy.set_modified(meta.modified()?)?;
    Ok(())
}

fn write_file(path: &Path, content: &[u8]) -> Result<()> {
    let Some(parent) = path.parent() else {
        bail!("'{}' has no folder", path.display());
    };
    // Created with mode 0600.
    let mut tmp = tempfile::NamedTempFile::new_in(parent)?;
    tmp.write_all(content)?;
    tmp.persist(path)?;
    Ok(())
}

/// Reads a file in a place a run can write: only a regular file of at most
/// `max` bytes, and without following any link below `root`.
pub(crate) fn read_beneath(root: &Path, rel: &Path, max: u64) -> Option<Vec<u8>> {
    read_file(root, rel, max).map(|(content, _)| content)
}

fn read_file(root: &Path, rel: &Path, max: u64) -> Option<(Vec<u8>, SystemTime)> {
    let file = open_beneath(root, rel)?;
    let meta = file.metadata().ok().filter(|meta| meta.is_file())?;
    let mut content = Vec::new();
    file.take(max + 1).read_to_end(&mut content).ok()?;
    (content.len() as u64 <= max).then_some((content, meta.modified().ok()?))
}

/// Removes a file in a place a run can write, without following any link
/// below `root`: the run could put one in place of a folder at any time.
pub(crate) fn remove_beneath(root: &Path, rel: &Path) -> std::io::Result<()> {
    let not_found = || std::io::Error::from(std::io::ErrorKind::NotFound);
    let (parent, name) = (rel.parent(), rel.file_name());
    let name = CString::new(name.ok_or_else(not_found)?.as_bytes())?;
    let dir = open_beneath(root, parent.unwrap_or(Path::new(""))).ok_or_else(not_found)?;
    // SAFETY: `dir` is an open file and `name` a NUL-terminated string.
    match unsafe { libc::unlinkat(dir.as_raw_fd(), name.as_ptr(), 0) } {
        0 => Ok(()),
        _ => Err(std::io::Error::last_os_error()),
    }
}

/// Opens a file below `root` without following any link on the way.
fn open_beneath(root: &Path, rel: &Path) -> Option<fs::File> {
    let mut dir: OwnedFd = fs::OpenOptions::new()
        .read(true)
        .custom_flags(libc::O_DIRECTORY | libc::O_NOFOLLOW)
        .open(root)
        .ok()?
        .into();
    let mut parts = rel.components().peekable();
    while let Some(part) = parts.next() {
        let name = CString::new(part.as_os_str().as_bytes()).ok()?;
        let kind = if parts.peek().is_some() {
            libc::O_DIRECTORY
        } else {
            libc::O_NONBLOCK
        };
        // SAFETY: `dir` is an open folder and `name` a NUL-terminated string.
        let fd = unsafe {
            libc::openat(
                dir.as_raw_fd(),
                name.as_ptr(),
                libc::O_RDONLY | libc::O_NOFOLLOW | libc::O_CLOEXEC | kind,
            )
        };
        if fd < 0 {
            return None;
        }
        // SAFETY: `openat` returned a new descriptor that nobody else owns.
        dir = unsafe { OwnedFd::from_raw_fd(fd) };
    }
    Some(dir.into())
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::time::Duration;

    fn write(path: PathBuf, content: &str) {
        fs::create_dir_all(path.parent().unwrap()).unwrap();
        fs::write(path, content).unwrap();
    }

    fn agent_home(root: &Path) -> PathBuf {
        let home = root.join("agent");
        write(home.join(".gitconfig"), "[user]\n");
        write(home.join(".claude.json"), "{}");
        write(home.join(".claude/settings.json"), "{\"hooks\":{}}");
        write(home.join(".claude/.credentials.json"), "{\"token\":1}");
        write(home.join(".claude/skills/one/SKILL.md"), "skill");
        write(home.join(".claude/todos/left.json"), "left");
        write(home.join(".gemini/config/mcp_config.json"), "{}");
        write(home.join(".config/opencode/opencode.json"), "{}");
        write(home.join(".config/opencode/node_modules/p/index.js"), "p");
        write(home.join(".cargo/registry/index"), "i");
        write(home.join(".unknown/file"), "left");
        home
    }

    /// Everything in `dir` that is no link, with its content.
    fn snapshot(dir: &Path) -> std::collections::BTreeMap<PathBuf, String> {
        walkdir(dir)
            .into_iter()
            .map(|p| (p.clone(), fs::read_to_string(&p).unwrap()))
            .collect()
    }

    fn walkdir(dir: &Path) -> Vec<PathBuf> {
        let mut out = Vec::new();
        for entry in fs::read_dir(dir).unwrap().flatten() {
            let kind = entry.file_type().unwrap();
            if kind.is_dir() {
                out.extend(walkdir(&entry.path()));
            } else if kind.is_file() {
                out.push(entry.path());
            }
        }
        out
    }

    #[test]
    fn what_one_run_leaves_reaches_neither_the_agent_nor_another_run() {
        let tmp = tempfile::tempdir().unwrap();
        let agent = agent_home(tmp.path());
        let before = snapshot(&agent);
        let first = prepare(&agent, &tmp.path().join("one"), false).unwrap();

        let planted = [
            ".bashrc",
            ".gitconfig",
            ".npmrc",
            ".claude.json",
            ".claude/settings.json",
            ".claude/history.jsonl",
            ".gemini/config/mcp_config.json",
            ".gemini/antigravity-cli/settings.json",
            ".config/opencode/opencode.json",
            ".cargo/config.toml",
            ".cargo/bin/cargo",
            ".local/bin/git",
        ];
        for rel in planted {
            write(first.home.join(rel), "planted");
        }
        assert_eq!(snapshot(&agent), before);

        let second = prepare(&agent, &tmp.path().join("two"), false).unwrap();
        for (path, content) in snapshot(&second.home) {
            assert_ne!(content, "planted", "{}", path.display());
        }
        // Every writable place of the agent home is on the list.
        for dir in &second.shared {
            assert!(SHARED.contains(&dir.strip_prefix(&agent).unwrap().to_str().unwrap()));
        }
        assert!(second.linked.iter().all(|dir| !second.shared.contains(dir)));
    }

    #[test]
    fn a_run_sees_the_configuration_of_the_agent_and_no_leftovers() {
        let tmp = tempfile::tempdir().unwrap();
        let agent = agent_home(tmp.path());
        let run = prepare(&agent, &tmp.path().join("run"), false).unwrap();
        for rel in [
            ".gitconfig",
            ".claude/settings.json",
            ".claude/skills/one/SKILL.md",
            ".config/opencode/node_modules/p/index.js",
            ".cargo/registry/index",
        ] {
            assert!(run.home.join(rel).is_file(), "{rel}");
        }
        for rel in [".unknown", ".claude/todos", ".local"] {
            assert!(!run.home.join(rel).exists(), "{rel}");
        }
        assert!(run.linked.contains(&agent.join(".claude/skills")));
        assert!(!run.shared.iter().any(|p| p.ends_with("opencode")));
        let session = prepare(&agent, &tmp.path().join("session"), true).unwrap();
        assert!(session
            .shared
            .contains(&agent.join(".local/share/opencode")));
    }

    #[test]
    fn a_restart_keeps_the_data_of_the_run_and_follows_no_link_it_left() {
        let tmp = tempfile::tempdir().unwrap();
        let agent = agent_home(tmp.path());
        let home = tmp.path().join("run");
        prepare(&agent, &home, false).unwrap();
        write(home.join(".claude/todos/mine.json"), "mine");

        // The run replaced a folder and a file by links to a foreign place.
        let foreign = tmp.path().join("foreign");
        write(foreign.join("settings.json"), "foreign");
        fs::remove_dir_all(home.join(".gemini")).unwrap();
        std::os::unix::fs::symlink(&foreign, home.join(".gemini")).unwrap();
        fs::remove_file(home.join(".claude/settings.json")).unwrap();
        std::os::unix::fs::symlink(
            foreign.join("settings.json"),
            home.join(".claude/settings.json"),
        )
        .unwrap();

        prepare(&agent, &home, false).unwrap();
        assert_eq!(snapshot(&foreign).len(), 1);
        assert_eq!(
            fs::read_to_string(foreign.join("settings.json")).unwrap(),
            "foreign"
        );
        assert!(home.join(".gemini/config/mcp_config.json").is_file());
        assert_eq!(
            fs::read_to_string(home.join(".claude/settings.json")).unwrap(),
            "{\"hooks\":{}}"
        );
        assert_eq!(
            fs::read_to_string(home.join(".claude/todos/mine.json")).unwrap(),
            "mine"
        );
    }

    #[test]
    fn a_file_is_removed_only_below_the_home() {
        let tmp = tempfile::tempdir().unwrap();
        let (home, foreign) = (tmp.path().join("run"), tmp.path().join("foreign"));
        write(home.join("logs/a.log"), "a");
        write(foreign.join("a.log"), "a");
        std::os::unix::fs::symlink(&foreign, home.join("link")).unwrap();
        remove_beneath(&home, Path::new("logs/a.log")).unwrap();
        assert!(!home.join("logs/a.log").exists());
        assert!(remove_beneath(&home, Path::new("link/a.log")).is_err());
        assert!(foreign.join("a.log").exists());
    }

    fn claude_creds(access: &str, refresh: &str, expires_at_ms: u64) -> String {
        serde_json::json!({
            "claudeAiOauth": {
                "accessToken": access,
                "refreshToken": refresh,
                "expiresAt": expires_at_ms,
            }
        })
        .to_string()
    }

    fn agy_creds(access: &str, refresh: &str, expiry_date_ms: u64) -> String {
        serde_json::json!({
            "access_token": access,
            "refresh_token": refresh,
            "expiry_date": expiry_date_ms,
        })
        .to_string()
    }

    #[test]
    fn only_a_renewed_sign_in_goes_back() {
        let tmp = tempfile::tempdir().unwrap();
        let agent = agent_home(tmp.path());
        let base = agent.join(".claude/.credentials.json");
        let now = now_epoch_ms();
        let t1 = now + 600_000;
        let t2 = now + 1_200_000;
        let t3 = now + 1_800_000;
        let past = now.saturating_sub(60_000);
        let c1 = claude_creds("at-1", "rt-1", t1);
        let c2 = claude_creds("at-2", "rt-2", t2);
        let c3 = claude_creds("at-3", "rt-3", t3);
        write(base.clone(), &c1);

        let home = tmp.path().join("run");
        prepare(&agent, &home, false).unwrap();
        let own = home.join(".claude/.credentials.json");
        let renew = |content: &str| {
            fs::write(&own, content).unwrap();
            fs::File::options()
                .write(true)
                .open(&own)
                .unwrap()
                .set_modified(SystemTime::now() + Duration::from_secs(60))
                .unwrap();
        };
        let taken = || {
            take_back_sign_in(&agent, &home).unwrap();
            fs::read_to_string(&base).unwrap()
        };

        assert_eq!(taken(), c1);

        // Invalid, empty, signed-out, incomplete, expired, and older files are
        // all rejected and the run receives the agent's good copy back.
        for bad in [
            "no json".to_string(),
            "".to_string(),
            "{}".to_string(),
            r#"{"token":2}"#.to_string(),
            r#"{"claudeAiOauth":{}}"#.to_string(),
            serde_json::json!({"claudeAiOauth":{"accessToken":"","refreshToken":"rt","expiresAt":t2}}).to_string(),
            serde_json::json!({"claudeAiOauth":{"accessToken":"at","refreshToken":"","expiresAt":t2}}).to_string(),
            serde_json::json!({"claudeAiOauth":{"accessToken":"at","refreshToken":"rt"}}).to_string(),
            claude_creds("at-expired", "rt-expired", past),
            claude_creds("at-older", "rt-older", t1 - 10_000),
        ] {
            renew(&bad);
            assert_eq!(taken(), c1, "bad payload must not overwrite agent: {bad}");
            assert_eq!(
                fs::read_to_string(&own).unwrap(),
                c1,
                "run must get agent copy back after bad payload: {bad}"
            );
        }

        // Complete, unexpired, strictly newer sign-in is taken over.
        renew(&c2);
        assert_eq!(taken(), c2);

        // A folder the run replaced by a link is not followed on read or write.
        let foreign = tmp.path().join("foreign");
        write(foreign.join(".credentials.json"), &c3);
        fs::remove_dir_all(home.join(".claude")).unwrap();
        std::os::unix::fs::symlink(&foreign, home.join(".claude")).unwrap();
        assert_eq!(taken(), c2);
        assert_eq!(
            fs::read_to_string(foreign.join(".credentials.json")).unwrap(),
            c3
        );

        // A file replaced by a link is not followed on read, and the link itself
        // is safely replaced without modifying the foreign target.
        fs::remove_file(home.join(".claude")).unwrap();
        fs::create_dir_all(home.join(".claude")).unwrap();
        std::os::unix::fs::symlink(foreign.join(".credentials.json"), &own).unwrap();
        assert_eq!(taken(), c2);
        assert_eq!(
            fs::read_to_string(foreign.join(".credentials.json")).unwrap(),
            c3
        );
        assert_eq!(fs::read_to_string(&own).unwrap(), c2);

        // Signed out: the run gets no sign-in and brings none back.
        fs::remove_file(&base).unwrap();
        prepare(&agent, &home, false).unwrap();
        assert!(!own.exists());
        renew(&c3);
        take_back_sign_in(&agent, &home).unwrap();
        assert!(!base.exists());
    }

    #[test]
    fn failed_renewal_in_one_session_keeps_agent_sign_in_for_restart() {
        let tmp = tempfile::tempdir().unwrap();
        let agent = agent_home(tmp.path());
        let state_root = tmp.path().join("state");
        let now = now_epoch_ms();
        let good = claude_creds("at-good", "rt-good", now + 3_600_000);
        write(agent.join(".claude/.credentials.json"), &good);

        let sess_home = session_home(&state_root, "s1");
        prepare(&agent, &sess_home, false).unwrap();

        // Simulate a failed renewal leaving a signed-out/empty file with a newer mtime.
        let own = sess_home.join(".claude/.credentials.json");
        fs::write(
            &own,
            r#"{"claudeAiOauth":{"accessToken":"","refreshToken":""}}"#,
        )
        .unwrap();
        fs::File::options()
            .write(true)
            .open(&own)
            .unwrap()
            .set_modified(SystemTime::now() + Duration::from_secs(120))
            .unwrap();

        sync_sign_in(&agent, &state_root, &sess_home, CLAUDE_SIGN_IN).unwrap();
        assert_eq!(
            fs::read_to_string(agent.join(".claude/.credentials.json")).unwrap(),
            good
        );
        assert_eq!(fs::read_to_string(&own).unwrap(), good);

        // After a daemon restart, preparing a session home sees the good sign-in.
        let sess_after = session_home(&state_root, "s2");
        prepare(&agent, &sess_after, false).unwrap();
        assert_eq!(
            fs::read_to_string(sess_after.join(".claude/.credentials.json")).unwrap(),
            good
        );
    }

    #[test]
    fn renewal_reaches_agent_other_sessions_and_running_job_and_signout_clears_all() {
        let tmp = tempfile::tempdir().unwrap();
        let agent = agent_home(tmp.path());
        let state_root = tmp.path().join("state");
        let now = now_epoch_ms();
        let c1 = claude_creds("at-1", "rt-1", now + 600_000);
        let c2 = claude_creds("at-2", "rt-2", now + 1_200_000);
        let c3 = claude_creds("at-3", "rt-3", now + 1_800_000);
        write(agent.join(".claude/.credentials.json"), &c1);

        let s1 = session_home(&state_root, "s1");
        let s2 = session_home(&state_root, "s2");
        let j1 = job_home(&state_root, "j1");
        prepare(&agent, &s1, false).unwrap();
        prepare(&agent, &s2, false).unwrap();
        prepare(&agent, &j1, false).unwrap();

        // Session s1 renews -> reaches agent, s2, and j1 immediately.
        fs::write(s1.join(".claude/.credentials.json"), &c2).unwrap();
        let out = sync_sign_in(&agent, &state_root, &s1, CLAUDE_SIGN_IN).unwrap();
        assert_eq!(out.taken_over, vec![".claude/.credentials.json"]);
        for home in [&agent, &s1, &s2, &j1] {
            let p = home.join(".claude/.credentials.json");
            assert_eq!(fs::read_to_string(&p).unwrap(), c2, "{}", p.display());
            let mode = fs::metadata(&p).unwrap().permissions().mode() & 0o777;
            assert_eq!(mode, 0o600, "{}", p.display());
        }

        // Agent re-authenticates -> reaches s1, s2, and j1.
        write(agent.join(".claude/.credentials.json"), &c3);
        hand_out_sign_in_to_all_runs(&agent, &state_root, CLAUDE_SIGN_IN);
        for home in [&agent, &s1, &s2, &j1] {
            assert_eq!(
                fs::read_to_string(home.join(".claude/.credentials.json")).unwrap(),
                c3
            );
        }

        // Sign-out removes all copies.
        fs::remove_file(agent.join(".claude/.credentials.json")).unwrap();
        remove_sign_in_from_all_runs(&state_root, CLAUDE_SIGN_IN).unwrap();
        for home in [&s1, &s2, &j1] {
            assert!(!home.join(".claude/.credentials.json").exists());
        }
    }

    #[test]
    fn simultaneous_renewals_end_with_the_newest_copy_everywhere() {
        let tmp = tempfile::tempdir().unwrap();
        let agent = agent_home(tmp.path());
        let state_root = tmp.path().join("state");
        let now = now_epoch_ms();
        let base = claude_creds("at-base", "rt-base", now + 300_000);
        let older = claude_creds("at-older", "rt-older", now + 900_000);
        let newest = claude_creds("at-newest", "rt-newest", now + 1_800_000);
        write(agent.join(".claude/.credentials.json"), &base);

        let s1 = session_home(&state_root, "s1");
        let s2 = session_home(&state_root, "s2");
        prepare(&agent, &s1, false).unwrap();
        prepare(&agent, &s2, false).unwrap();

        fs::write(s1.join(".claude/.credentials.json"), &older).unwrap();
        fs::write(s2.join(".claude/.credentials.json"), &newest).unwrap();

        let (a1, r1, h1) = (agent.clone(), state_root.clone(), s1.clone());
        let (a2, r2, h2) = (agent.clone(), state_root.clone(), s2.clone());
        let t1 = std::thread::spawn(move || sync_sign_in(&a1, &r1, &h1, CLAUDE_SIGN_IN).unwrap());
        let t2 = std::thread::spawn(move || sync_sign_in(&a2, &r2, &h2, CLAUDE_SIGN_IN).unwrap());
        t1.join().unwrap();
        t2.join().unwrap();

        // Sync both once more so whichever finished first observes the winner.
        sync_sign_in(&agent, &state_root, &s1, CLAUDE_SIGN_IN).unwrap();
        sync_sign_in(&agent, &state_root, &s2, CLAUDE_SIGN_IN).unwrap();

        for home in [&agent, &s1, &s2] {
            assert_eq!(
                fs::read_to_string(home.join(".claude/.credentials.json")).unwrap(),
                newest
            );
        }
    }

    #[test]
    fn login_inside_session_replaces_expired_agent_sign_in() {
        let tmp = tempfile::tempdir().unwrap();
        let agent = agent_home(tmp.path());
        let state_root = tmp.path().join("state");
        let now = now_epoch_ms();
        let expired = claude_creds("at-old", "rt-old", now.saturating_sub(60_000));
        let fresh = claude_creds("at-fresh", "rt-fresh", now + 3_600_000);
        write(agent.join(".claude/.credentials.json"), &expired);

        let s1 = session_home(&state_root, "s1");
        let s2 = session_home(&state_root, "s2");
        prepare(&agent, &s1, false).unwrap();
        prepare(&agent, &s2, false).unwrap();

        fs::write(s1.join(".claude/.credentials.json"), &fresh).unwrap();
        let out = sync_sign_in(&agent, &state_root, &s1, CLAUDE_SIGN_IN).unwrap();
        assert_eq!(out.taken_over, vec![".claude/.credentials.json"]);
        assert_eq!(
            fs::read_to_string(agent.join(".claude/.credentials.json")).unwrap(),
            fresh
        );
        assert_eq!(
            fs::read_to_string(s2.join(".claude/.credentials.json")).unwrap(),
            fresh
        );
    }

    #[test]
    fn antigravity_oauth_creds_rejects_incomplete_or_expired() {
        let tmp = tempfile::tempdir().unwrap();
        let agent = agent_home(tmp.path());
        let state_root = tmp.path().join("state");
        let now = now_epoch_ms();
        let good = agy_creds("at-1", "rt-1", now + 600_000);
        let newer = agy_creds("at-2", "rt-2", now + 1_200_000);
        let expired = agy_creds("at-exp", "rt-exp", now.saturating_sub(5_000));
        write(agent.join(".gemini/oauth_creds.json"), &good);

        let s1 = session_home(&state_root, "s1");
        prepare(&agent, &s1, false).unwrap();
        let own = s1.join(".gemini/oauth_creds.json");

        for bad in [
            "{}".to_string(),
            r#"{"access_token":"at"}"#.to_string(),
            r#"{"refresh_token":"rt"}"#.to_string(),
            expired,
        ] {
            fs::write(&own, &bad).unwrap();
            sync_sign_in(&agent, &state_root, &s1, ANTIGRAVITY_SIGN_IN).unwrap();
            assert_eq!(
                fs::read_to_string(agent.join(".gemini/oauth_creds.json")).unwrap(),
                good
            );
            assert_eq!(fs::read_to_string(&own).unwrap(), good);
        }

        fs::write(&own, &newer).unwrap();
        sync_sign_in(&agent, &state_root, &s1, ANTIGRAVITY_SIGN_IN).unwrap();
        assert_eq!(
            fs::read_to_string(agent.join(".gemini/oauth_creds.json")).unwrap(),
            newer
        );
    }

    #[test]
    fn expired_access_token_with_refresh_token_counts_as_signed_in() {
        let tmp = tempfile::tempdir().unwrap();
        let agent = agent_home(tmp.path());
        let expired = claude_creds("at-old", "rt-valid", now_epoch_ms().saturating_sub(60_000));
        write(agent.join(".claude/.credentials.json"), &expired);
        assert!(has_agent_sign_in(&agent, ".claude/.credentials.json"));

        // Missing or tokenless file counts as signed out.
        write(
            agent.join(".claude/.credentials.json"),
            r#"{"claudeAiOauth":{}}"#,
        );
        assert!(!has_agent_sign_in(&agent, ".claude/.credentials.json"));
        fs::remove_file(agent.join(".claude/.credentials.json")).unwrap();
        assert!(!has_agent_sign_in(&agent, ".claude/.credentials.json"));
    }

    #[test]
    fn unreadable_agent_file_never_removes_run_copy_and_symlink_agent_file_works() {
        let tmp = tempfile::tempdir().unwrap();
        let agent = agent_home(tmp.path());
        let state_root = tmp.path().join("state");
        let now = now_epoch_ms();
        let good = claude_creds("at-1", "rt-1", now + 600_000);
        let target_file = tmp.path().join("mounted-secret-credentials.json");
        write(target_file.clone(), &good);
        let agent_cred = agent.join(".claude/.credentials.json");
        fs::remove_file(&agent_cred).unwrap();
        std::os::unix::fs::symlink(&target_file, &agent_cred).unwrap();

        let s1 = session_home(&state_root, "s1");
        prepare(&agent, &s1, false).unwrap();
        let run_cred = s1.join(".claude/.credentials.json");
        assert_eq!(fs::read_to_string(&run_cred).unwrap(), good);

        // Oversized agent file is Unreadable: run copy must stay untouched.
        let huge = "x".repeat((MAX_SIGN_IN_BYTES + 1024) as usize);
        fs::write(&target_file, &huge).unwrap();
        sync_sign_in(&agent, &state_root, &s1, CLAUDE_SIGN_IN).unwrap();
        assert_eq!(fs::read_to_string(&run_cred).unwrap(), good);

        // Genuine NotFound removes the run copy.
        fs::remove_file(&agent_cred).unwrap();
        sync_sign_in(&agent, &state_root, &s1, CLAUDE_SIGN_IN).unwrap();
        assert!(!run_cred.exists());
    }

    #[test]
    fn antigravity_token_blob_rejects_arbitrary_json_and_html() {
        let rel = ".gemini/antigravity-cli/antigravity-oauth-token";
        assert!(parse_complete_sign_in(rel, b"opaque-token-value").is_some());
        assert!(parse_complete_sign_in(rel, br#"{"access_token":"at"}"#).is_some());
        assert!(parse_complete_sign_in(rel, b"").is_none());
        assert!(parse_complete_sign_in(rel, b"   \n  ").is_none());
        assert!(parse_complete_sign_in(rel, b"{}").is_none());
        assert!(parse_complete_sign_in(rel, br#"{"error":"invalid_grant"}"#).is_none());
        assert!(parse_complete_sign_in(rel, br#"{"unrelated":true}"#).is_none());
        assert!(parse_complete_sign_in(rel, b"<html>502 Bad Gateway</html>").is_none());
    }

    #[test]
    fn antigravity_sign_in_in_the_form_of_the_program_is_shared() {
        for rel in [ANTIGRAVITY_TOKEN, ANTIGRAVITY_UNIFIED] {
            sign_in_of_the_program_is_shared(rel);
        }
    }

    fn sign_in_of_the_program_is_shared(rel: &str) {
        let marked = |home: &Path| home.join(ANTIGRAVITY_UNIFIED_MARKER).exists();
        let blob = |access: &str, refresh: &str, expiry: &str| {
            serde_json::json!({
                "token": {
                    "access_token": access, "token_type": "Bearer",
                    "refresh_token": refresh, "expiry": expiry, "expires_in": 3599,
                },
                "auth_method": "consumer", "id_token_email": "a@example.org",
            })
            .to_string()
        };
        let first = blob("at-1", "rt", "2099-01-01T10:00:00.533575271Z");
        let renewed = blob("at-2", "rt", "2099-01-01T11:00:00.1Z");
        assert_eq!(
            parse_complete_sign_in(rel, first.as_bytes()).and_then(|m| m.expires_at_ms),
            Some(4_070_944_800_533)
        );
        let blank = blob("", "", "2099-01-01T12:00:00Z");
        assert!(parse_complete_sign_in(rel, blank.as_bytes()).is_none());

        let tmp = tempfile::tempdir().unwrap();
        let agent = agent_home(tmp.path());
        let state_root = tmp.path().join("state");
        let states: Vec<PathBuf> = ["s1", "s2"]
            .iter()
            .map(|s| crate::core::antigravity_home::session_state_home(&state_root, s))
            .collect();
        for state in &states {
            fs::create_dir_all(state.join(rel).parent().unwrap()).unwrap();
        }
        let read = |home: &Path| fs::read_to_string(home.join(rel)).unwrap();
        let mut watcher = SignInWatcher::new();
        let mut sync = || {
            watcher
                .sync_if_changed(&agent, &state_root, SIGN_IN)
                .unwrap()
        };

        // A sign-in on the agent reaches the running sessions.
        write(agent.join(rel), &first);
        sync();
        assert!(states.iter().all(|s| read(s) == first));
        assert!(states
            .iter()
            .all(|s| marked(s) == (rel == ANTIGRAVITY_UNIFIED)));
        // A renewal in one session reaches the agent and the other session.
        fs::write(states[0].join(rel), &renewed).unwrap();
        sync();
        assert_eq!(read(&agent), renewed);
        assert_eq!(read(&states[1]), renewed);
        // An empty copy is refilled and never taken over.
        fs::write(states[1].join(rel), &blank).unwrap();
        sync();
        assert_eq!(read(&agent), renewed);
        assert_eq!(read(&states[1]), renewed);
        // A sign-out leaves neither the file nor the marker behind.
        fs::remove_file(agent.join(rel)).unwrap();
        sync();
        assert!(states.iter().all(|s| !s.join(rel).exists() && !marked(s)));
    }

    #[test]
    fn older_antigravity_sign_in_moved_by_a_run_reaches_the_agent() {
        let blob = |expiry: &str| {
            format!(
                r#"{{"token":{{"access_token":"a","refresh_token":"r","expiry":"{expiry}"}},"auth_method":"consumer"}}"#
            )
        };
        let tmp = tempfile::tempdir().unwrap();
        let agent = agent_home(tmp.path());
        let state_root = tmp.path().join("state");
        let state = crate::core::antigravity_home::session_state_home(&state_root, "s1");
        fs::create_dir_all(state.join(ANTIGRAVITY_TOKEN).parent().unwrap()).unwrap();
        let (old, new) = (blob("2099-01-01T10:00:00Z"), blob("2099-01-01T11:00:00Z"));
        write(agent.join(ANTIGRAVITY_TOKEN), &old);
        fs::write(state.join(ANTIGRAVITY_UNIFIED), &new).unwrap();
        fs::write(state.join(ANTIGRAVITY_UNIFIED_MARKER), "").unwrap();

        sync_sign_in(&agent, &state_root, &state, SIGN_IN).unwrap();
        for home in [&agent, &state] {
            assert_eq!(
                fs::read_to_string(home.join(ANTIGRAVITY_UNIFIED)).unwrap(),
                new
            );
            assert!(home.join(ANTIGRAVITY_UNIFIED_MARKER).exists());
        }

        // A run whose newer sign-in is gone falls back to the older one.
        fs::remove_file(agent.join(ANTIGRAVITY_UNIFIED)).unwrap();
        fs::write(state.join(ANTIGRAVITY_UNIFIED), "").unwrap();
        sync_sign_in(&agent, &state_root, &state, SIGN_IN).unwrap();
        assert!(!state.join(ANTIGRAVITY_UNIFIED_MARKER).exists());
        assert!(state.join(ANTIGRAVITY_TOKEN).exists());
        write(agent.join(ANTIGRAVITY_UNIFIED), &new);

        // An agent without any sign-in accepts none.
        for rel in [
            ANTIGRAVITY_TOKEN,
            ANTIGRAVITY_UNIFIED,
            ANTIGRAVITY_UNIFIED_MARKER,
        ] {
            fs::remove_file(agent.join(rel)).unwrap();
        }
        sync_sign_in(&agent, &state_root, &state, SIGN_IN).unwrap();
        assert!(!agent.join(ANTIGRAVITY_UNIFIED).exists());
        assert!(!state.join(ANTIGRAVITY_UNIFIED).exists());
        assert!(!state.join(ANTIGRAVITY_UNIFIED_MARKER).exists());
    }

    #[test]
    fn sign_in_watcher_skips_unchanged_and_propagates_job_renewal() {
        let tmp = tempfile::tempdir().unwrap();
        let agent = agent_home(tmp.path());
        let state_root = tmp.path().join("state");
        let now = now_epoch_ms();
        let c1 = claude_creds("at-1", "rt-1", now + 600_000);
        let c2 = claude_creds("at-2", "rt-2", now + 1_200_000);
        write(agent.join(".claude/.credentials.json"), &c1);

        let j1 = job_home(&state_root, "j1");
        let s1 = session_home(&state_root, "s1");
        prepare(&agent, &j1, false).unwrap();
        prepare(&agent, &s1, false).unwrap();

        let mut watcher = SignInWatcher::new();
        let _ = watcher
            .sync_if_changed(&agent, &state_root, SIGN_IN)
            .unwrap();
        // Idle tick: nothing changed, returns empty without rewriting.
        assert!(watcher
            .sync_if_changed(&agent, &state_root, SIGN_IN)
            .unwrap()
            .is_empty());

        // Job renews -> watcher promotes to agent and hands out to session s1.
        fs::write(j1.join(".claude/.credentials.json"), &c2).unwrap();
        let changed = watcher
            .sync_if_changed(&agent, &state_root, SIGN_IN)
            .unwrap();
        assert_eq!(changed, vec![".claude/.credentials.json"]);
        assert_eq!(
            fs::read_to_string(agent.join(".claude/.credentials.json")).unwrap(),
            c2
        );
        assert_eq!(
            fs::read_to_string(s1.join(".claude/.credentials.json")).unwrap(),
            c2
        );
    }

    #[test]
    fn antigravity_token_blob_rejects_mismatched_form_garbage_and_truncated() {
        let rel = ".gemini/antigravity-cli/antigravity-oauth-token";
        let now = now_epoch_ms();
        let cur_time = SystemTime::now();
        let newer_time = cur_time + Duration::from_secs(60);

        // Plain-text token with prefix.
        let cur_plain = b"ya29.a0AfH6SMBxValidLengthTokenValue123456";
        assert!(!should_take_over(
            rel, cur_plain, cur_time, b"x", newer_time, now
        ));
        assert!(!should_take_over(
            rel,
            cur_plain,
            cur_time,
            b"ya29.short",
            newer_time,
            now
        ));
        assert!(!should_take_over(
            rel,
            cur_plain,
            cur_time,
            b"other.a0AfH6SMBxValidLengthTokenValue123456",
            newer_time,
            now
        ));
        assert!(!should_take_over(
            rel,
            cur_plain,
            cur_time,
            br#"{"access_token":"ya29.a0AfH6SMBxValidLengthTokenValue123456"}"#,
            newer_time,
            now
        ));
        assert!(should_take_over(
            rel,
            cur_plain,
            cur_time,
            b"ya29.a0AfH6SMBxRenewedLengthTokenValue999999",
            newer_time,
            now
        ));

        // JSON token blob must retain every non-empty string field.
        let cur_json = br#"{"access_token":"at-1","refresh_token":"rt-1"}"#;
        assert!(!should_take_over(
            rel,
            cur_json,
            cur_time,
            b"ya29.plain-replacing-json",
            newer_time,
            now
        ));
        assert!(!should_take_over(
            rel,
            cur_json,
            cur_time,
            br#"{"access_token":"at-2"}"#,
            newer_time,
            now
        ));
        assert!(!should_take_over(
            rel,
            cur_json,
            cur_time,
            br#"{"access_token":"at-2","refresh_token":""}"#,
            newer_time,
            now
        ));
        assert!(should_take_over(
            rel,
            cur_json,
            cur_time,
            br#"{"access_token":"at-2","refresh_token":"rt-2"}"#,
            newer_time,
            now
        ));
    }

    #[test]
    fn sign_in_watcher_isolates_failing_run_and_prunes_deleted_runs() {
        let tmp = tempfile::tempdir().unwrap();
        let agent = agent_home(tmp.path());
        let state_root = tmp.path().join("state");
        let now = now_epoch_ms();
        let c1 = claude_creds("at-1", "rt-1", now + 600_000);
        let c2 = claude_creds("at-2", "rt-2", now + 1_200_000);
        write(agent.join(".claude/.credentials.json"), &c1);

        let r1 = session_home(&state_root, "r1-good");
        let r2 = session_home(&state_root, "r2-fail");
        let r3 = session_home(&state_root, "r3-good");
        prepare(&agent, &r1, false).unwrap();
        prepare(&agent, &r2, false).unwrap();
        prepare(&agent, &r3, false).unwrap();

        let mut watcher = SignInWatcher::new();
        let _ = watcher.sync_if_changed(&agent, &state_root, CLAUDE_SIGN_IN);

        // Make r2 fail atomically even as root by replacing its
        // .claude/.credentials.json with a directory; sync_one_run_locked
        // propagates the write error so SignInWatcher records r2 in failed_runs
        // without blocking healthy siblings r1 and r3.
        let r2_cred = r2.join(".claude/.credentials.json");
        fs::remove_file(&r2_cred).unwrap();
        fs::create_dir(&r2_cred).unwrap();
        write(agent.join(".claude/.credentials.json"), &c2);
        let _ = watcher
            .sync_if_changed(&agent, &state_root, CLAUDE_SIGN_IN)
            .unwrap();
        assert_eq!(
            fs::read_to_string(r1.join(".claude/.credentials.json")).unwrap(),
            c2
        );
        assert_eq!(
            fs::read_to_string(r3.join(".claude/.credentials.json")).unwrap(),
            c2
        );
        assert!(
            watcher.failed_runs.contains(&r2),
            "failing run must be recorded for retry without blocking healthy runs"
        );

        // Deleting r2 prunes its cached stamps and failure entry.
        fs::remove_dir_all(r2.parent().unwrap()).unwrap();
        let _ = watcher
            .sync_if_changed(&agent, &state_root, CLAUDE_SIGN_IN)
            .unwrap();
        assert!(!watcher.run_stamps.keys().any(|(p, _)| p == &r2));
        assert!(!watcher.failed_runs.contains(&r2));
    }
}
