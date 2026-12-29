//! Read-only "is this RUNNING job actually working" signals, built from the
//! job log mtime, a bounded scan of the job worktree, and the job's live
//! child processes (`/proc`).
//!
//! Everything here is display-only: the caller (the `status`/`list`
//! commands) embeds the results as OPTIONAL JSON fields and human lines for
//! `running` jobs. Nothing in this module ever signals, kills, marks failed,
//! or mutates a job row, and an unavailable `/proc` degrades to `None`
//! (unknown) rather than an error.

use std::collections::{BTreeMap, BTreeSet, VecDeque};
use std::path::{Path, PathBuf};
use std::time::{Duration, Instant, SystemTime};

/// Traversal budget for [`scan_worktree`]: a scan stops descending (and stops
/// reading further directory entries) once this many entries have been
/// counted or [`WORKTREE_SCAN_TIME_CAP`] has elapsed, so a huge worktree with
/// vendored/dependency trees stays cheap. 4096 entries cover a typical job
/// worktree at a bounded cost.
pub const WORKTREE_SCAN_BUDGET: u32 = 4096;

/// Wall-clock cap for [`scan_worktree`]: a scan is strictly bounded in time
/// as well as in entry count, so a pathologically slow filesystem cannot make
/// a `status` call hang.
pub const WORKTREE_SCAN_TIME_CAP: Duration = Duration::from_millis(200);

/// Directory names skipped by [`scan_worktree`] (any depth): git internals.
pub const EXCLUDED_DIR_GIT: &str = ".git";
/// Directory names skipped by [`scan_worktree`] (any depth): build output.
pub const EXCLUDED_DIR_TARGET: &str = "target";

/// Directory names skipped by [`scan_worktree`] at any depth: VCS internals,
/// build output, and dependency/derived trees whose churn carries no activity
/// signal. Checking entry names against this list keeps the traversal itself
/// bounded on trees whose size is dominated by dependencies.
pub const EXCLUDED_SCAN_DIRS: &[&str] = &[
    EXCLUDED_DIR_GIT,
    EXCLUDED_DIR_TARGET,
    "node_modules",
    ".cache",
    ".venv",
    "__pycache__",
    "dist-newstyle",
    ".gradle",
];

/// Max length (in chars) of the newest child command line reported by
/// [`live_children`].
pub const CMDLINE_TRUNCATE: usize = 80;

#[derive(Debug, Clone, Copy, PartialEq, Eq, Default)]
pub struct WorktreeScan {
    pub newest: Option<SystemTime>,
    pub entries_scanned: u32,
    /// `true` when the traversal budget (entry count or wall-clock cap) was
    /// exhausted before the scan completed; kept from the pre-traversal-budget
    /// API (whose meaning was "entry-count budget reached").
    pub hit_budget: bool,
    /// `true` when the traversal budget (entry count or wall-clock cap) was
    /// exhausted: the scan stopped descending, so `newest` covers only the
    /// part of the tree that was walked and is therefore an approximation.
    pub worktree_newest_approx: bool,
}

fn file_mtime(path: &Path) -> Option<SystemTime> {
    let m = std::fs::metadata(path).ok()?;
    m.modified().ok()
}

/// Newest mtime of files under `root`, bounded to `budget` entries, skipping
/// entries whose names are in [`EXCLUDED_SCAN_DIRS`] at any depth (`.git`,
/// `target`, and the dependency/derived trees listed there; this also keeps
/// the `.git` FILE of a `git worktree` checkout out of the mtime race, as
/// before).
/// Returns `None` when `root` does not exist or is not a directory.
///
/// The budget is a TRAVERSAL budget: the walk is iterative (explicit stack,
/// no recursion) and never follows symlinked directories, and once the
/// budget is exhausted -- either `budget` entries have been counted or
/// [`WORKTREE_SCAN_TIME_CAP`] has elapsed relative to the scan start -- the
/// scan stops descending AND stops reading further directory entries. The
/// returned `newest` mtime therefore covers only the part of the tree that
/// was walked; [`WorktreeScan::worktree_newest_approx`] is `true` in that
/// case so callers can present it as an approximation.
pub fn scan_worktree(root: &Path, budget: u32) -> Option<WorktreeScan> {
    if !root.is_dir() {
        return None;
    }
    let started = Instant::now();
    let mut newest: Option<SystemTime> = None;
    let mut entries: u32 = 0;
    let mut hit_budget = false;
    let mut stack: Vec<PathBuf> = vec![root.to_path_buf()];
    while let Some(dir) = stack.pop() {
        // Strict bound: stop descending (and stop reading any further
        // directory entries) once the entry budget is exhausted or the
        // wall-clock cap has elapsed. Queued directories are intentionally
        // left unvisited: the scan must stay cheap no matter what is queued.
        if entries >= budget || started.elapsed() >= WORKTREE_SCAN_TIME_CAP {
            hit_budget = true;
            break;
        }
        let Ok(rd) = std::fs::read_dir(&dir) else {
            continue;
        };
        for entry in rd.flatten() {
            // The budget is a TRAVERSAL budget: once exhausted we stop reading
            // the rest of this directory's entries too (a `read_dir` is
            // materialised lazily, so this `break` is what actually stops the
            // reads, not just the descent).
            if entries >= budget || started.elapsed() >= WORKTREE_SCAN_TIME_CAP {
                hit_budget = true;
                break;
            }
            let name = entry.file_name();
            let name = name.to_string_lossy();
            if EXCLUDED_SCAN_DIRS.contains(&name.as_ref()) {
                continue;
            }
            let path = entry.path();
            if path.is_dir() {
                // Do not follow symlinked directories (a symlink loop in a
                // worktree must not hang or explode the scan).
                if !path.is_symlink() {
                    stack.push(path);
                }
                continue;
            }
            // Only regular files count toward the entry budget: directories
            // are traversal containers, not content that signals activity.
            if !hit_budget {
                entries = entries.saturating_add(1);
                if entries >= budget {
                    hit_budget = true;
                }
            }
            if let Some(m) = file_mtime(&path) {
                newest = Some(match newest {
                    Some(n) if n >= m => n,
                    _ => m,
                });
            }
        }
    }
    Some(WorktreeScan {
        newest,
        entries_scanned: entries,
        hit_budget,
        worktree_newest_approx: hit_budget,
    })
}

/// Newest mtime of a single file (`None` when it is missing/unreadable).
pub fn log_mtime(path: &Path) -> Option<SystemTime> {
    file_mtime(path)
}

