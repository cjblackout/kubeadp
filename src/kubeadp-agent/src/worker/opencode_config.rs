//! Self-healing setup of opencode's A2A injection channels (design
//! §7.14, KA-7).
//!
//! opencode has no Claude-format hooks and no plugin "install" CLI: it loads
//! plugins from the `plugin` array of its config file and MCP servers from the
//! `mcp` object of the same file (verified live against opencode 1.19.4, whose
//! config schema has a `plugin: string[]` and an `mcp: {name: {type:"local"|
//! "remote", command, environment, ...}}`). This module therefore materialises
//! both into the per-run opencode home:
//!
//! - `~/.config/opencode/opencode.json`: the harness's A2A wiring, merged
//!   WITHOUT clobbering the operator's own config (every existing key and the
//!   existing `plugin`/`mcp` entries are kept; only missing entries are
//!   inserted), idempotent and atomic.
//!   - `plugin`: an entry for the harness's bundled `a2a` opencode plugin
//!     (`~/.config/opencode/plugin/a2a/`), whose `plugin/index.js` implements
//!     the `hook` channel (see below).
//!   - `mcp.a2a`: a `{type:"local", command:[<exe>,"mcp-a2a"]}` entry pointing
//!     at the harness-owned `mcp-a2a` stdio server, the `tool_result` channel
//!     (exactly like the claude `--mcp-config` and the antigravity `mcp_config.json`).
//! - `~/.config/opencode/plugin/a2a/plugin/index.js`: the harness's opencode
//!   plugin (see the module doc of [`plugin`]).
//!
//! opencode resolves its global config at `$XDG_CONFIG_HOME/opencode` (default
//! `~/.config/opencode`); the module targets that directory through the
//! caller-supplied home. The write is best-effort (an error is logged; the
//! `tool_result` channel still delivers), exactly like the claude/antigravity setup.
//!
//! A RUNNING opencode job gets its `idle_turn` from the finished-resume path
//! (the engine's `idle_turn`); the plugin additionally exposes the `hook`
//! mid-turn channel and the `mcp-a2a` the `tool_result` channel, so opencode
//! reaches the full §7.14 ladder (SPEC §3.4, §3.5).

use std::fs;
use std::path::{Path, PathBuf};

/// The plugin directory under the opencode config root
/// (`<config_dir>/plugin/a2a/`).
pub const PLUGIN_DIR_NAME: &str = "a2a";
/// The plugin subdirectory opencode loads as the plugin module root
/// (a `<root>/plugin/index.js` entry point, like the example plugins).
pub const PLUGIN_ROOT_SUBDIR: &str = "plugin";

/// The opencode config file name (global config, `$XDG_CONFIG_HOME/opencode`).
pub const CONFIG_FILE_NAME: &str = "opencode.json";

/// The plugin name opencode uses in the `plugin` array (a directory path is
/// the ``node'' form opencode resolves; keep the name stable for the merge).
pub const PLUGIN_NAME: &str = "a2a";

/// The config root for an opencode home: `<home>/.config/opencode/` (the
/// default `Global.Path.config`; `$XDG_CONFIG_HOME` overrides it, but the
/// harness runs opencode with a plain `HOME`, so the default applies).
pub fn config_dir_for(home: &Path) -> PathBuf {
    home.join(".config").join("opencode")
}

/// The harness plugin root: `<config_dir>/plugin/a2a/`.
pub fn plugin_dir_for(home: &Path) -> PathBuf {
    config_dir_for(home).join("plugin").join(PLUGIN_DIR_NAME)
}

/// The plugin module root opencode loads: `<plugin_dir>/plugin/`.
pub fn plugin_root_for(home: &Path) -> PathBuf {
    plugin_dir_for(home).join(PLUGIN_ROOT_SUBDIR)
}

/// The config file path: `<config_dir>/opencode.json`.
pub fn config_file_for(home: &Path) -> PathBuf {
    config_dir_for(home).join(CONFIG_FILE_NAME)
}

/// Whether the run-enabled `a2a` MCP server entry is on
/// (`AGENT_RUN_A2A_MCP_ENABLED`, the single run-agnostic host default shared
/// by every engine). Stays true when unset, mirroring the claude job driver
/// which always passes `--mcp-config`.
pub fn a2a_mcp_enabled() -> bool {
    match std::env::var("AGENT_RUN_A2A_MCP_ENABLED") {
        Ok(v) => !matches!(
            v.trim().to_ascii_lowercase().as_str(),
            "0" | "false" | "no" | "off"
        ),
        Err(_) => true,
    }
}

/// The `mcp.a2a` server entry command: the current executable with the
/// `mcp-a2a` subcommand (the harness-owned stdio MCP server, the
/// `tool_result` channel). `current_exe()` is the launcher in production,
/// exactly like [`crate::sandbox::find_launcher_exe`].
pub fn a2a_mcp_command() -> Vec<String> {
    let exe = crate::sandbox::find_launcher_exe();
    vec![exe.to_string_lossy().into_owned(), "mcp-a2a".to_string()]
}

/// The default `plugin` entry pattern (the node form opencode resolves as a
/// directory with a `plugin/index.js` entry point).
pub fn plugin_entry(home: &Path) -> String {
    plugin_root_for(home).to_string_lossy().into_owned()
}

/// The `plugin/index.js` entry point of the harness's opencode A2A plugin.
///
/// opencode 2.x loads a plugin as a default export with an `id` and a `setup`
/// function (the 1.x function-with-hooks form is refused with "Plugin must
/// export a default definition"). `setup` registers the `context` session
/// hook, which runs before every model request of a session and records the
/// real user text of a new turn (`turn-start` memory hook), and the
/// `experimental.idle` hook, which saves the final assistant answer of the
/// turn (`turn-end`).
///
/// A2A message delivery is NOT done by this plugin: for opencode, A2A messages
/// are stored in the engine's own conversation as synthetic messages over the
/// `serve` API by the escalation ladder (the plugin's runs carry
/// `KUBEADP_A2A_SYNTHETIC`, so the `a2a-hook transform` channel is bypassed),
/// and the harness delivers them for the other engines.
///
/// The `a2a-hook` subcommand is spawned as a child process (the plugin runs
/// inside the opencode process and has no other way to reach the harness);
/// a failed child is a graceful no-op -- a hook must never block a prompt.
pub fn plugin_js() -> &'static str {
    r#"import { spawnSync } from "node:child_process";

const HOOK_EXE = () => process.env.KUBEADP_A2A_HOOK_BIN || "kubeadp-agent";

function callMemoryHook(event, payload) {
  try {
    const r = spawnSync(HOOK_EXE(), ["a2a-hook", event], {
      input: JSON.stringify(payload),
      encoding: "utf8",
      timeout: 5000,
      maxBuffer: 128 * 1024,
    });
    if (r.status !== 0 || !r.stdout) return "";
    const out = r.stdout.trim();
    return out === "{}" ? "" : out;
  } catch {
    return "";
  }
}

function extractText(content) {
  if (typeof content === "string") return content;
  if (Array.isArray(content)) {
    return content
      .filter((c) => c && c.type === "text" && typeof c.text === "string")
      .map((c) => c.text)
      .join("\n");
  }
  return "";
}

function isRealUserMessage(msg) {
  if (!msg || msg.role !== "user") return false;
  if (msg.metadata && msg.metadata.source === "a2a") return false;
  const text = extractText(msg.content).trim();
  if (!text) return false;
  if (
    text.startsWith("--- BEGIN CONTENT (") ||
    text.startsWith("--- A2A INCOMING MESSAGE")
  ) {
    return false;
  }
  return true;
}

