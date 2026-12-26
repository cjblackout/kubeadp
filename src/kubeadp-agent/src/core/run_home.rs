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

use std::ffi::{CString, OsStr};
use std::fs;
use std::io::{Read as _, Write as _};
use std::os::fd::{AsRawFd as _, FromRawFd as _, OwnedFd};
use std::os::unix::ffi::OsStrExt as _;
use std::os::unix::fs::{OpenOptionsExt as _, PermissionsExt as _};
use std::path::{Path, PathBuf};
use std::time::SystemTime;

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
/// agent, so that the next run and the agent use it.
const SIGN_IN: &[&str] = &[
    ".claude/.credentials.json",
    ".gemini/oauth_creds.json",
    ".gemini/antigravity-cli/antigravity-oauth-token",
];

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

/// Takes a sign-in the run renewed over into the agent home. Only the files of
/// [`SIGN_IN`], only where the agent is signed in, and only a small regular
/// file with plain text that is newer than the one of the agent.
pub fn take_back_sign_in(agent_home: &Path, home: &Path) -> Result<()> {
    for rel in SIGN_IN {
        let target = agent_home.join(rel);
        let Ok(current) = fs::metadata(&target) else {
            continue;
        };
        let Some((content, modified)) = read_file(home, Path::new(rel), MAX_SIGN_IN_BYTES) else {
            continue;
        };
        if modified <= current.modified()? {
            continue;
        }
        let valid = if rel.ends_with(".json") {
            serde_json::from_slice::<serde_json::Value>(&content).is_ok()
        } else {
            std::str::from_utf8(&content).is_ok_and(|text| !text.trim().is_empty())
        };
        if !valid || fs::read(&target).is_ok_and(|old| old == content) {
            continue;
        }
        write_file(&target, &content)
            .with_context(|| format!("take over the renewed sign-in '{rel}'"))?;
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

    #[test]
    fn only_a_renewed_sign_in_goes_back() {
        let tmp = tempfile::tempdir().unwrap();
        let agent = agent_home(tmp.path());
        let home = tmp.path().join("run");
        prepare(&agent, &home, false).unwrap();
        let (own, base) = (
            home.join(".claude/.credentials.json"),
            agent.join(".claude/.credentials.json"),
        );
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

        assert_eq!(taken(), "{\"token\":1}");
        renew("no json");
        assert_eq!(taken(), "{\"token\":1}");
        renew("{\"token\":2}");
        assert_eq!(taken(), "{\"token\":2}");

        // A folder the run replaced by a link is not followed.
        let foreign = tmp.path().join("foreign");
        write(foreign.join(".credentials.json"), "{\"secret\":1}");
        fs::remove_dir_all(home.join(".claude")).unwrap();
        std::os::unix::fs::symlink(&foreign, home.join(".claude")).unwrap();
        assert_eq!(taken(), "{\"token\":2}");

        // Signed out: the run gets no sign-in and brings none back.
        fs::remove_file(&base).unwrap();
        prepare(&agent, &home, false).unwrap();
        assert!(!own.exists());
        renew("{\"token\":3}");
        take_back_sign_in(&agent, &home).unwrap();
        assert!(!base.exists());
    }
}