/// Parse one `/proc/<pid>/stat` line into `(pid, ppid, state, start_ticks)`.
/// The comm field is parenthesized and may contain spaces/parens, so the
/// fields after it start after the LAST `)` (same approach the crate already
/// uses in `job::get_process_start_time`).
pub fn parse_proc_stat(line: &str) -> Option<(u32, u32, char, u64)> {
    let open = line.find('(')?;
    let close = line.rfind(')')?;
    if close <= open + 1 {
        return None;
    }
    let before = line.get(..open)?;
    let pid: u32 = before.trim().parse().ok()?;
    let rest = line.get(close + 1..)?.trim_start();
    let mut f = rest.split_whitespace();
    let state = f.next()?.chars().next()?;
    let ppid: u32 = f.next()?.parse().ok()?;
    // Fields after the state: ppid(4) pgrp(5) session(6) tty_nr(7) tpgid(8)
    // flags(9) minflt(10) cminflt(11) majflt(12) cmajflt(13) utime(14)
    // stime(15) cutime(16) cstime(17) priority(18) nice(19) num_threads(20)
    // itrealvalue(21) starttime(22).
    for _ in 0..17 {
        f.next()?;
    }
    let start_ticks: u64 = f.next()?.parse().ok()?;
    Some((pid, ppid, state, start_ticks))
}

/// Build a `pid -> (ppid, state, start ticks)` map from a `/proc`-like root
/// (the parent dir holding numeric `<pid>/stat` files). Returns `None` when
/// the root cannot be read (e.g. no `/proc` on the platform).
pub fn proc_snapshot_in(proc_root: &Path) -> Option<BTreeMap<u32, (u32, char, u64)>> {
    let read = std::fs::read_dir(proc_root).ok()?;
    let mut map = BTreeMap::new();
    for entry in read.flatten() {
        let name = entry.file_name();
        let name = name.to_string_lossy();
        let pid: u32 = match name.parse() {
            Ok(p) => p,
            Err(_) => continue,
        };
        let Ok(content) = std::fs::read_to_string(entry.path().join("stat")) else {
            continue;
        };
        if let Some((_, ppid, state, ticks)) = parse_proc_stat(&content) {
            map.insert(pid, (ppid, state, ticks));
        }
    }
    Some(map)
}

/// Truncate a command line (bytes read from `/proc/<pid>/cmdline`, NUL-
/// separated) to at most `CMDLINE_TRUNCATE` chars.
pub fn truncate_cmdline(raw: &str, max_chars: usize) -> String {
    let mut s: String = raw.chars().take(max_chars).collect();
    if raw.chars().count() > max_chars {
        s.push('…');
    }
    s
}

/// Read `/proc/<pid>/cmdline` as a list of NUL-separated arguments.
fn read_cmdline_args(proc_root: &Path, pid: u32) -> Option<Vec<String>> {
    let raw = std::fs::read(proc_root.join(pid.to_string()).join("cmdline")).ok()?;
    Some(
        raw.split(|b| *b == 0)
            .filter(|s| !s.is_empty())
            .map(|s| String::from_utf8_lossy(s).into_owned())
            .collect(),
    )
}

fn cmd_basename(s: &str) -> &str {
    s.rsplit('/').next().unwrap_or(s)
}

/// Returns `true` if `args` is a `sandbox-exec` wrapper invocation
/// (`<exe> sandbox-exec --policy ... -- <engine> ...`).
fn is_sandbox_exec_invocation(args: &[String]) -> bool {
    let Some(pos) = args.iter().position(|a| a == "sandbox-exec") else {
        return false;
    };
    pos <= 1
}

/// Returns `true` if `args` is a known sandbox/launcher wrapper layer between
/// `sandbox-exec` and the engine process (e.g. `bwrap`, `unshare`, `nsenter`).
fn is_wrapper_process(args: &[String]) -> bool {
    let Some(first) = args.first() else {
        return false;
    };
    let base = cmd_basename(first);
    if matches!(base, "bwrap" | "unshare" | "nsenter") {
        return true;
    }
    is_sandbox_exec_invocation(args)
}

/// Resolves the engine PID from `job_pid`.
///
/// When `job_pid` is a `sandbox-exec` wrapper, walks down through any wrapper
/// layers to find the engine process itself (including interpreter launchers
/// that keep the engine's PID, e.g. `node /path/to/engine`). Returns `None` if
/// `sandbox-exec` has not yet spawned the engine.
///
/// When `job_pid` is not a `sandbox-exec` wrapper, `job_pid` itself is the
/// engine.
fn resolve_engine_pid(
    job_pid: u32,
    proc_root: &Path,
    children_of: &BTreeMap<u32, Vec<u32>>,
) -> Option<u32> {
    let Some(root_args) = read_cmdline_args(proc_root, job_pid) else {
        return Some(job_pid);
    };
    if !is_sandbox_exec_invocation(&root_args) {
        return Some(job_pid);
    }

    let mut queue = VecDeque::new();
    let mut seen = BTreeSet::new();
    for &c in children_of.get(&job_pid).into_iter().flatten() {
        if seen.insert(c) {
            queue.push_back(c);
        }
    }
    while let Some(pid) = queue.pop_front() {
        let args = read_cmdline_args(proc_root, pid).unwrap_or_default();
        if is_wrapper_process(&args) {
            for &c in children_of.get(&pid).into_iter().flatten() {
                if seen.insert(c) {
                    queue.push_back(c);
                }
            }
            continue;
        }
        return Some(pid);
    }
    None
}

/// Returns `true` if `args` is a long-lived MCP server process (either the
/// injected `mcp-a2a` server or one of `mcp_cmds` from the engine's MCP
/// configuration, including shell-wrapped invocations like `sh -c "<cmd> ..."`).
fn is_mcp_server_process(args: &[String], mcp_cmds: &[Vec<String>]) -> bool {
    if args.is_empty() {
        return false;
    }
    // Injected harness A2A MCP server: `<exe> mcp-a2a ...`
    if args.get(1).map(|s| s.as_str()) == Some("mcp-a2a") {
        return true;
    }
    let matches_cmd = |cmd_args: &[String], candidate: &[String]| -> bool {
        let Some(first) = candidate.first() else {
            return false;
        };
        let Some(actual_first) = cmd_args.first() else {
            return false;
        };
        if cmd_basename(actual_first) != cmd_basename(first) {
            return false;
        }
        candidate[1..]
            .iter()
            .zip(cmd_args[1..].iter())
            .all(|(a, b)| a == b)
            && cmd_args.len() >= candidate.len()
    };
    for mcp in mcp_cmds {
        if matches_cmd(args, mcp) {
            return true;
        }
        // Shell-wrapped MCP server: `sh -c "<cmd> ..."` or `bash -c "<cmd> ..."`
        let base = cmd_basename(&args[0]);
        if matches!(base, "sh" | "bash" | "dash") && args.get(1).map(|s| s.as_str()) == Some("-c") {
            if let Some(script) = args.get(2) {
                let parts: Vec<String> = script.split_whitespace().map(str::to_string).collect();
                if matches_cmd(&parts, mcp) {
                    return true;
                }
            }
        }
    }
    false
}