// opencode 2.x plugin definition: a default export with an id and a setup
// function. The `context` session hook runs before every model request of a
// session (every step of a turn). Sessions never recall memory; the
// `turn-start` hook only records the real user text so the end-of-turn save can
// pair it with the assistant answer. Synthetic A2A messages (metadata.source ===
// "a2a") are never treated as user text. `experimental.idle` saves the final
// assistant answer for the turn.
export default {
  id: "kubeadp-a2a",
  setup: async (ctx) => {
    const lastUserKey = new Map();
    const turnUserKey = new Map();
    const isChildSession = new Map();

    async function isChild(sid, rawSessionID) {
      if (isChildSession.has(sid)) return isChildSession.get(sid);
      if (!ctx.session || typeof ctx.session.get !== "function") return false;
      try {
        const info = await ctx.session.get({ sessionID: rawSessionID });
        const parent = info && (info.parentID || (info.data && info.data.parentID));
        const child = Boolean(parent);
        isChildSession.set(sid, child);
        return child;
      } catch {
        // Never block a model request if the session lookup fails.
        return false;
      }
    }

    await ctx.session.hook("context", async (input) => {
      const sid = String(input.sessionID);
      const msgs = input.messages || [];

      const child = await isChild(sid, input.sessionID);
      if (!child) {
        let latestRealUser = null;
        for (let i = msgs.length - 1; i >= 0; i--) {
          if (isRealUserMessage(msgs[i])) {
            latestRealUser = msgs[i];
            break;
          }
        }
        if (latestRealUser) {
          const text = extractText(latestRealUser.content).trim();
          const key = String(latestRealUser.id || text);
          if (lastUserKey.get(sid) !== key) {
            lastUserKey.set(sid, key);
            turnUserKey.set(sid, key);
            // Only record the real user text; sessions never recall memory.
            callMemoryHook("turn-start", {
              session_id: sid,
              message_id: key,
              text,
            });
          }
        }
      }
    });

    await ctx.session.hook("experimental.idle", async (input) => {
      const sid = String(input.sessionID);
      if (isChildSession.get(sid)) return;
      const key = turnUserKey.get(sid);
      if (!key) return;
      turnUserKey.delete(sid);
      try {
        const history = await ctx.session.context({ sessionID: input.sessionID });
        const msgs = Array.isArray(history) ? history : (history && history.data) || [];
        let answer = "";
        for (let i = msgs.length - 1; i >= 0; i--) {
          const m = msgs[i];
          if (!m) continue;
          if (m.type === "assistant") {
            const text = extractText(m.content).trim();
            if (text) {
              answer = text;
              break;
            }
          } else if (m.type === "user") {
            break;
          }
        }
        // Also without an answer: the turn has ended.
        callMemoryHook("turn-end", {
          session_id: sid,
          message_id: key,
          text: answer,
        });
      } catch {
        // Never block session idle transition on a memory hook error.
      }
    });
  },
};
"#
}

/// Writes the harness opencode plugin into `<config_dir>/plugin/a2a/plugin/
/// index.js` (idempotent: an identical rewrite leaves the file unchanged).
fn write_plugin(home: &Path) -> Result<(), String> {
    let root = plugin_root_for(home);
    std::fs::create_dir_all(&root)
        .map_err(|e| format!("failed to create {}: {e}", root.display()))?;
    let entry = root.join("index.js");
    write_if_changed(&entry, plugin_js().as_bytes())
}

/// Writes `content` to `path` only when the current content differs (so an
/// identical rewrite never bumps the mtime), via a temp file and rename.
fn write_if_changed(path: &Path, content: &[u8]) -> Result<(), String> {
    if let Ok(existing) = std::fs::read(path) {
        if existing == content {
            return Ok(());
        }
    }
    let tmp = path.with_extension(format!(
        "tmp-{}-{}",
        std::process::id(),
        rand::random::<u32>()
    ));
    std::fs::write(&tmp, content).map_err(|e| format!("failed to write {}: {e}", tmp.display()))?;
    std::fs::rename(&tmp, path).map_err(|e| {
        let _ = std::fs::remove_file(&tmp);
        format!("failed to publish {}: {e}", path.display())
    })
}

/// Merges the harness's A2A `plugin` entry and `mcp.a2a` server into the
/// opencode config document. Every existing key and every existing
/// `plugin`/`mcp` entry is kept; only a MISSING A2A entry is inserted. Returns
/// `None` when the document already carries both, `Some(serialized)` when it
/// was (or needed to be) rewritten.
fn merge_a2a_into_config(home: &Path, doc: &mut serde_json::Value) -> Option<String> {
    let entry = plugin_entry(home);
    let command = a2a_mcp_command();
    let a2a_server = serde_json::json!({
        "type": "local",
        "command": command,
    });

    let obj = match doc.as_object_mut() {
        Some(o) => o,
        None => {
            *doc = serde_json::json!({});
            doc.as_object_mut().unwrap()
        }
    };

    let mut changed = false;
    // plugin: only insert when the harness entry is absent.
    let plugins = obj.entry("plugin").or_insert_with(|| serde_json::json!([]));
    let array = match plugins.as_array_mut() {
        Some(a) => a,
        None => {
            *plugins = serde_json::json!([]);
            plugins.as_array_mut().unwrap()
        }
    };
    let has_plugin = array.iter().any(|p| match p {
        serde_json::Value::String(s) => s == &entry,
        _ => false,
    });
    if !has_plugin {
        array.push(serde_json::Value::String(entry));
        changed = true;
    }

    // mcp.a2a: only insert when absent (or identical -- the entry is idempotent).
    let mcp = obj.entry("mcp").or_insert_with(|| serde_json::json!({}));
    let servers = match mcp.as_object_mut() {
        Some(o) => o,
        None => {
            *mcp = serde_json::json!({});
            mcp.as_object_mut().unwrap()
        }
    };
    if servers.get("a2a") != Some(&a2a_server) {
        servers.insert("a2a".to_string(), a2a_server);
        changed = true;
    }

    if !changed {
        return None;
    }
    serde_json::to_string_pretty(doc).ok()
}

// ---------------------------------------------------------------------------
// Prebaked @opencode/plugin dependency seeding (prewarm, KA-97).
//
// On a fresh worker pod the first opencode invocation installs
// `@opencode/plugin` (at the bundled opencode version) and its dependencies
// into the opencode config dir (~/.config/opencode) via npm. That takes over a
// minute; the first `opencode models` probe starts it and is killed after 15 s
// mid-install, leaving half-installed temp directories, and the first job
// waits for it.
//
// The kubeadp-agent image ships the dependency tree prebaked at
// `/opt/opencode-deps` (see docker/kubeadp-agent/Dockerfile). This module seeds
// the opencode config dir from that shipped tree BEFORE any opencode process is
// started, so opencode finds the plugin already installed and skips it.
//
// Seeding does NOT copy the tree (a whole-tree copy of thousands of files took
// ~60 s on gVisor and went stale when the image shipped a newer one). The
// config dir's `node_modules` becomes a REAL directory whose package entries
// are symlinks into the shipped tree -- `@scope` entries are real directories
// holding symlinks, so the user can still `npm install` their own packages
// next to the links, into the config dir, never into the image. A tree that is
// already complete is left alone: a user's own tree (its `package.json` differs
// from the shipped one) is never touched, and a tree an older release copied
// wholesale is replaced by links while `package.json` is still the shipped one.
//
// opencode's own npm gate (`checkNodeModules`/`checkDirty` in its packages/core
// npm.ts) reifies only when `node_modules` is missing OR a dependency declared
// in `package.json` is absent from `package-lock.json`'s root `dependencies`;
// seeding produces a tree where the plugin is both present in `node_modules`
// (through the links) and recorded in the lock, so the gate passes (see the
// module note in `engine::opencode/serve.rs` on the minutes-long first-start
// install this prewarms away).
// ---------------------------------------------------------------------------

/// The shipped prebaked dependency tree directory inside the kubeadp-agent
/// image (baked at build time, see the Dockerfile).
///
/// Resolution order:
/// 1. `KUBEADP_OPENCODE_DEPS_DIR`, when set and non-empty (tests, or an image
///    that ships the tree elsewhere);
/// 2. the baked image path `/opt/opencode-deps`.
///
/// Returning `None` (nothing present) is the "missing shipped directory" case:
/// the caller degrades to opencode's own first-start install.
pub fn deps_src_dir() -> Option<PathBuf> {
    if let Ok(v) = std::env::var("KUBEADP_OPENCODE_DEPS_DIR") {
        if !v.trim().is_empty() {
            return Some(PathBuf::from(v));
        }
    }
    let candidate = PathBuf::from("/opt/opencode-deps");
    candidate.is_dir().then_some(candidate)
}

/// The advisory-lock file serialising dep seeding for a config dir.
const SEED_LOCK_FILE: &str = ".opencode-deps-seed.lock";

/// The temp-suffix marker for half-installed entries we created (so a crash
/// mid-seed can be recognised and cleaned up without touching opencode's own
/// state).
const SEED_TMP_MARKER: &str = ".opencode-seed.tmp-";

/// Blocking flock guard (advisory; one seeder per config dir at a time).
struct SeedLock {
    _file: fs::File,
}

impl SeedLock {
    fn acquire(lock_path: &Path) -> Result<SeedLock, String> {
        let file = fs::OpenOptions::new()
            .create(true)
            .truncate(false)
            .read(true)
            .write(true)
            .open(lock_path)
            .map_err(|e| format!("failed to open seed lock {}: {e}", lock_path.display()))?;
        // SAFETY: flock on a valid fd we own; LOCK_EX blocks until the holder
        // releases (the seed is a handful of file copies, so this is bounded).
        let rc =
            unsafe { libc::flock(std::os::unix::io::AsRawFd::as_raw_fd(&file), libc::LOCK_EX) };
        if rc != 0 {
            let e = std::io::Error::last_os_error();
            return Err(format!(
                "failed to acquire seed lock {}: {e}",
                lock_path.display()
            ));
        }
        Ok(SeedLock { _file: file })
    }
}

/// Removes half-installed temp entries (`*.opencode-seed.tmp-*`) left by a seed
/// that crashed mid-copy. Never touches anything else.
fn remove_stale_seed_temps(config_dir: &Path) {
    let Ok(entries) = fs::read_dir(config_dir) else {
        return;
    };
    for entry in entries.flatten() {
        let name = entry.file_name();
        let name = name.to_string_lossy();
        if name.contains(SEED_TMP_MARKER) {
            let _ = fs::remove_file(entry.path());
            let _ = fs::remove_dir_all(entry.path());
        }
    }
}

/// Removes `path` whether it is a file, a symlink, or a directory tree
/// (a missing path is fine).
#[cfg(unix)]
fn remove_path_any(path: &Path) -> Result<(), String> {
    match fs::symlink_metadata(path) {
        Ok(meta) => {
            if meta.file_type().is_dir() && !meta.file_type().is_symlink() {
                fs::remove_dir_all(path)
                    .map_err(|e| format!("failed to remove {}: {e}", path.display()))
            } else {
                fs::remove_file(path)
                    .map_err(|e| format!("failed to remove {}: {e}", path.display()))
            }
        }
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => Ok(()),
        Err(e) => Err(format!("failed to stat {}: {e}", path.display())),
    }
}

/// Builds `dst` (a real directory) as a mirror of the shipped `src_nm` that
/// node resolves through links: every top-level package is a symlink into the
/// shipped tree, and every `@scope` is a real directory whose packages are
/// symlinks -- so a user's own `npm install` writes next to our links, never
/// into the image. Dot entries (`.bin`, `.package-lock.json`, ...) are npm
/// metadata, not packages, and are not linked. Dangling symlinks in the
/// shipped tree are skipped.
#[cfg(unix)]
fn link_shipped_node_modules(src_nm: &Path, dst: &Path) -> Result<(), String> {
    fs::create_dir_all(dst).map_err(|e| format!("failed to create dir {}: {e}", dst.display()))?;
    let mut names: Vec<(String, PathBuf)> = fs::read_dir(src_nm)
        .map_err(|e| format!("failed to read dir {}: {e}", src_nm.display()))?
        .flatten()
        .map(|e| (e.file_name().to_string_lossy().into_owned(), e.path()))
        .collect();
    names.sort_by(|a, b| a.0.cmp(&b.0));
    for (name, src_path) in names {
        if name.starts_with('.') {
            continue;
        }
        if name.starts_with('@') && src_path.is_dir() {
            let scope_dst = dst.join(&name);
            fs::create_dir_all(&scope_dst)
                .map_err(|e| format!("failed to create dir {}: {e}", scope_dst.display()))?;
            for pkg in fs::read_dir(&src_path)
                .map_err(|e| format!("failed to read dir {}: {e}", src_path.display()))?
                .flatten()
            {
                let pkg_name = pkg.file_name().to_string_lossy().into_owned();
                if pkg_name.starts_with('.') {
                    continue;
                }
                let target = pkg.path();
                // A dangling symlink in the shipped tree would just break
                // resolution; skip it like the old copy did.
                if target.symlink_metadata().is_ok() && !target.exists() {
                    continue;
                }
                std::os::unix::fs::symlink(&target, scope_dst.join(&pkg_name)).map_err(|e| {
                    format!(
                        "failed to create symlink {}: {e}",
                        scope_dst.join(&pkg_name).display()
                    )
                })?;
            }
        } else {
            if src_path.symlink_metadata().is_err() {
                continue;
            }
            if !src_path.exists() {
                continue;
            }
            std::os::unix::fs::symlink(&src_path, dst.join(&name)).map_err(|e| {
                format!(
                    "failed to create symlink {}: {e}",
                    dst.join(&name).display()
                )
            })?;
        }
    }
    Ok(())
}

/// Whether `config_dir/node_modules` mirrors the shipped tree the way a seed
/// of this image produces it: a real directory whose package entries are
/// symlinks into `src/node_modules` (scopes are real directories holding
/// symlinks). Dot entries are ignored, as they are not linked.
#[cfg(unix)]
fn node_modules_matches_shipped(config_dir: &Path, src: &Path) -> bool {
    let src_nm = src.join("node_modules");
    let dst_nm = config_dir.join("node_modules");
    let Ok(src_entries) = fs::read_dir(&src_nm) else {
        return false;
    };
    for entry in src_entries.flatten() {
        let name = entry.file_name().to_string_lossy().into_owned();
        if name.starts_with('.') {
            continue;
        }
        let src_path = entry.path();
        let dst_path = dst_nm.join(&name);
        if name.starts_with('@') && src_path.is_dir() {
            match fs::symlink_metadata(&dst_path) {
                Ok(m) if m.file_type().is_dir() && !m.file_type().is_symlink() => {}
                _ => return false,
            }
            let Ok(pkgs) = fs::read_dir(&src_path) else {
                return false;
            };
            for pkg in pkgs.flatten() {
                let pkg_name = pkg.file_name().to_string_lossy().into_owned();
                if pkg_name.starts_with('.') {
                    continue;
                }
                let want = pkg.path();
                let have = dst_path.join(&pkg_name);
                let Ok(m) = fs::symlink_metadata(&have) else {
                    return false;
                };
                if !m.file_type().is_symlink() || fs::read_link(&have).ok() != Some(want) {
                    return false;
                }
            }
        } else {
            let Ok(m) = fs::symlink_metadata(&dst_path) else {
                return false;
            };
            if !m.file_type().is_symlink() || fs::read_link(&dst_path).ok() != Some(src_path) {
                return false;
            }
        }
    }
    true
}

/// Whether the config dir's `package.json` is the user's own: it exists and
/// differs from the shipped one (or the image ships none). A user's file is
/// never touched, and while the tree it describes stays complete it is left
/// alone.
#[cfg(unix)]
fn is_user_owned_package_json(config_dir: &Path, src: &Path) -> bool {
    let Ok(user) = fs::read(config_dir.join("package.json")) else {
        return false;
    };
    match fs::read(src.join("package.json")) {
        Ok(shipped) if shipped == user => false,
        Ok(_) => true,
        Err(_) => true, // the image ships no package.json: any file is the user's
    }
}

/// The npm package opencode auto-installs into every config dir (the one this
/// prewarm targets).
const OPENCODE_PLUGIN_PKG: &str = "@opencode/plugin";

/// Whether the config dir already carries a complete dependency tree, in the
/// sense opencode's own skip check cares about: the bundled plugin is present
/// in `node_modules` and a `package-lock.json` exists. When both hold, opencode
/// finds the plugin resolvable and the install is already reflected in the
/// lock, so it performs no (or a trivial, lock-satisfied) reify. A half-installed
/// tree (the first `opencode models` probe's install killed at 15 s) lacks the
/// target plugin and is therefore detected as incomplete and repaired here.
fn deps_are_complete(config_dir: &Path) -> bool {
    let plugin = config_dir.join("node_modules").join(OPENCODE_PLUGIN_PKG);
    plugin.is_dir() && config_dir.join("package-lock.json").is_file()
}