/// Context for locating the job's MCP server configuration.
#[derive(Debug, Clone, Default)]
pub struct McpLookupContext<'a> {
    /// The job's `HOME` directory (see `run_home::job_home`), not the worker's `HOME`.
    pub job_home: Option<&'a Path>,
    /// The job's worktree directory (for project-local `.mcp.json` / `opencode.json`).
    pub worktree_path: Option<&'a Path>,
}

fn push_mcp_servers_from_json(val: &serde_json::Value, cmds: &mut Vec<Vec<String>>) {
    if let Some(servers) = val.get("mcpServers").and_then(|v| v.as_object()) {
        for srv in servers.values() {
            if let Some(cmd) = srv.get("command").and_then(|v| v.as_str()) {
                let mut entry = vec![cmd.to_string()];
                if let Some(args) = srv.get("args").and_then(|v| v.as_array()) {
                    for a in args {
                        if let Some(s) = a.as_str() {
                            entry.push(s.to_string());
                        }
                    }
                }
                cmds.push(entry);
            }
        }
    }
}

/// Larger files are no engine configuration.
const MAX_CONFIG_BYTES: u64 = 4 * 1024 * 1024;

/// A configuration file in a place the job can write.
fn read_json_beneath(root: &Path, rel: &str) -> Option<serde_json::Value> {
    let content = crate::core::run_home::read_beneath(root, Path::new(rel), MAX_CONFIG_BYTES)?;
    serde_json::from_slice(&content).ok()
}

fn push_opencode_mcp(val: &serde_json::Value, cmds: &mut Vec<Vec<String>>) {
    if let Some(mcp) = val.get("mcp").and_then(|v| v.as_object()) {
        for srv in mcp.values() {
            if let Some(arr) = srv.get("command").and_then(|v| v.as_array()) {
                let entry: Vec<String> = arr
                    .iter()
                    .filter_map(|v| v.as_str().map(str::to_string))
                    .collect();
                if !entry.is_empty() {
                    cmds.push(entry);
                }
            }
        }
    }
}

/// Extracts stdio MCP server commands from the job's engine configuration:
/// - claude: `--mcp-config <json|path>` on `engine_args`, `<job_home>/.claude.json`, `<worktree>/.mcp.json`
/// - antigravity: `<job_home>/.gemini/config/mcp_config.json`
/// - opencode: `OPENCODE_CONFIG` or `<job_home>/.config/opencode/opencode.json` (and `<worktree>/opencode.json`)
fn collect_configured_mcp_commands(
    ctx: &McpLookupContext<'_>,
    engine_args: &[String],
) -> Vec<Vec<String>> {
    let mut cmds = Vec::new();
    let home = ctx
        .job_home
        .map(std::path::Path::to_path_buf)
        .or_else(|| std::env::var_os("HOME").map(std::path::PathBuf::from));

    // 1. Claude `--mcp-config` on engine command line (inline JSON or file path).
    let mut i = 0;
    while i < engine_args.len() {
        let arg = &engine_args[i];
        let val_opt = if let Some(rest) = arg.strip_prefix("--mcp-config=") {
            Some(rest)
        } else if arg == "--mcp-config" {
            i += 1;
            engine_args.get(i).map(|s| s.as_str())
        } else {
            None
        };
        if let Some(v) = val_opt {
            if v.trim_start().starts_with('{') {
                if let Ok(val) = serde_json::from_str::<serde_json::Value>(v) {
                    push_mcp_servers_from_json(&val, &mut cmds);
                }
            } else if let Some(val) = Path::new(v)
                .parent()
                .zip(Path::new(v).file_name().and_then(|name| name.to_str()))
                .and_then(|(dir, name)| read_json_beneath(dir, name))
            {
                push_mcp_servers_from_json(&val, &mut cmds);
            }
        }
        i += 1;
    }

    // The user configuration of Claude Code and Antigravity, and the project
    // configuration of Claude Code.
    for (root, rel) in [
        (home.as_deref(), ".claude.json"),
        (home.as_deref(), ".gemini/config/mcp_config.json"),
        (ctx.worktree_path, ".mcp.json"),
    ] {
        if let Some(val) = root.and_then(|root| read_json_beneath(root, rel)) {
            push_mcp_servers_from_json(&val, &mut cmds);
        }
    }

    // OpenCode: the configuration of the agent or of the user, and the one of
    // the project.
    let user = match std::env::var_os("OPENCODE_CONFIG") {
        Some(path) => std::fs::read(path)
            .ok()
            .and_then(|raw| serde_json::from_slice(&raw).ok()),
        None => home
            .as_deref()
            .and_then(|h| read_json_beneath(h, ".config/opencode/opencode.json")),
    };
    let project = ctx
        .worktree_path
        .and_then(|wt| read_json_beneath(wt, "opencode.json"));
    for val in [user, project].into_iter().flatten() {
        push_opencode_mcp(&val, &mut cmds);
    }
    cmds
}

/// Live (non-zombie) busy-child descendants of `job_pid`, found through a
/// `/proc`-like root: `(count, newest child's command line)`. "Newest" is the
/// descendant with the largest start time (start ticks from its `stat`).
///
/// Excludes the `sandbox-exec` wrapper chain, the engine process itself, and
/// long-lived MCP server processes (injected `mcp-a2a` and configured stdio
/// servers in `mcp_cmds`) along with their descendants.
///
/// Returns `None` when the `/proc` root is unavailable; an unknown or already
/// gone `job_pid` yields `Some((0, None))`.
pub fn live_children_in_with_mcp(
    job_pid: u32,
    proc_root: &Path,
    mcp_cmds: &[Vec<String>],
) -> Option<(u32, Option<String>)> {
    live_children_in_impl(job_pid, proc_root, mcp_cmds, None)
}

pub fn live_children_in_with_context(
    job_pid: u32,
    proc_root: &Path,
    ctx: &McpLookupContext<'_>,
) -> Option<(u32, Option<String>)> {
    live_children_in_impl(job_pid, proc_root, &[], Some(ctx))
}