/// Seeds the opencode config dir from the shipped prebaked dependency tree so
/// opencode finds `@opencode/plugin` already installed and skips its
/// multi-minute npm install (see the prewarm note at the top of this section).
///
/// Concurrency-safe and idempotent:
/// - a per-config-dir advisory flock serialises concurrent seeders (worker and
///   orchestrator starts, job/session spawns, the models probe);
/// - `node_modules` is rebuilt as links into the shipped tree at a temp name
///   then atomically renamed in, so a concurrent opencode never observes a
///   half-built tree;
/// - a user-provided `package.json` is NEVER overwritten (the shipped one is
///   written only when the user has none), and the `plugin/` directory (harness
///   and user plugins) is never touched by seeding;
/// - a complete tree is left alone: a user's own tree (its `package.json`
///   differs from the shipped one) and a tree that already mirrors the shipped
///   one through links;
/// - an incomplete / half-installed tree (missing target plugin, or a killed
///   install) is repaired by rebuilding `node_modules` as links into the
///   shipped tree and refreshing `package-lock.json`;
/// - a tree an older release copied wholesale is replaced by such links while
///   the `package.json` is still the shipped one, so an image update reaches
///   the agent without a reinstall;
/// - half-installed temp entries left by a crashed seed are removed first.
///
/// Returns `Ok(true)` when the config dir now carries a complete tree (was or
/// became seeded), and `Ok(false)` when there was nothing to seed from (the
/// shipped directory is missing -> current behaviour: opencode installs on its
/// own at first start).
#[cfg(unix)]
pub fn seed_opencode_deps(home: &Path) -> Result<bool, String> {
    let config_dir = config_dir_for(home);

    // Missing shipped dir: nothing to seed from; opencode keeps its own first-start install.
    let Some(src) = deps_src_dir() else {
        return Ok(false);
    };
    if !src.join("node_modules").join(OPENCODE_PLUGIN_PKG).is_dir() {
        return Ok(false);
    }

    fs::create_dir_all(&config_dir)
        .map_err(|e| format!("failed to create {}: {e}", config_dir.display()))?;
    let _lock = SeedLock::acquire(&config_dir.join(SEED_LOCK_FILE))?;
    seed_opencode_deps_locked(&config_dir, &src)
}

#[cfg(unix)]
fn seed_opencode_deps_locked(config_dir: &Path, src: &Path) -> Result<bool, String> {
    remove_stale_seed_temps(config_dir);

    // Fast path: the tree is complete AND it is either the user's own (a
    // package.json that differs from the shipped one) or exactly what a seed
    // of this image would produce. In both cases opencode's npm gate passes,
    // and the tree must not be disturbed (idempotent; mtimes preserved).
    if deps_are_complete(config_dir)
        && (is_user_owned_package_json(config_dir, src)
            || node_modules_matches_shipped(config_dir, src))
    {
        return Ok(true);
    }

    let pid = std::process::id();
    let nonce = rand::random::<u32>();
    let tmp = |name: &str| config_dir.join(format!("{name}{SEED_TMP_MARKER}{pid}-{nonce}"));

    // node_modules: fresh, a killed half-install, or a tree an older release
    // copied wholesale (complete, but the seeder's own -- possibly older than
    // the image). Rebuild it as links into the shipped tree, via a temp dir +
    // atomic rename so it appears complete in one step.
    let nm = config_dir.join("node_modules");
    remove_path_any(&nm)?;
    let tmp_nm = tmp("node_modules");
    link_shipped_node_modules(&src.join("node_modules"), &tmp_nm)?;
    fs::rename(&tmp_nm, &nm).map_err(|e| {
        let _ = fs::remove_dir_all(&tmp_nm);
        format!("failed to publish node_modules: {e}")
    })?;

    // package-lock.json: (re)write from the shipped lock so it records
    // @opencode/plugin (opencode's checkDirty then finds it locked and does
    // no reify). The lock is an install artifact, not user content; reaching
    // this point means the tree was just rebuilt, so it is always refreshed.
    let lock = config_dir.join("package-lock.json");
    if src.join("package-lock.json").is_file() {
        let tmp_lock = tmp("package-lock.json");
        fs::copy(src.join("package-lock.json"), &tmp_lock)
            .map_err(|e| format!("failed to copy package-lock.json: {e}"))?;
        fs::rename(&tmp_lock, &lock).map_err(|e| {
            let _ = fs::remove_file(&tmp_lock);
            format!("failed to publish package-lock.json: {e}")
        })?;
    }

    // package.json: NEVER overwrite an existing one (user content); copy the
    // shipped one (which declares @opencode/plugin) only when the user has
    // none.
    let pkg = config_dir.join("package.json");
    if !pkg.is_file() && src.join("package.json").is_file() {
        let tmp_pkg = tmp("package.json");
        fs::copy(src.join("package.json"), &tmp_pkg)
            .map_err(|e| format!("failed to copy package.json: {e}"))?;
        fs::rename(&tmp_pkg, &pkg).map_err(|e| {
            let _ = fs::remove_file(&tmp_pkg);
            format!("failed to publish package.json: {e}")
        })?;
    }

    Ok(deps_are_complete(config_dir))
}

#[cfg(not(unix))]
pub fn seed_opencode_deps(_home: &Path) -> Result<bool, String> {
    Ok(false)
}

/// Merges the live compaction settings into the opencode global config:
/// `compaction.auto`, `compaction.keep.tokens` and
/// `agents.compaction.model` -- the proven current keys of the opencode
/// config schema (the deprecated v1 retention keys are never rendered).
/// These keys are the harness's projection of the kubeadp compaction
/// settings, so a value that was removed from the settings is removed from
/// the config again, while every other key in the file is kept. Returns
/// `true` when the document changed.
pub fn merge_compaction_into_config(
    doc: &mut serde_json::Value,
    c: &crate::core::config::CompactionConfig,
) -> bool {
    let Some(obj) = doc.as_object_mut() else {
        return false;
    };
    let mut changed = false;

    // compaction.auto / compaction.keep.tokens
    let compaction = obj
        .entry("compaction")
        .or_insert_with(|| serde_json::json!({}));
    if let Some(comp_obj) = compaction.as_object_mut() {
        if comp_obj.get("auto") != Some(&serde_json::json!(c.auto)) {
            comp_obj.insert("auto".to_string(), serde_json::json!(c.auto));
            changed = true;
        }
        match c.keep_tokens {
            Some(tokens) => {
                let keep = comp_obj
                    .entry("keep")
                    .or_insert_with(|| serde_json::json!({}));
                if let Some(keep_obj) = keep.as_object_mut() {
                    if keep_obj.get("tokens") != Some(&serde_json::json!(tokens)) {
                        keep_obj.insert("tokens".to_string(), serde_json::json!(tokens));
                        changed = true;
                    }
                }
            }
            None => {
                if comp_obj.remove("keep").is_some() {
                    changed = true;
                }
            }
        }
    }

    // agents.compaction.model (the named built-in "compaction" agent)
    let agents = obj.entry("agents").or_insert_with(|| serde_json::json!({}));
    if let Some(agents_obj) = agents.as_object_mut() {
        match c.model.as_deref() {
            Some(model) => {
                let comp_agent = agents_obj
                    .entry("compaction")
                    .or_insert_with(|| serde_json::json!({}));
                if let Some(comp_agent_obj) = comp_agent.as_object_mut() {
                    if comp_agent_obj.get("model") != Some(&serde_json::json!(model)) {
                        comp_agent_obj.insert("model".to_string(), serde_json::json!(model));
                        changed = true;
                    }
                }
            }
            None => {
                if let Some(comp_agent) = agents_obj.get_mut("compaction") {
                    if let Some(comp_agent_obj) = comp_agent.as_object_mut() {
                        if comp_agent_obj.remove("model").is_some() {
                            changed = true;
                        }
                        if comp_agent_obj.is_empty() {
                            agents_obj.remove("compaction");
                        }
                    }
                }
            }
        }
    }

    changed
}