fn live_children_in_impl(
    job_pid: u32,
    proc_root: &Path,
    extra_mcp_cmds: &[Vec<String>],
    ctx: Option<&McpLookupContext<'_>>,
) -> Option<(u32, Option<String>)> {
    let snap = proc_snapshot_in(proc_root)?;
    let mut children_of: BTreeMap<u32, Vec<u32>> = BTreeMap::new();
    for (&pid, &(ppid, _, _)) in &snap {
        children_of.entry(ppid).or_default().push(pid);
    }
    let Some(engine_pid) = resolve_engine_pid(job_pid, proc_root, &children_of) else {
        return Some((0, None));
    };
    let mut all_mcp_cmds = extra_mcp_cmds.to_vec();
    if let Some(c) = ctx {
        let engine_args = read_cmdline_args(proc_root, engine_pid).unwrap_or_default();
        all_mcp_cmds.extend(collect_configured_mcp_commands(c, &engine_args));
    }
    let mcp_cmds = &all_mcp_cmds;
    let mut queue = VecDeque::new();
    let mut seen = BTreeSet::new();
    for &c in children_of.get(&engine_pid).into_iter().flatten() {
        if seen.insert(c) {
            queue.push_back(c);
        }
    }
    let mut count: u32 = 0;
    let mut newest: Option<(u64, u32)> = None;
    while let Some(pid) = queue.pop_front() {
        let entry = &snap[&pid];
        let args = read_cmdline_args(proc_root, pid).unwrap_or_default();
        if is_mcp_server_process(&args, mcp_cmds) {
            // Skip the MCP server and its entire subtree.
            continue;
        }
        if entry.1 != 'Z' {
            count = count.saturating_add(1);
            if newest.is_none_or(|(t, _)| entry.2 > t) {
                newest = Some((entry.2, pid));
            }
        }
        for &c in children_of.get(&pid).into_iter().flatten() {
            if seen.insert(c) {
                queue.push_back(c);
            }
        }
    }
    let cmdline = newest.and_then(|(_, pid)| {
        let text = read_cmdline_args(proc_root, pid)?;
        Some(truncate_cmdline(&text.join(" "), CMDLINE_TRUNCATE))
    });
    Some((count, cmdline))
}

/// Live (non-zombie) busy-child descendants of `job_pid`, found through a
/// `/proc`-like root: `(count, newest child's command line)`.
pub fn live_children_in(job_pid: u32, proc_root: &Path) -> Option<(u32, Option<String>)> {
    live_children_in_with_mcp(job_pid, proc_root, &[])
}

/// Live descendants from the real `/proc` (degrades to `None` off-Linux).
#[cfg(unix)]
pub fn live_children_with_context(
    job_pid: u32,
    ctx: &McpLookupContext<'_>,
) -> Option<(u32, Option<String>)> {
    live_children_in_with_context(job_pid, Path::new("/proc"), ctx)
}

#[cfg(not(unix))]
pub fn live_children_with_context(
    _job_pid: u32,
    _ctx: &McpLookupContext<'_>,
) -> Option<(u32, Option<String>)> {
    None
}

/// Live descendants from the real `/proc` (degrades to `None` off-Linux).
#[cfg(unix)]
pub fn live_children(job_pid: u32) -> Option<(u32, Option<String>)> {
    live_children_with_context(job_pid, &McpLookupContext::default())
}

#[cfg(not(unix))]
pub fn live_children(_job_pid: u32) -> Option<(u32, Option<String>)> {
    None
}

/// Live-descendant count from the real `/proc`, `None` when unavailable.
pub fn live_children_in_proc_with_context(job_pid: u32, ctx: &McpLookupContext<'_>) -> Option<u32> {
    live_children_with_context(job_pid, ctx).map(|(count, _)| count)
}

/// Live-descendant count from the real `/proc`, `None` when unavailable.
/// Convenience wrapper (drops the newest-command-line detail) used when the
/// caller only needs the busy-child evidence.
pub fn live_children_in_proc(job_pid: u32) -> Option<u32> {
    live_children(job_pid).map(|(count, _)| count)
}

#[derive(Debug, Clone)]
pub struct Activity {
    pub last_activity: Option<SystemTime>,
    /// `"log"` | `"worktree"` | `"job start"` (the job's `created_at` is used
    /// when neither the log nor any worktree file has an mtime), or `None`
    /// when no anchor exists at all.
    pub last_activity_source: Option<&'static str>,
    pub worktree_entries_scanned: u32,
    pub worktree_hit_budget: bool,
    /// `true` when `last_activity_source` is `"worktree"` and the scan was
    /// cut short by the traversal budget: `last_activity` is then the newest
    /// mtime found SO FAR, flagged approximate.
    pub worktree_newest_approx: bool,
    pub child_count: Option<u32>,
    pub newest_child_cmdline: Option<String>,
}

/// Combine the job log mtime and the bounded worktree scan into a single
/// "last activity" signal plus the live-child summary. `fallback_start` is
/// the job's `created_at`, used only when neither source produced an mtime.
/// Never fails: every missing piece degrades to `None`.
pub fn collect_activity_with_home(
    log_path: &Path,
    worktree_path: &Path,
    job_pid: Option<u32>,
    fallback_start: SystemTime,
    job_home: Option<&Path>,
) -> Activity {
    let log_m = log_mtime(log_path);
    let worktree = scan_worktree(worktree_path, WORKTREE_SCAN_BUDGET);
    let ctx = McpLookupContext {
        job_home,
        worktree_path: Some(worktree_path),
    };
    let children = job_pid.and_then(|pid| live_children_with_context(pid, &ctx));

    let (last, source) = match (log_m, worktree.as_ref().and_then(|w| w.newest)) {
        (Some(l), Some(w)) => {
            if w > l {
                (Some(w), Some("worktree"))
            } else {
                (Some(l), Some("log"))
            }
        }
        (Some(l), None) => (Some(l), Some("log")),
        (None, Some(w)) => (Some(w), Some("worktree")),
        (None, None) => (Some(fallback_start), Some("job start")),
    };

    Activity {
        last_activity: last,
        last_activity_source: source,
        worktree_entries_scanned: worktree.as_ref().map_or(0, |w| w.entries_scanned),
        worktree_hit_budget: worktree.as_ref().is_some_and(|w| w.hit_budget),
        worktree_newest_approx: source == Some("worktree")
            && worktree.as_ref().is_some_and(|w| w.worktree_newest_approx),
        child_count: children.as_ref().map(|(c, _)| *c),
        newest_child_cmdline: children.as_ref().and_then(|(_, cmd)| cmd.clone()),
    }
}

pub fn collect_activity(
    log_path: &Path,
    worktree_path: &Path,
    job_pid: Option<u32>,
    fallback_start: SystemTime,
) -> Activity {
    collect_activity_with_home(log_path, worktree_path, job_pid, fallback_start, None)
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct StallAssessment {
    pub idle_secs: u64,
    pub possibly_stalled: bool,
}

/// Pure stall decision (injectable clock + threshold): the job looks stalled
/// when its last activity is at least `threshold` old AND it has NO live
/// child process. `child_count == None` means `/proc` was unavailable
/// (unknown), which is treated conservatively as "not stalled"; `false` is
/// therefore only informational and never mutates job state.
pub fn assess_stall(
    last_activity: Option<SystemTime>,
    fallback_start: SystemTime,
    child_count: Option<u32>,
    now: SystemTime,
    threshold: Duration,
) -> StallAssessment {
    let anchor = last_activity.unwrap_or(fallback_start);
    let idle = now.duration_since(anchor).unwrap_or(Duration::ZERO);
    let idle_secs = idle.as_secs();
    let possibly_stalled = idle >= threshold && child_count == Some(0);
    StallAssessment {
        idle_secs,
        possibly_stalled,
    }
}

/// RFC3339-seconds (`...Z`) wall-clock rendering of a `SystemTime`.
pub fn system_time_to_rfc3339(t: SystemTime) -> Option<String> {
    let secs = t.duration_since(std::time::UNIX_EPOCH).ok()?.as_secs() as i64;
    let dt = chrono::DateTime::from_timestamp(secs, 0)?;
    Some(dt.to_rfc3339_opts(chrono::SecondsFormat::Secs, true))
}

#[cfg(test)]
mod tests {
    use super::*;

    /// Set a file's mtime (Linux, the platform this crate targets).
    fn set_mtime(path: &Path, secs: i64) {
        std::fs::write(path, b"x").unwrap();
        use std::os::unix::ffi::OsStrExt;
        let c: &[u8] = path.as_os_str().as_bytes();
        let c = std::ffi::CString::new(c).unwrap();
        let times = [libc::timespec {
            tv_sec: secs,
            tv_nsec: 0,
        }; 2];
        // utimensat (not `utimes`, which takes `timeval`) takes a `timespec`
        // pair and resolves the path against the current working directory.
        // SAFETY: raw FFI; `c` is a valid NUL-terminated path, `times` a
        // 2-element array valid for the duration of the call, and the path
        // exists (created by the `touch`/`set_mtime` caller above).
        let r = unsafe { libc::utimensat(libc::AT_FDCWD, c.as_ptr(), times.as_ptr(), 0) };
        assert_eq!(r, 0, "utimensat failed for {}", path.display());
    }

    fn touch(path: &Path, secs: i64) {
        if let Some(parent) = path.parent() {
            std::fs::create_dir_all(parent).unwrap();
        }
        set_mtime(path, secs);
    }

    #[test]
    fn scan_prefers_newest_file_across_subdirs() {
        let t = tempfile::tempdir().unwrap();
        touch(&t.path().join("a.txt"), 100);
        touch(&t.path().join("sub/old.txt"), 50);
        touch(&t.path().join("sub2/deep/new.txt"), 200);
        let scan = scan_worktree(t.path(), WORKTREE_SCAN_BUDGET).unwrap();
        assert_eq!(
            scan.newest,
            Some(std::time::UNIX_EPOCH + Duration::from_secs(200))
        );
        assert!(!scan.hit_budget);
        assert!(!scan.worktree_newest_approx);
        assert_eq!(scan.entries_scanned, 3);
    }

    #[test]
    fn scan_skips_git_and_target_dirs() {
        let t = tempfile::tempdir().unwrap();
        touch(&t.path().join("gitfile"), 100);
        // A bare repo's `.git` is a directory full of files; a worktree's is
        // a file. Both must be skipped so they never win the "newest" race.
        touch(&t.path().join(".git/HEAD"), 5000);
        touch(&t.path().join(".git/config"), 5000);
        touch(&t.path().join("target/release/bin"), 6000);
        touch(&t.path().join("target/deep/x/y"), 6000);
        // Dependency/derived trees: every excluded name at a few depths must
        // be pruned from the traversal, so their (newer) mtimes never win.
        touch(&t.path().join("node_modules/pkg/index.js"), 9000);
        touch(&t.path().join("src/node_modules/deep/more/a.js"), 9000);
        touch(&t.path().join(".venv/bin/python"), 9000);
        touch(&t.path().join("app/__pycache__/mod.cpython-312.pyc"), 9000);
        touch(&t.path().join("cache/.cache/pytest/v/cache"), 9000);
        touch(&t.path().join("dist-newstyle/build/x/lib"), 9000);
        touch(&t.path().join("build/.gradle/7/files.bin"), 9000);
        touch(&t.path().join("src/main.rs"), 300);
        let scan = scan_worktree(t.path(), WORKTREE_SCAN_BUDGET).unwrap();
        assert_eq!(
            scan.newest,
            Some(std::time::UNIX_EPOCH + Duration::from_secs(300)),
            "newest must not come from .git/, target/ or any other excluded dir"
        );
        assert!(!scan.hit_budget);
        assert!(!scan.worktree_newest_approx);
    }

    #[test]
    fn scan_stops_traversal_at_budget_and_marks_newest_approximate() {
        let t = tempfile::tempdir().unwrap();
        // More entries than a small budget. `read_dir` order is
        // OS-dependent, so with a traversal budget the first files seen are
        // an unknown subset -- the newest mtime is only approximate.
        for i in 0..50 {
            touch(&t.path().join(format!("f{i:02}.txt")), 1000 + i as i64);
        }
        let budget = 10;
        let scan = scan_worktree(t.path(), budget).unwrap();
        assert!(scan.hit_budget, "the entry budget must be reported as hit");
        assert!(
            scan.worktree_newest_approx,
            "a budget-stopped scan must flag its newest mtime as approximate"
        );
        assert_eq!(
            scan.entries_scanned, budget,
            "the scan counts exactly `budget` entries and then stops reading"
        );
        let secs = scan
            .newest
            .and_then(|m| m.duration_since(std::time::UNIX_EPOCH).ok())
            .map(|d| d.as_secs())
            .expect("some of the first files must have been mtime-checked");
        assert!(
            (1000..1050).contains(&secs),
            "newest is the mtime of one of the walked files, got {secs}"
        );
    }

    #[test]
    fn scan_budget_exhausted_is_approximate_and_does_not_hang() {
        let t = tempfile::tempdir().unwrap();
        // Deep tree with many more entries than the budget: the scan must
        // stop promptly (traversal budget), flag the result approximate, and
        // still report the newest mtime found so far.
        for i in 0..40 {
            touch(&t.path().join(format!("d{i}/deep/f.txt")), 2000 + i as i64);
        }
        let started = std::time::Instant::now();
        let scan = scan_worktree(t.path(), 5).unwrap();
        // Loose bound: on any plausible filesystem a 5-entry scan of a small
        // temp tree completes in milliseconds; 2 s only rules out a hang
        // (e.g. unbounded descent on a huge or symlink-loop-prone tree).
        assert!(
            started.elapsed() < Duration::from_secs(2),
            "an exhausted budget must not make the scan hang"
        );
        assert!(scan.hit_budget);
        assert!(scan.worktree_newest_approx);
        assert_eq!(scan.entries_scanned, 5, "stopping is strict at the budget");
        assert!(
            scan.newest.is_some(),
            "the newest mtime found so far must be reported as approximate, not None"
        );
    }

    #[test]
    fn scan_missing_or_non_dir_root_is_none() {
        let t = tempfile::tempdir().unwrap();
        assert!(scan_worktree(&t.path().join("nope"), WORKTREE_SCAN_BUDGET).is_none());
        let f = t.path().join("file");
        std::fs::write(&f, b"x").unwrap();
        assert!(scan_worktree(&f, WORKTREE_SCAN_BUDGET).is_none());
    }

    #[test]
    fn collect_activity_prefers_newer_of_log_and_worktree() {
        let t = tempfile::tempdir().unwrap();
        let log = t.path().join("job.log");
        touch(&log, 100);
        touch(&t.path().join("wt/file.rs"), 300);
        let anchor = std::time::UNIX_EPOCH + Duration::from_secs(1);
        let act = collect_activity(&log, &t.path().join("wt"), None, anchor);
        assert_eq!(
            act.last_activity,
            Some(std::time::UNIX_EPOCH + Duration::from_secs(300))
        );
        assert_eq!(act.last_activity_source, Some("worktree"));
        assert!(
            !act.worktree_newest_approx,
            "a scan under budget is not approximate"
        );

        touch(&log, 400);
        let act = collect_activity(&log, &t.path().join("wt"), None, anchor);
        assert_eq!(
            act.last_activity,
            Some(std::time::UNIX_EPOCH + Duration::from_secs(400))
        );
        assert_eq!(act.last_activity_source, Some("log"));
    }

    #[test]
    fn collect_activity_missing_worktree_still_reports_log() {
        let t = tempfile::tempdir().unwrap();
        let log = t.path().join("job.log");
        touch(&log, 100);
        let anchor = std::time::UNIX_EPOCH + Duration::from_secs(1);
        let act = collect_activity(&log, &t.path().join("missing-wt"), None, anchor);
        assert_eq!(
            act.last_activity,
            Some(std::time::UNIX_EPOCH + Duration::from_secs(100))
        );
        assert_eq!(act.last_activity_source, Some("log"));
        assert_eq!(act.worktree_entries_scanned, 0);
        assert!(!act.worktree_hit_budget);
        assert_eq!(act.child_count, None);
    }

    #[test]
    fn collect_activity_no_sources_falls_back_to_job_start() {
        let t = tempfile::tempdir().unwrap();
        let anchor = std::time::UNIX_EPOCH + Duration::from_secs(42);
        let act = collect_activity(
            &t.path().join("absent.log"),
            &t.path().join("absent-wt"),
            None,
            anchor,
        );
        assert_eq!(act.last_activity, Some(anchor));
        assert_eq!(act.last_activity_source, Some("job start"));
    }

    #[test]
    fn live_children_counts_live_descendants_and_nearest_cmdline() {
        // `sh` spawns `sleep`; after sh exits, sleep is reparented upward --
        // so run the check while sh is still alive: sh is the child, sleep is
        // the grandchild.
        let mut child = std::process::Command::new("sh")
            .arg("-c")
            .arg("sleep 30")
            .spawn()
            .unwrap();
        let pid = child.id();
        // Poll (up to ~5 s in 25 ms steps) until sh has actually forked its
        // `sleep` child: a fixed short sleep is race-prone on a loaded box,
        // and the whole point of the test is to count live descendants.
        let deadline = std::time::Instant::now() + std::time::Duration::from_secs(5);
        loop {
            if let Some((count, _)) = live_children(pid) {
                if count >= 1 {
                    break;
                }
            }
            assert!(
                std::time::Instant::now() < deadline,
                "`sh -c 'sleep 30'` did not show a live descendant within 5 s"
            );
            std::thread::sleep(std::time::Duration::from_millis(25));
        }
        let (count, cmdline) = live_children(pid).expect("/proc unavailable in test env");
        assert!(
            count >= 1,
            "expected at least one live descendant, got {count}"
        );
        assert!(
            cmdline.as_deref().is_none_or(|c| c.contains("sleep")),
            "newest descendant cmdline should be the sleep, got {cmdline:?}"
        );
        // Clean up: kill the child, then reap what we own (its `sleep`
        // grandchild is reaped by the test process once `sh` dies).
        // SAFETY: pid is our own child's pid.
        let _ = unsafe { libc::kill(pid as i32, libc::SIGKILL) };
        let _ = child.wait();
    }

    #[test]
    fn live_children_unknown_pid_is_zero() {
        // A pid that does not exist yields an empty descendant set, not an
        // error (None is reserved for "no /proc at all").
        let (count, cmdline) = live_children_in(999_999_999, Path::new("/proc"))
            .expect("/proc unavailable in test env");
        assert_eq!(count, 0);
        assert_eq!(cmdline, None);
    }

    #[test]
    fn live_children_synthetic_proc_root() {
        let t = tempfile::tempdir().unwrap();
        // Process tree: 100 (job) -> 101 -> 102 (live), 101 has zombie child 103.
        // Also an unrelated process 200 (not a descendant).
        let mk = |pid: u32, ppid: u32, state: char, ticks: u64, cmdline: &[u8]| {
            let d = t.path().join(pid.to_string());
            std::fs::create_dir_all(&d).unwrap();
            std::fs::write(
                d.join("stat"),
                format!("{pid} (comm) {state} {ppid} 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 {ticks}"),
            )
            .unwrap();
            std::fs::write(d.join("cmdline"), cmdline).unwrap();
        };
        mk(100, 1, 'S', 10, b"antigravity\x00-r\x00");
        mk(101, 100, 'S', 20, b"sh\x00-c\x00cmd\x00");
        mk(102, 101, 'R', 30, b"sleep\x0099\x00");
        mk(103, 101, 'Z', 40, b"sleep\x00\x00");
        mk(200, 1, 'S', 5, b"unrelated\x00");

        let (count, cmdline) = live_children_in(100, t.path()).unwrap();
        assert_eq!(
            count, 2,
            "live descendants: sh + sleep (zombie 103 excluded)"
        );
        assert_eq!(
            cmdline.as_deref(),
            Some("sleep 99"),
            "newest is 102 (start ticks 30)"
        );

        let (count, _) = live_children_in(102, t.path()).unwrap();
        assert_eq!(count, 0);

        assert!(live_children_in(100, &t.path().join("nope")).is_none());
    }

    #[test]
    fn parse_proc_stat_handles_parens_in_comm() {
        let line = "42 (a b (c)) S 7 42 42 0 -1 4194304 100 0 0 0 1 2 0 0 20 0 3 0 999 1024 5 18446744073709551615 0 0 0 0 0 0 0 0 0 0 0 0 17 0 0 0 0 0 0";
        let (pid, ppid, state, ticks) = parse_proc_stat(line).unwrap();
        assert_eq!(pid, 42);
        assert_eq!(ppid, 7);
        assert_eq!(state, 'S');
        assert_eq!(ticks, 999);
    }

    #[test]
    fn truncate_cmdline_caps_at_limit() {
        let long = "a".repeat(200);
        let s = truncate_cmdline(&long, 80);
        assert_eq!(s.chars().count(), 81, "80 chars + the ellipsis marker");
        assert!(s.starts_with(&"a".repeat(80)));
        let short = truncate_cmdline("sh -c", 80);
        assert_eq!(short, "sh -c");
    }

    #[test]
    fn assess_stall_matrix() {
        use std::time::UNIX_EPOCH;
        let now = UNIX_EPOCH + Duration::from_secs(10_000);
        let fresh = UNIX_EPOCH + Duration::from_secs(9_900);
        let old = UNIX_EPOCH + Duration::from_secs(1_000);
        let threshold = Duration::from_secs(20 * 60);
        let fallback = UNIX_EPOCH + Duration::from_secs(5_000);

        // Fresh activity: never stalled.
        let a = assess_stall(Some(fresh), fallback, Some(0), now, threshold);
        assert!(!a.possibly_stalled);
        assert_eq!(a.idle_secs, 100);

        // Old activity and NO live children: stalled.
        let a = assess_stall(Some(old), fallback, Some(0), now, threshold);
        assert!(a.possibly_stalled);
        assert_eq!(a.idle_secs, 9_000);

        // Old activity but children running: not stalled.
        let a = assess_stall(Some(old), fallback, Some(3), now, threshold);
        assert!(!a.possibly_stalled);

        // Old activity, /proc unavailable (unknown children): conservatively
        // not stalled.
        let a = assess_stall(Some(old), fallback, None, now, threshold);
        assert!(!a.possibly_stalled);

        // No activity source at all: the job start (fallback) anchors the idle time.
        let a = assess_stall(None, fallback, Some(0), now, threshold);
        // idle = 10_000 - 5_000 = 5_000 >= 1200 and no live children.
        assert!(a.possibly_stalled);
        assert_eq!(a.idle_secs, 5_000);

        // Threshold right at the boundary: idle == threshold is "at least".
        let at_edge = now - threshold;
        let a = assess_stall(Some(at_edge), fallback, Some(0), now, threshold);
        assert!(a.possibly_stalled);
        assert_eq!(a.idle_secs, 1200);
    }

    #[test]
    fn system_time_to_rfc3339_renders_seconds_z() {
        let t = std::time::UNIX_EPOCH + Duration::from_secs(0);
        assert_eq!(
            system_time_to_rfc3339(t),
            Some("1970-01-01T00:00:00Z".to_string())
        );
        let t = std::time::UNIX_EPOCH + Duration::from_secs(1_760_000_000);
        let s = system_time_to_rfc3339(t).unwrap();
        assert!(s.ends_with('Z'));
        assert_eq!(
            s.len(),
            20,
            "rfc3339 with whole seconds: YYYY-MM-DDTHH:MM:SSZ"
        );
    }

    #[test]
    fn busy_child_evidence_propagates_from_proc() {
        use std::time::UNIX_EPOCH;
        // The worker must report busy-child evidence (a positive child count)
        // so the operator can tell an idling-but-working job from a stalled
        // one. Use the real /proc only when a PID is available; otherwise
        // exercise the assessment rule directly (old activity + zero children
        // => stalled; old activity + live children => NOT stalled).
        let now = UNIX_EPOCH + Duration::from_secs(10_000);
        let old = UNIX_EPOCH + Duration::from_secs(1_000);
        let threshold = Duration::from_secs(20 * 60);
        let fallback = UNIX_EPOCH + Duration::from_secs(5_000);

        // Old activity AND no live children => stalled.
        let a = assess_stall(Some(old), fallback, Some(0), now, threshold);
        assert!(a.possibly_stalled);

        // Old activity but a live child => working, NOT stalled. This is the
        // busy-child evidence rule: a descendant process that is consuming
        // CPU/writing output means the job is alive and making progress even
        // though its activity log has not changed.
        let a = assess_stall(Some(old), fallback, Some(1), now, threshold);
        assert!(!a.possibly_stalled);

        // /proc unavailable (children unknown) => conservative, NOT stalled.
        let a = assess_stall(Some(old), fallback, None, now, threshold);
        assert!(!a.possibly_stalled);

        // live_children on an unknown PID yields zero, not None.
        if live_children(999_999_999).is_some() {
            assert_eq!(live_children(999_999_999), Some((0, None)));
        }
    }

    fn write_fake_proc(root: &Path, pid: u32, ppid: u32, state: char, ticks: u64, cmdline: &[u8]) {
        let d = root.join(pid.to_string());
        std::fs::create_dir_all(&d).unwrap();
        std::fs::write(
            d.join("stat"),
            format!("{pid} (comm) {state} {ppid} 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 {ticks}"),
        )
        .unwrap();
        std::fs::write(d.join("cmdline"), cmdline).unwrap();
    }

    #[test]
    fn live_children_wrapper_and_engine_only_is_zero() {
        let t = tempfile::tempdir().unwrap();
        write_fake_proc(
            t.path(),
            100,
            1,
            'S',
            10,
            b"/usr/local/bin/kubeadp-agent\x00sandbox-exec\x00--policy\x00/tmp/p.json\x00--\x00/usr/local/bin/claude\x00-p\x00hi\x00",
        );
        // Engine process (interpreter launcher keeping one PID).
        write_fake_proc(
            t.path(),
            101,
            100,
            'S',
            20,
            b"/usr/bin/node\x00/usr/local/bin/claude\x00-p\x00hi\x00",
        );
        let (count, cmdline) = live_children_in(100, t.path()).unwrap();
        assert_eq!(count, 0);
        assert_eq!(cmdline, None);
    }

    #[test]
    fn live_children_excludes_mcp_servers_and_their_descendants() {
        let t = tempfile::tempdir().unwrap();
        write_fake_proc(
            t.path(),
            100,
            1,
            'S',
            10,
            b"/usr/local/bin/kubeadp-agent\x00sandbox-exec\x00--policy\x00/tmp/p.json\x00--\x00claude\x00",
        );
        write_fake_proc(t.path(), 101, 100, 'S', 20, b"claude\x00");
        // Injected mcp-a2a server.
        write_fake_proc(
            t.path(),
            102,
            101,
            'S',
            30,
            b"/usr/local/bin/kubeadp-agent\x00mcp-a2a\x00",
        );
        // Configured stdio MCP server launched via shell, plus its child.
        write_fake_proc(
            t.path(),
            103,
            101,
            'S',
            40,
            b"/bin/sh\x00-c\x00npx -y @example/mcp-server\x00",
        );
        write_fake_proc(
            t.path(),
            104,
            103,
            'S',
            50,
            b"node\x00/root/.npm/_npx/mcp-server/index.js\x00",
        );
        let mcp_cmds = vec![vec![
            "npx".to_string(),
            "-y".to_string(),
            "@example/mcp-server".to_string(),
        ]];
        let (count, cmdline) = live_children_in_with_mcp(100, t.path(), &mcp_cmds).unwrap();
        assert_eq!(count, 0);
        assert_eq!(cmdline, None);
    }

    #[test]
    fn live_children_counts_shell_command_under_engine() {
        let t = tempfile::tempdir().unwrap();
        write_fake_proc(
            t.path(),
            100,
            1,
            'S',
            10,
            b"/usr/local/bin/kubeadp-agent\x00sandbox-exec\x00--policy\x00/tmp/p.json\x00--\x00claude\x00",
        );
        write_fake_proc(t.path(), 101, 100, 'S', 20, b"claude\x00");
        write_fake_proc(
            t.path(),
            102,
            101,
            'S',
            30,
            b"/usr/local/bin/kubeadp-agent\x00mcp-a2a\x00",
        );
        // Tool shell command + its child under the engine.
        write_fake_proc(t.path(), 105, 101, 'S', 60, b"sh\x00-c\x00cargo test\x00");
        write_fake_proc(t.path(), 106, 105, 'R', 70, b"cargo\x00test\x00");

        let (count, cmdline) = live_children_in(100, t.path()).unwrap();
        assert_eq!(count, 2);
        assert_eq!(cmdline.as_deref(), Some("cargo test"));
    }

    #[test]
    fn live_children_engine_without_wrapper() {
        let t = tempfile::tempdir().unwrap();
        // Recorded PID is the engine itself (no sandbox-exec wrapper).
        write_fake_proc(t.path(), 200, 1, 'S', 10, b"opencode\x00run\x00");
        write_fake_proc(
            t.path(),
            201,
            200,
            'S',
            20,
            b"/usr/local/bin/kubeadp-agent\x00mcp-a2a\x00",
        );
        let (count, _) = live_children_in(200, t.path()).unwrap();
        assert_eq!(count, 0);

        write_fake_proc(t.path(), 202, 200, 'R', 30, b"bash\x00-c\x00sleep 5\x00");
        let (count, cmdline) = live_children_in(200, t.path()).unwrap();
        assert_eq!(count, 1);
        assert_eq!(cmdline.as_deref(), Some("bash -c sleep 5"));
    }

    fn make_fifo(path: &Path) {
        use std::os::unix::ffi::OsStrExt as _;
        let path = std::ffi::CString::new(path.as_os_str().as_bytes()).unwrap();
        // SAFETY: `path` is a NUL-terminated string that outlives the call.
        assert_eq!(unsafe { libc::mkfifo(path.as_ptr(), 0o600) }, 0);
    }

    #[test]
    fn live_children_reads_mcp_from_job_home_worktree_and_claude_flag() {
        let t = tempfile::tempdir().unwrap();
        let proc_root = t.path().join("proc");
        let job_home = t.path().join("sandbox_home");
        let worktree = t.path().join("worktree");
        std::fs::create_dir_all(job_home.join(".gemini/config")).unwrap();
        std::fs::create_dir_all(job_home.join(".config/opencode")).unwrap();
        std::fs::create_dir_all(&worktree).unwrap();

        // <job_home>/.claude.json
        std::fs::write(
            job_home.join(".claude.json"),
            r#"{"mcpServers":{"c1":{"command":"claude-mcp-bin","args":["--stdio"]}}}"#,
        )
        .unwrap();
        // <worktree>/.mcp.json
        std::fs::write(
            worktree.join(".mcp.json"),
            r#"{"mcpServers":{"w1":{"command":"wt-mcp-bin","args":[]}}}"#,
        )
        .unwrap();
        // <job_home>/.gemini/config/mcp_config.json
        std::fs::write(
            job_home.join(".gemini/config/mcp_config.json"),
            r#"{"mcpServers":{"a1":{"command":"antigravity-mcp-bin","args":["serve"]}}}"#,
        )
        .unwrap();
        // <job_home>/.config/opencode/opencode.json
        std::fs::write(
            job_home.join(".config/opencode/opencode.json"),
            r#"{"mcp":{"o1":{"command":["oc-mcp-bin","--port","0"]}}}"#,
        )
        .unwrap();

        write_fake_proc(
            &proc_root,
            100,
            1,
            'S',
            10,
            b"/usr/local/bin/kubeadp-agent\x00sandbox-exec\x00--policy\x00/tmp/p.json\x00--\x00claude\x00",
        );
        // Engine with inline --mcp-config JSON
        write_fake_proc(
            &proc_root,
            101,
            100,
            'S',
            20,
            b"claude\x00--mcp-config\x00{\"mcpServers\":{\"inline\":{\"command\":\"inline-mcp-bin\",\"args\":[]}}}\x00",
        );
        write_fake_proc(
            &proc_root,
            102,
            101,
            'S',
            30,
            b"claude-mcp-bin\x00--stdio\x00",
        );
        write_fake_proc(&proc_root, 103, 101, 'S', 31, b"wt-mcp-bin\x00");
        write_fake_proc(
            &proc_root,
            104,
            101,
            'S',
            32,
            b"antigravity-mcp-bin\x00serve\x00",
        );
        write_fake_proc(
            &proc_root,
            105,
            101,
            'S',
            33,
            b"oc-mcp-bin\x00--port\x000\x00",
        );
        write_fake_proc(&proc_root, 106, 101, 'S', 34, b"inline-mcp-bin\x00");

        let ctx = McpLookupContext {
            job_home: Some(&job_home),
            worktree_path: Some(&worktree),
        };
        let (count, cmdline) = live_children_in_with_context(100, &proc_root, &ctx).unwrap();
        assert_eq!(count, 0);
        assert_eq!(cmdline, None);

        // A file the job replaced by a pipe or a link is passed over; the pipe
        // would block the reader for ever.
        for rel in [".mcp.json", "opencode.json"] {
            let path = worktree.join(rel);
            let _ = std::fs::remove_file(&path);
            make_fifo(&path);
        }
        let (count, _) = live_children_in_with_context(100, &proc_root, &ctx).unwrap();
        assert_eq!(count, 1);
        write_fake_proc(
            &proc_root,
            103,
            101,
            'S',
            31,
            b"claude-mcp-bin\x00--stdio\x00",
        );

        // A real tool process under the engine is still counted.
        write_fake_proc(&proc_root, 107, 101, 'R', 40, b"sh\x00-c\x00ls -la\x00");
        let (count, cmdline) = live_children_in_with_context(100, &proc_root, &ctx).unwrap();
        assert_eq!(count, 1);
        assert_eq!(cmdline.as_deref(), Some("sh -c ls -la"));
    }
}