/// Prepares the opencode home for A2A injection: seeds the prebaked
/// `@opencode/plugin` dependency tree (so opencode never runs its
/// multi-minute install), writes the harness plugin and merges the `plugin` +
/// `mcp.a2a` entries and the live compaction settings into
/// `~/.config/opencode/opencode.json` (idempotent, atomic, never clobbers
/// operator config). The compaction values are re-read on every prepare, so an
/// operator update applies from the next opencode start (jobs and sessions).
/// The dep seed, plugin write and the merges are best-effort: an error is
/// logged and opencode's behaviour degrades to its own first-start install.
pub fn prepare_opencode_home(home: &Path) -> Result<(), String> {
    // Hold the seed flock across seeding, plugin write, and opencode.json
    // read-modify-write so concurrent callers (worker startup thread vs. job
    // materialize_instructions) never race on ~/.config/opencode/.
    #[cfg(unix)]
    let _lock = {
        let config_dir = config_dir_for(home);
        fs::create_dir_all(&config_dir)
            .map_err(|e| format!("failed to create {}: {e}", config_dir.display()))?;
        Some(SeedLock::acquire(&config_dir.join(SEED_LOCK_FILE))?)
    };

    // Seeding is best-effort: a failure must not block the plugin write /
    // config merge (opencode then simply keeps its own first-start install).
    #[cfg(unix)]
    let seed_res = {
        let config_dir = config_dir_for(home);
        match deps_src_dir() {
            Some(src) if src.join("node_modules").join(OPENCODE_PLUGIN_PKG).is_dir() => {
                seed_opencode_deps_locked(&config_dir, &src)
            }
            _ => Ok(false),
        }
    };
    #[cfg(not(unix))]
    let seed_res = seed_opencode_deps(home);

    match seed_res {
        Ok(false) => tracing::info!(
            component = "opencode-config",
            "no prebaked opencode dependency tree found (checked KUBEADP_OPENCODE_DEPS_DIR and /opt/opencode-deps); opencode will install @opencode/plugin at first start"
        ),
        Err(e) => tracing::warn!(component = "opencode-config", error = %e, action = "degraded", "dependency seeding failed (continuing)"),
        Ok(true) => {}
    }
    write_plugin(home)?;
    let config_path = config_file_for(home);
    // Read the existing config (absent -> empty object).
    let mut doc: serde_json::Value = if config_path.is_file() {
        std::fs::read_to_string(&config_path)
            .ok()
            .and_then(|content| serde_json::from_str(&content).ok())
            .unwrap_or_else(|| serde_json::json!({}))
    } else {
        serde_json::json!({})
    };
    let mut changed = merge_a2a_into_config(home, &mut doc).is_some();
    // Agent-declared npm MCP servers (spec.mcpServers) join the a2a server in
    // the config's `mcp` object; a resolvable server overwrites a stale entry
    // of the same name, everything else is kept.
    changed |= crate::worker::mcp_servers::merge_opencode_into(&mut doc);
    // The live compaction settings (hot-reloaded): auto, keep tokens and the
    // compaction model. Re-read on every prepare so an operator update
    // applies from the next opencode start.
    changed |=
        merge_compaction_into_config(&mut doc, &crate::core::config::live_compaction().current());
    if let Some(tap_port) = crate::core::quota::tap::active_tap_port() {
        let before = doc.clone();
        crate::core::quota::tap::rewrite_opencode_base_urls(&mut doc, tap_port);
        if doc != before {
            changed = true;
        }
    }
    if changed {
        if let Ok(updated) = serde_json::to_string_pretty(&doc) {
            write_if_changed(&config_path, updated.as_bytes())?;
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    fn lock_env() -> std::sync::MutexGuard<'static, ()> {
        crate::test_env_lock()
    }

    #[test]
    fn paths_resolve_under_the_opencode_home() {
        let home = Path::new("/home/test");
        assert_eq!(
            config_dir_for(home),
            PathBuf::from("/home/test/.config/opencode")
        );
        assert_eq!(
            plugin_dir_for(home),
            PathBuf::from("/home/test/.config/opencode/plugin/a2a")
        );
        assert_eq!(
            plugin_root_for(home),
            PathBuf::from("/home/test/.config/opencode/plugin/a2a/plugin")
        );
        assert_eq!(
            config_file_for(home),
            PathBuf::from("/home/test/.config/opencode/opencode.json")
        );
    }

    #[test]
    fn plugin_entry_is_the_plugin_root() {
        let home = Path::new("/home/test");
        assert_eq!(
            plugin_entry(home),
            "/home/test/.config/opencode/plugin/a2a/plugin"
        );
    }

    #[test]
    fn merge_compaction_renders_the_proven_keys_and_removes_unset_values() {
        use crate::core::config::CompactionConfig;

        // Full settings: auto on, keep tokens and the compaction model render.
        let c = CompactionConfig {
            auto: true,
            threshold_tokens: Some(8000),
            keep_tokens: Some(2000),
            model: Some("claude-sonnet".to_string()),
            instructions: Some("keep decisions".to_string()),
            before_retry: true,
        };
        let mut doc = serde_json::json!({"theme": "dark", "agent": {"build": {"model": "x"}}});
        let changed = merge_compaction_into_config(&mut doc, &c);
        assert!(changed);
        assert_eq!(doc["compaction"]["auto"], serde_json::json!(true));
        assert_eq!(doc["compaction"]["keep"]["tokens"], serde_json::json!(2000));
        assert_eq!(
            doc["agents"]["compaction"]["model"],
            serde_json::json!("claude-sonnet")
        );
        // The deprecated v1 keys, the unsupported threshold and instructions,
        // and the pre-existing config are not touched.
        assert!(doc["compaction"].get("buffer").is_none());
        assert!(doc["compaction"].get("preserve_recent_tokens").is_none());
        assert!(doc["compaction"].get("threshold_tokens").is_none());
        assert!(doc["compaction"].get("instructions").is_none());
        assert_eq!(doc["theme"], serde_json::json!("dark"));
        assert_eq!(doc["agent"]["build"]["model"], serde_json::json!("x"));
        // A second merge with the same values is a no-op.
        assert!(!merge_compaction_into_config(&mut doc, &c));

        // Removed values are removed from the config again.
        let c_off = CompactionConfig {
            auto: false,
            keep_tokens: None,
            model: None,
            ..c.clone()
        };
        let changed = merge_compaction_into_config(&mut doc, &c_off);
        assert!(changed);
        assert_eq!(doc["compaction"]["auto"], serde_json::json!(false));
        assert!(doc["compaction"].get("keep").is_none());
        assert!(doc["agents"].get("compaction").is_none());
        // Sibling named agents survive the removal.
        assert_eq!(doc["theme"], serde_json::json!("dark"));
    }

    #[test]
    fn prepare_opencode_home_writes_plugin_and_merges_config() {
        let _guard = lock_env();
        std::env::remove_var("AGENT_RUN_A2A_MCP_ENABLED");
        let t = tempfile::tempdir().unwrap();
        let home = t.path().join("home");
        prepare_opencode_home(&home).unwrap();

        // The plugin entry point exists.
        let entry = plugin_root_for(&home).join("index.js");
        assert!(entry.is_file(), "plugin entry point: {}", entry.display());
        let js = std::fs::read_to_string(&entry).unwrap();
        assert!(js.contains("a2a-hook"));
        // opencode 2.x plugin definition: a default export with an id and a setup function.
        assert!(js.contains("export default {"));
        assert!(js.contains("id: \"kubeadp-a2a\""));
        assert!(js.contains("setup: async (ctx)"));
        assert!(js.contains("ctx.session.hook(\"context\""));
        assert!(js.contains("ctx.session.hook(\"experimental.idle\""));
        assert!(js.contains("\"turn-start\""));
        assert!(js.contains("\"turn-end\""));
        assert!(js.contains("metadata.source === \"a2a\""));

        // The config file carries the plugin entry + the a2a MCP server.
        let config_path = config_file_for(&home);
        assert!(config_path.is_file());
        let doc: serde_json::Value =
            serde_json::from_str(&std::fs::read_to_string(&config_path).unwrap()).unwrap();
        let plugins = doc["plugin"].as_array().unwrap();
        assert!(
            plugins
                .iter()
                .any(|p| p.as_str() == Some(&plugin_entry(&home))),
            "plugin entry present: {doc}"
        );
        let a2a = &doc["mcp"]["a2a"];
        assert_eq!(a2a["type"], "local");
        assert_eq!(a2a["command"][1], "mcp-a2a");
        // The first element is a non-empty launcher path (the test build
        // resolves it through the serial test env, so only the shape is
        // asserted, not the exact binary name).
        assert!(matches!(a2a["command"][0].as_str(), Some(c) if !c.is_empty()));
        // Never a credential in the config.
        let serialized = serde_json::to_string(&doc).unwrap();
        assert!(!serialized.contains("KUBEADP_JOBSET"));
        assert!(!serialized.contains("A2A_SELF_NAME"));
    }

    #[test]
    fn prepare_opencode_home_is_idempotent() {
        let _guard = lock_env();
        std::env::remove_var("AGENT_RUN_A2A_MCP_ENABLED");
        let t = tempfile::tempdir().unwrap();
        let home = t.path().join("home");
        prepare_opencode_home(&home).unwrap();
        let config_path = config_file_for(&home);
        let entry_path = plugin_root_for(&home).join("index.js");
        let before_cfg = std::fs::read(&config_path).unwrap();
        let before_js = std::fs::read(&entry_path).unwrap();
        #[cfg(unix)]
        let mtime = std::fs::metadata(&config_path).unwrap().modified().unwrap();
        std::thread::sleep(std::time::Duration::from_millis(20));
        prepare_opencode_home(&home).unwrap();
        assert_eq!(std::fs::read(&config_path).unwrap(), before_cfg);
        assert_eq!(std::fs::read(&entry_path).unwrap(), before_js);
        #[cfg(unix)]
        assert_eq!(
            std::fs::metadata(&config_path).unwrap().modified().unwrap(),
            mtime,
            "an identical rewrite must not bump the config mtime"
        );
    }

    #[test]
    fn prepare_opencode_home_keeps_operator_config() {
        let _guard = lock_env();
        std::env::remove_var("AGENT_RUN_A2A_MCP_ENABLED");
        let t = tempfile::tempdir().unwrap();
        let home = t.path().join("home");
        let config_path = config_file_for(&home);
        std::fs::create_dir_all(config_path.parent().unwrap()).unwrap();
        std::fs::write(
            &config_path,
            r#"{
  "model": "provider/model",
  "plugin": ["/user/plugin"],
  "mcp": {"other": {"type": "remote", "url": "http://x/mcp"}}
}"#,
        )
        .unwrap();

        prepare_opencode_home(&home).unwrap();
        let doc: serde_json::Value =
            serde_json::from_str(&std::fs::read_to_string(&config_path).unwrap()).unwrap();
        assert_eq!(doc["model"], "provider/model", "operator model kept");
        let plugins: Vec<&str> = doc["plugin"]
            .as_array()
            .unwrap()
            .iter()
            .map(|v| v.as_str().unwrap())
            .collect();
        assert_eq!(plugins, vec!["/user/plugin", &plugin_entry(&home)]);
        assert_eq!(doc["mcp"]["other"]["type"], "remote");
        assert_eq!(doc["mcp"]["a2a"]["type"], "local");
    }

    #[test]
    fn merge_replaces_a_stale_a2a_server_entry() {
        let _guard = lock_env();
        std::env::remove_var("AGENT_RUN_A2A_MCP_ENABLED");
        let t = tempfile::tempdir().unwrap();
        let home = t.path().join("home");
        let config_path = config_file_for(&home);
        std::fs::create_dir_all(config_path.parent().unwrap()).unwrap();
        std::fs::write(
            &config_path,
            r#"{"mcp":{"a2a":{"type":"local","command":["/old/binary","mcp-a2a"]}}}"#,
        )
        .unwrap();
        prepare_opencode_home(&home).unwrap();
        let doc: serde_json::Value =
            serde_json::from_str(&std::fs::read_to_string(&config_path).unwrap()).unwrap();
        assert!(
            !doc["mcp"]["a2a"]["command"][0]
                .as_str()
                .unwrap()
                .contains("old"),
            "stale a2a entry replaced: {doc}"
        );
        assert_eq!(doc["mcp"]["a2a"]["command"][1], "mcp-a2a");
    }

    #[test]
    fn a2a_mcp_enabled_default_true_and_parses_bools() {
        let _guard = lock_env();
        std::env::remove_var("AGENT_RUN_A2A_MCP_ENABLED");
        assert!(a2a_mcp_enabled(), "default true");
        for on in ["1", "true", "yes", "on"] {
            std::env::set_var("AGENT_RUN_A2A_MCP_ENABLED", on);
            assert!(a2a_mcp_enabled(), "{on}");
        }
        for off in ["0", "false", "no", "off"] {
            std::env::set_var("AGENT_RUN_A2A_MCP_ENABLED", off);
            assert!(!a2a_mcp_enabled(), "{off}");
        }
        std::env::set_var("AGENT_RUN_A2A_MCP_ENABLED", "garbage");
        assert!(a2a_mcp_enabled(), "garbled override falls back to true");
        std::env::remove_var("AGENT_RUN_A2A_MCP_ENABLED");
    }

    // ---- dependency seeding (prewarm) ---------------------------------------

    /// A synthetic "shipped" prebaked tree: node_modules/@opencode/plugin +
    /// a package-lock.json that records the plugin as locked + a package.json.
    #[cfg(unix)]
    fn make_shipped_tree(base: &Path) -> PathBuf {
        let src = base.join("opencode-deps");
        let plugin = src.join("node_modules").join(OPENCODE_PLUGIN_PKG);
        std::fs::create_dir_all(&plugin).unwrap();
        std::fs::write(plugin.join("index.js"), "// prebaked plugin\n").unwrap();
        // An unscoped package alongside the scope, to cover both shapes.
        let leftpad = src.join("node_modules").join("leftpad");
        std::fs::create_dir_all(&leftpad).unwrap();
        std::fs::write(leftpad.join("index.js"), "// prebaked leftpad\n").unwrap();
        let lock = r#"{"name":"opencode-deps","lockfileVersion":3,"packages":{"":{"dependencies":{"@opencode/plugin":"2.6.7"}},"node_modules/@opencode/plugin":{"version":"2.6.7"}}}"#;
        std::fs::write(src.join("package-lock.json"), lock).unwrap();
        std::fs::write(
            src.join("package.json"),
            r#"{"name":"opencode-deps","dependencies":{"@opencode/plugin":"2.6.7"}}"#,
        )
        .unwrap();
        src
    }

    /// Point the seeder at a specific shipped tree for the duration of the call
    /// (serialised by the env lock). Cleans the var on drop via the caller.
    #[cfg(unix)]
    fn point_deps_dir(src: &Path) {
        std::env::set_var("KUBEADP_OPENCODE_DEPS_DIR", src);
    }

    #[cfg(unix)]
    #[test]
    fn seed_fresh_config_dir_becomes_complete() {
        let _guard = lock_env();
        let t = tempfile::tempdir().unwrap();
        let src = make_shipped_tree(t.path());
        point_deps_dir(&src);
        let home = t.path().join("home");

        assert!(
            seed_opencode_deps(&home).unwrap(),
            "fresh seed reports seeded"
        );

        let cfg = config_dir_for(&home);
        assert!(cfg.join("node_modules").join(OPENCODE_PLUGIN_PKG).is_dir());
        assert!(cfg.join("package-lock.json").is_file());
        assert!(cfg.join("package.json").is_file());
        assert!(deps_are_complete(&cfg), "tree is now complete");
        std::env::remove_var("KUBEADP_OPENCODE_DEPS_DIR");
    }

    #[cfg(unix)]
    #[test]
    fn seed_fresh_config_dir_becomes_linked_tree() {
        let _guard = lock_env();
        let t = tempfile::tempdir().unwrap();
        let src = make_shipped_tree(t.path());
        point_deps_dir(&src);
        let home = t.path().join("home");

        assert!(seed_opencode_deps(&home).unwrap());

        let cfg = config_dir_for(&home);
        let nm = cfg.join("node_modules");
        // node_modules itself is a real directory so the user's npm can
        // install into it.
        let nm_meta = std::fs::symlink_metadata(&nm).unwrap();
        assert!(
            nm_meta.file_type().is_dir() && !nm_meta.file_type().is_symlink(),
            "node_modules must be a real directory"
        );
        // Scoped packages live in a real scope directory holding the links.
        let scope = nm.join("@opencode");
        let scope_meta = std::fs::symlink_metadata(&scope).unwrap();
        assert!(
            scope_meta.file_type().is_dir() && !scope_meta.file_type().is_symlink(),
            "the scope dir must be a real directory"
        );
        // The plugin is a link into the shipped image tree.
        let plugin = nm.join(OPENCODE_PLUGIN_PKG);
        assert!(
            std::fs::symlink_metadata(&plugin)
                .unwrap()
                .file_type()
                .is_symlink(),
            "the plugin must be a link into the image tree"
        );
        assert_eq!(
            std::fs::read_link(&plugin).unwrap(),
            src.join("node_modules").join(OPENCODE_PLUGIN_PKG),
            "link target is the shipped package"
        );
        assert_eq!(
            std::fs::read_to_string(plugin.join("index.js")).unwrap(),
            "// prebaked plugin\n",
            "the linked plugin resolves to the shipped file"
        );
        // Unscoped packages are links at the top level.
        let leftpad = nm.join("leftpad");
        assert!(
            std::fs::symlink_metadata(&leftpad)
                .unwrap()
                .file_type()
                .is_symlink(),
            "unscoped packages are links too"
        );
        assert_eq!(
            std::fs::read_link(&leftpad).unwrap(),
            src.join("node_modules").join("leftpad")
        );
        assert!(deps_are_complete(&cfg));
        std::env::remove_var("KUBEADP_OPENCODE_DEPS_DIR");
    }

    #[cfg(unix)]
    #[test]
    fn seed_replaces_a_copied_tree_when_package_json_is_shipped() {
        let _guard = lock_env();
        let t = tempfile::tempdir().unwrap();
        let src = make_shipped_tree(t.path());
        point_deps_dir(&src);
        let home = t.path().join("home");
        let cfg = config_dir_for(&home);
        // Simulate what an older release left behind: a real copy of the
        // shipped tree plus the shipped package.json and lock.
        std::fs::create_dir_all(&cfg).unwrap();
        let plugin = cfg.join("node_modules").join(OPENCODE_PLUGIN_PKG);
        std::fs::create_dir_all(&plugin).unwrap();
        std::fs::write(plugin.join("index.js"), "// prebaked plugin\n").unwrap();
        std::fs::copy(src.join("package.json"), cfg.join("package.json")).unwrap();
        std::fs::copy(src.join("package-lock.json"), cfg.join("package-lock.json")).unwrap();
        assert!(deps_are_complete(&cfg), "precondition: looks complete");

        assert!(seed_opencode_deps(&home).unwrap());

        // The copied tree is replaced by links into the current image, so an
        // image update reaches the agent without a reinstall.
        assert!(
            std::fs::symlink_metadata(&plugin)
                .unwrap()
                .file_type()
                .is_symlink(),
            "a tree copied by an older release (shipped package.json) may be replaced"
        );
        assert_eq!(
            std::fs::read_link(&plugin).unwrap(),
            src.join("node_modules").join(OPENCODE_PLUGIN_PKG)
        );
        assert!(cfg.join("package-lock.json").is_file());
        assert!(cfg.join("package.json").is_file());
        std::env::remove_var("KUBEADP_OPENCODE_DEPS_DIR");
    }

    #[cfg(unix)]
    #[test]
    fn seed_keeps_a_complete_user_tree_alone() {
        let _guard = lock_env();
        let t = tempfile::tempdir().unwrap();
        let src = make_shipped_tree(t.path());
        point_deps_dir(&src);
        let home = t.path().join("home");
        let cfg = config_dir_for(&home);
        // A user who installed their own dependencies: a complete real tree
        // plus a package.json that adds one of their own dependencies.
        std::fs::create_dir_all(&cfg).unwrap();
        let plugin = cfg.join("node_modules").join(OPENCODE_PLUGIN_PKG);
        std::fs::create_dir_all(&plugin).unwrap();
        std::fs::write(plugin.join("index.js"), "// user installed\n").unwrap();
        std::fs::create_dir_all(cfg.join("node_modules").join("my-thing")).unwrap();
        let user_pkg = r#"{"name":"user-config","dependencies":{"@opencode/plugin":"2.6.7","my-thing":"1.0.0"}}"#;
        std::fs::write(cfg.join("package.json"), user_pkg).unwrap();
        std::fs::copy(src.join("package-lock.json"), cfg.join("package-lock.json")).unwrap();

        let pkg_before = std::fs::read(cfg.join("package.json")).unwrap();
        let lock_before = std::fs::read(cfg.join("package-lock.json")).unwrap();
        let m_plugin = std::fs::metadata(plugin.join("index.js"))
            .unwrap()
            .modified()
            .unwrap();
        std::thread::sleep(std::time::Duration::from_millis(20));

        assert!(
            seed_opencode_deps(&home).unwrap(),
            "a complete user tree stays usable"
        );

        assert_eq!(
            std::fs::read(cfg.join("package.json")).unwrap(),
            pkg_before,
            "the user's package.json is untouched"
        );
        assert_eq!(
            std::fs::read(cfg.join("package-lock.json")).unwrap(),
            lock_before,
            "the user's lock is untouched"
        );
        assert_eq!(
            std::fs::metadata(plugin.join("index.js"))
                .unwrap()
                .modified()
                .unwrap(),
            m_plugin,
            "the user-installed plugin is untouched"
        );
        assert!(cfg.join("node_modules").join("my-thing").is_dir());
        std::env::remove_var("KUBEADP_OPENCODE_DEPS_DIR");
    }

    #[cfg(unix)]
    #[test]
    fn link_shipped_node_modules_skips_dangling_symlinks() {
        let dir = tempfile::tempdir().unwrap();
        let src_nm = dir.path().join("src_nm");
        std::fs::create_dir_all(src_nm.join("good")).unwrap();
        std::fs::write(src_nm.join("good").join("index.js"), "// ok\n").unwrap();
        std::fs::create_dir_all(src_nm.join("@scope")).unwrap();
        std::os::unix::fs::symlink("../nonexistent", src_nm.join("@scope").join("dangling"))
            .unwrap();
        let dst = dir.path().join("dst");

        link_shipped_node_modules(&src_nm, &dst).unwrap();

        assert_eq!(
            std::fs::read_link(dst.join("good")).unwrap(),
            src_nm.join("good"),
            "a healthy package is linked"
        );
        assert!(
            std::fs::symlink_metadata(dst.join("@scope").join("dangling")).is_err(),
            "a dangling symlink in the shipped tree must not be linked"
        );
    }

    #[cfg(unix)]
    #[test]
    fn seed_never_overwrites_a_user_package_json() {
        let _guard = lock_env();
        let t = tempfile::tempdir().unwrap();
        let src = make_shipped_tree(t.path());
        point_deps_dir(&src);
        let home = t.path().join("home");
        let cfg = config_dir_for(&home);
        std::fs::create_dir_all(&cfg).unwrap();
        let user_pkg = r#"{"name":"user-config","dependencies":{"my-thing":"1.0.0"}}"#;
        std::fs::write(cfg.join("package.json"), user_pkg).unwrap();

        assert!(seed_opencode_deps(&home).unwrap());

        // The user's package.json is byte-for-byte untouched.
        assert_eq!(
            std::fs::read_to_string(cfg.join("package.json")).unwrap(),
            user_pkg,
            "user package.json must not be clobbered"
        );
        // ...but the tree + lock are still seeded next to it.
        assert!(cfg.join("node_modules").join(OPENCODE_PLUGIN_PKG).is_dir());
        assert!(cfg.join("package-lock.json").is_file());
        std::env::remove_var("KUBEADP_OPENCODE_DEPS_DIR");
    }

    #[cfg(unix)]
    #[test]
    fn seed_is_idempotent() {
        let _guard = lock_env();
        let t = tempfile::tempdir().unwrap();
        let src = make_shipped_tree(t.path());
        point_deps_dir(&src);
        let home = t.path().join("home");
        assert!(seed_opencode_deps(&home).unwrap());

        let cfg = config_dir_for(&home);
        let lock_path = cfg.join("package-lock.json");
        let plugin_js = cfg
            .join("node_modules")
            .join(OPENCODE_PLUGIN_PKG)
            .join("index.js");
        let before_lock = std::fs::read(&lock_path).unwrap();
        let m_lock = std::fs::metadata(&lock_path).unwrap().modified().unwrap();
        let m_plugin = std::fs::metadata(&plugin_js).unwrap().modified().unwrap();

        std::thread::sleep(std::time::Duration::from_millis(20));
        assert!(
            seed_opencode_deps(&home).unwrap(),
            "second seed reports seeded (fast path)"
        );
        assert_eq!(
            std::fs::read(&lock_path).unwrap(),
            before_lock,
            "second seed must not rewrite the lock"
        );
        assert_eq!(
            std::fs::metadata(&lock_path).unwrap().modified().unwrap(),
            m_lock,
            "second seed must not bump the lock mtime"
        );
        assert_eq!(
            std::fs::metadata(&plugin_js).unwrap().modified().unwrap(),
            m_plugin,
            "second seed must not touch node_modules"
        );
        std::env::remove_var("KUBEADP_OPENCODE_DEPS_DIR");
    }

    #[cfg(unix)]
    #[test]
    fn seed_removes_stale_temp_entries() {
        let _guard = lock_env();
        let t = tempfile::tempdir().unwrap();
        let src = make_shipped_tree(t.path());
        point_deps_dir(&src);
        let home = t.path().join("home");
        let cfg = config_dir_for(&home);
        std::fs::create_dir_all(&cfg).unwrap();
        // Half-installed temps a crashed seed would have left behind.
        let stale_file = cfg.join(format!("node_modules{SEED_TMP_MARKER}123-1"));
        std::fs::write(&stale_file, "junk").unwrap();
        let stale_dir = cfg.join(".opencode-seed.tmp-999-2");
        std::fs::create_dir_all(&stale_dir).unwrap();

        assert!(seed_opencode_deps(&home).unwrap());

        assert!(!stale_file.exists(), "stale temp file removed");
        assert!(!stale_dir.exists(), "stale temp dir removed");
        assert!(deps_are_complete(&cfg), "repaired complete");
        std::env::remove_var("KUBEADP_OPENCODE_DEPS_DIR");
    }

    #[cfg(unix)]
    #[test]
    fn seed_missing_shipped_dir_is_a_noop() {
        let _guard = lock_env();
        let t = tempfile::tempdir().unwrap();
        // Point at a path that does not exist.
        std::env::set_var("KUBEADP_OPENCODE_DEPS_DIR", t.path().join("does-not-exist"));
        let home = t.path().join("home");

        assert!(
            !seed_opencode_deps(&home).unwrap(),
            "missing shipped dir reports nothing-to-seed"
        );
        assert!(
            !config_dir_for(&home).exists(),
            "no config dir created when there is nothing to seed"
        );
        std::env::remove_var("KUBEADP_OPENCODE_DEPS_DIR");
    }

    #[cfg(unix)]
    #[test]
    fn seed_repairs_a_half_installed_tree() {
        let _guard = lock_env();
        let t = tempfile::tempdir().unwrap();
        let src = make_shipped_tree(t.path());
        point_deps_dir(&src);
        let home = t.path().join("home");
        let cfg = config_dir_for(&home);
        // Simulate opencode's killed install: node_modules exists but WITHOUT the
        // target plugin (a foreign package is present, and there is no lock yet).
        let foreign = cfg.join("node_modules").join("otherpkg");
        std::fs::create_dir_all(&foreign).unwrap();
        std::fs::write(foreign.join("index.js"), "leftover").unwrap();

        assert!(
            !deps_are_complete(&cfg),
            "precondition: half-installed tree is incomplete"
        );
        assert!(seed_opencode_deps(&home).unwrap());

        // The broken tree is replaced with the linked one: the target plugin is
        // present, links into the image tree, and the foreign leftover is gone
        // (whole-tree replace).
        let plugin = cfg.join("node_modules").join(OPENCODE_PLUGIN_PKG);
        assert!(plugin.is_dir());
        assert!(
            std::fs::symlink_metadata(&plugin)
                .unwrap()
                .file_type()
                .is_symlink(),
            "repaired tree links into the image"
        );
        assert!(!foreign.exists(), "broken tree replaced wholesale");
        // The lock was (re)written from the shipped lock, so it records the plugin.
        let lock = std::fs::read_to_string(cfg.join("package-lock.json")).unwrap();
        assert!(
            lock.contains("opencode-deps"),
            "lock refreshed from shipped: {lock}"
        );
        assert!(deps_are_complete(&cfg));
        std::env::remove_var("KUBEADP_OPENCODE_DEPS_DIR");
    }

    #[test]
    fn background_prepare_opencode_home_does_not_block_caller() {
        let dir = tempfile::tempdir().unwrap();
        let home = dir.path().join("home");
        std::fs::create_dir_all(&home).unwrap();
        let cfg = config_dir_for(&home);
        std::fs::create_dir_all(&cfg).unwrap();
        let lock_path = cfg.join(".opencode-seed.lock");
        let _guard = SeedLock::acquire(&lock_path).unwrap();

        let home_bg = home.clone();
        let handle = std::thread::spawn(move || prepare_opencode_home(&home_bg));
        // Caller returns immediately without waiting for the background thread.
        drop(_guard);
        handle.join().unwrap().unwrap();
        assert!(cfg.join("opencode.json").is_file());
    }

    #[cfg(unix)]
    #[test]
    fn opencode_plugin_ignores_child_subagent_sessions() {
        use std::os::unix::fs::PermissionsExt;
        use std::process::Command;

        let node_ok = Command::new("node")
            .arg("--version")
            .output()
            .is_ok_and(|o| o.status.success());
        if !node_ok {
            eprintln!("skipping opencode_plugin_ignores_child_subagent_sessions: node not found");
            return;
        }

        let dir = tempfile::tempdir().unwrap();
        let plugin_path = dir.path().join("plugin.mjs");
        std::fs::write(&plugin_path, plugin_js()).unwrap();

        let log_path = dir.path().join("calls.jsonl");
        let hook_bin = dir.path().join("fake-hook.sh");
        let hook_script = format!(
            "#!/bin/sh\nevent=\"$2\"\nif [ \"$event\" = \"transform\" ]; then cat >/dev/null; echo \"{{}}\"; exit 0; fi\nprintf '%s\\t' \"$event\" >> \"{0}\"\ncat >> \"{0}\"\nprintf '\\n' >> \"{0}\"\nif [ \"$event\" = \"turn-start\" ]; then echo \"<recalled-context>mem-1</recalled-context>\"; else echo \"{{}}\"; fi\n",
            log_path.display()
        );
        std::fs::write(&hook_bin, hook_script).unwrap();
        let mut perms = std::fs::metadata(&hook_bin).unwrap().permissions();
        perms.set_mode(0o755);
        std::fs::set_permissions(&hook_bin, perms).unwrap();

        let runner_path = dir.path().join("runner.mjs");
        let runner_js = format!(
            r#"import plugin from {plugin_url};
const hooks = new Map();
const getCalls = [];
const sessions = {{
  ses_root: {{ id: "ses_root" }},
  ses_child: {{ id: "ses_child", parentID: "ses_root" }},
}};
const histories = {{
  ses_root: [
    {{ type: "user", text: "main user prompt" }},
    {{ type: "assistant", content: [{{ type: "text", text: "main final answer" }}] }},
  ],
  ses_child: [
    {{ type: "user", text: "child task prompt" }},
    {{ type: "assistant", content: [{{ type: "text", text: "child task answer" }}] }},
  ],
}};
const ctx = {{
  session: {{
    hook: async (name, fn) => {{ hooks.set(name, fn); }},
    get: async ({{ sessionID }}) => {{
      getCalls.push(sessionID);
      if (sessionID === "ses_err") throw new Error("lookup failed");
      return sessions[sessionID] || null;
    }},
    context: async ({{ sessionID }}) => histories[sessionID] || [],
  }},
}};
await plugin.setup(ctx);
const onContext = hooks.get("context");
const onIdle = hooks.get("experimental.idle");

const rootInput = {{
  sessionID: "ses_root",
  messages: [{{ id: "m_root_1", role: "user", content: [{{ type: "text", text: "main user prompt" }}] }}],
}};
await onContext(rootInput);

const childInput = {{
  sessionID: "ses_child",
  messages: [{{ id: "m_child_1", role: "user", content: [{{ type: "text", text: "child task prompt" }}] }}],
}};
await onContext(childInput);
await onContext(childInput);
await onIdle({{ sessionID: "ses_child" }});

await onIdle({{ sessionID: "ses_root" }});

// Failing lookup must not block the context hook.
await onContext({{ sessionID: "ses_err", messages: [] }});

const childLookups = getCalls.filter((id) => id === "ses_child").length;
if (childLookups !== 1) {{
  throw new Error(`expected 1 get call for ses_child (cached), got ${{childLookups}}`);
}}
const rootText = JSON.stringify(rootInput.messages);
if (rootText.includes("mem-1")) {{
  throw new Error(`session memory must NOT be injected into the turn: ${{rootText}}`);
}}
"#,
            plugin_url =
                serde_json::to_string(&format!("file://{}", plugin_path.display())).unwrap()
        );
        std::fs::write(&runner_path, runner_js).unwrap();

        let status = Command::new("node")
            .arg(&runner_path)
            .env("KUBEADP_A2A_HOOK_BIN", &hook_bin)
            .status()
            .unwrap();
        assert!(status.success(), "node runner failed");

        let raw = std::fs::read_to_string(&log_path).unwrap();
        let lines: Vec<&str> = raw.lines().collect();
        assert_eq!(
            lines.len(),
            2,
            "expected exactly 1 turn-start and 1 turn-end, got:\n{raw}"
        );
        assert!(lines[0].starts_with("turn-start\t"));
        assert!(lines[0].contains("main user prompt"));
        assert!(!lines[0].contains("child task prompt"));
        assert!(lines[1].starts_with("turn-end\t"));
        assert!(lines[1].contains("main final answer"));
        assert!(!lines[1].contains("child task answer"));
    }
}
