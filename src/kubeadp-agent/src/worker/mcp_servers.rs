// Copyright Contributors to the kubeadp project

//! npm MCP servers preinstalled into the shared `/plugins` volume.
//!
//! The operator installs every `spec.mcpServers` package with the same
//! plugin-init init container that installs plugins (one npm install into the
//! shared emptyDir, read-only to the worker) and passes the server list to the
//! worker in [`MCP_SERVERS_ENV`] (a JSON array of `{name, package, args, env}`
//! objects, `package` being the bare npm package name). This module resolves
//! each package's `bin` entry from its installed `package.json` and turns the
//! server into the stdio command `node <entry> [args...]`.
//!
//! Each engine receives the servers in its own configuration format via the
//! helpers below, so one declaration on the Agent serves all three engines:
//! - opencode: `mcp.<name>` `{type: "local", command: [...], environment: {...}}`
//!   (merged by [`merge_opencode_into`], called from `prepare_opencode_home`)
//! - claude-code: `mcpServers.<name>` `{command: "node", args: [...], env: {...}}`
//!   (merged into the job's `--mcp-config` document by the engine)
//! - antigravity: `mcpServers.<name>` `{command: "node", args: [...], env: {...}}`
//!   (merged into `.gemini/config/mcp_config.json` by the home preparation)
//!
//! A server whose package is missing, unreadable or has no resolvable `bin`
//! entry is skipped with a warning — a broken server must never block an
//! engine. Prefer a shared HTTP MCP server when one is available: several
//! Agents then share one running server and no per-Agent install or process
//! is needed.

use std::collections::BTreeMap;
use std::path::{Path, PathBuf};

/// The environment variable carrying the Agent's MCP server list (set by the
/// operator; see the Go side `MCPServersEnvName`).
pub const MCP_SERVERS_ENV: &str = "KUBEADP_MCP_SERVERS";

/// The environment variable overriding the plugins base directory for tests
/// (production: `/plugins`, see the Go side `DefaultPluginsMountBase`).
const PLUGINS_DIR_ENV: &str = "KUBEADP_PLUGINS_DIR";

/// The default plugins base directory inside the worker container.
const DEFAULT_PLUGINS_DIR: &str = "/plugins";

/// One MCP server declared on the Agent.
#[derive(Debug, Clone, PartialEq, Eq, serde::Serialize, serde::Deserialize)]
pub struct MCPServer {
    /// The identifier engines list the server under.
    pub name: String,
    /// The bare npm package name (no version) — the directory the plugin-init
    /// container installed the package under.
    pub package: String,
    /// Arguments passed after the entry point (absent when empty).
    #[serde(default)]
    pub args: Vec<String>,
    /// Environment variables set for the server process (absent when empty).
    #[serde(default)]
    pub env: BTreeMap<String, String>,
}

/// Parses [`MCP_SERVERS_ENV`]. An unset variable yields an empty list; an
/// unparseable value degrades to an empty list with a warning (never fatal).
pub fn from_env() -> Vec<MCPServer> {
    match std::env::var(MCP_SERVERS_ENV) {
        Ok(raw) if !raw.trim().is_empty() => match serde_json::from_str::<Vec<MCPServer>>(&raw) {
            Ok(servers) => servers,
            Err(e) => {
                tracing::warn!(component = "mcp-servers", env = MCP_SERVERS_ENV, error = %e, action = "ignored", "ignoring unparseable MCP servers env");
                Vec::new()
            }
        },
        _ => Vec::new(),
    }
}

/// The directory the plugin-init container installs packages into
/// (`<plugins>/node_modules`).
pub fn plugins_node_modules() -> PathBuf {
    let base = std::env::var(PLUGINS_DIR_ENV)
        .ok()
        .filter(|v| !v.trim().is_empty())
        .unwrap_or_else(|| DEFAULT_PLUGINS_DIR.to_string());
    Path::new(&base).join("node_modules")
}

/// The last path segment of a (possibly scoped) npm package name:
/// `@org/server` → `server`, `server-fs` → `server-fs`.
fn package_base_name(package: &str) -> &str {
    package.rsplit('/').next().unwrap_or(package)
}

/// Resolves the absolute entry script of a server's npm package.
///
/// The `bin` field of the installed `package.json` decides the entry:
/// - a string bin: the entry of a bin named after the package's base name;
/// - an object bin: the entry whose key matches the server name, then the
///   package's base name, then the only entry when exactly one exists.
///
/// Returns `None` (with a warning) when the package directory, its
/// `package.json` or the entry point itself is missing, or no bin key can be
/// chosen — the caller skips the server.
pub fn resolve_entry(server: &MCPServer) -> Option<PathBuf> {
    let pkg_dir = plugins_node_modules().join(&server.package);
    let manifest = pkg_dir.join("package.json");
    let raw = match std::fs::read_to_string(&manifest) {
        Ok(raw) => raw,
        Err(e) => {
            tracing::warn!(
                component = "mcp-servers",
                server = %server.name,
                path = %manifest.display(),
                error = %e,
                action = "ignored",
                "skipping MCP server: cannot read package.json"
            );
            return None;
        }
    };
    let doc: serde_json::Value = match serde_json::from_str(&raw) {
        Ok(doc) => doc,
        Err(e) => {
            tracing::warn!(
                component = "mcp-servers",
                server = %server.name,
                path = %manifest.display(),
                error = %e,
                action = "ignored",
                "skipping MCP server: package.json is not valid JSON"
            );
            return None;
        }
    };
    let base = package_base_name(&server.package);
    let rel: Option<&str> = match doc.get("bin") {
        Some(serde_json::Value::String(s)) => Some(s.as_str()),
        Some(serde_json::Value::Object(map)) => {
            let pick = |key: &str| map.get(key).and_then(|v| v.as_str());
            // Prefer the server's name, then the package's base name; a
            // single-entry bin is unambiguous enough to take as-is, a
            // multi-entry bin with no matching key is skipped.
            pick(&server.name).or_else(|| pick(base)).or_else(|| {
                if map.len() == 1 {
                    map.values().next().and_then(|v| v.as_str())
                } else {
                    None
                }
            })
        }
        _ => None,
    };
    let Some(rel) = rel else {
        tracing::warn!(
            component = "mcp-servers",
            server = %server.name,
            package = %server.package,
            error = "package has no resolvable bin entry",
            action = "ignored",
            "skipping MCP server: package has no resolvable bin entry"
        );
        return None;
    };
    // Strip a leading "./" (npm bin entries are commonly written that way).
    let rel = rel.strip_prefix("./").unwrap_or(rel);
    let entry = pkg_dir.join(rel);
    if !entry.is_file() {
        tracing::warn!(
            component = "mcp-servers",
            path = %entry.display(),
            error = "entry point does not exist",
            action = "ignored",
            "skipping MCP server: entry point does not exist"
        );
        return None;
    }
    Some(entry)
}

/// The `node <entry> [args...]` command of a server, or `None` when the
/// package cannot be resolved (see [`resolve_entry`]).
pub fn command_for(server: &MCPServer) -> Option<Vec<String>> {
    let entry = resolve_entry(server)?;
    let mut command = vec!["node".to_string(), entry.to_string_lossy().into_owned()];
    command.extend(server.args.iter().cloned());
    Some(command)
}

/// The opencode `mcp` entries of the configured servers:
/// `{name: {type: "local", command: [...], environment: {...}}}`.
pub fn opencode_entries() -> serde_json::Map<String, serde_json::Value> {
    let mut out = serde_json::Map::new();
    for server in from_env() {
        let Some(command) = command_for(&server) else {
            continue;
        };
        let mut entry = serde_json::json!({ "type": "local", "command": command });
        if !server.env.is_empty() {
            entry["environment"] = serde_json::json!(server.env);
        }
        out.insert(server.name, entry);
    }
    out
}

/// Merges the configured servers into an opencode config document's `mcp`
/// object. Every existing entry is kept; a server only overwrites an existing
/// entry of the same name when the entry differs (the merge is idempotent).
/// Returns whether the document changed.
pub fn merge_opencode_into(doc: &mut serde_json::Value) -> bool {
    let entries = opencode_entries();
    if entries.is_empty() {
        return false;
    }
    let obj = match doc.as_object_mut() {
        Some(o) => o,
        None => {
            *doc = serde_json::json!({});
            doc.as_object_mut().expect("just set to an object")
        }
    };
    let mcp = obj.entry("mcp").or_insert_with(|| serde_json::json!({}));
    let servers = match mcp.as_object_mut() {
        Some(o) => o,
        None => {
            *mcp = serde_json::json!({});
            mcp.as_object_mut().expect("just set to an object")
        }
    };
    let mut changed = false;
    for (name, entry) in entries {
        if servers.get(&name) != Some(&entry) {
            servers.insert(name, entry);
            changed = true;
        }
    }
    changed
}

/// The `mcpServers` entries of the configured servers in the claude-code and
/// antigravity form: `{name: {command: "node", args: [...], env: {...}}}`.
pub fn stdio_entries() -> serde_json::Map<String, serde_json::Value> {
    let mut out = serde_json::Map::new();
    for server in from_env() {
        let Some(command) = command_for(&server) else {
            continue;
        };
        let args: Vec<String> = command.into_iter().skip(1).collect();
        let mut entry = serde_json::json!({ "command": "node", "args": args });
        if !server.env.is_empty() {
            entry["env"] = serde_json::json!(server.env);
        }
        out.insert(server.name, entry);
    }
    out
}

/// Merges the configured servers into a `{"mcpServers": {...}}` document (the
/// claude-code `--mcp-config` form and the antigravity `mcp_config.json`
/// form). Every existing entry is kept; a server only overwrites an existing
/// entry of the same name when the entry differs (idempotent). Returns
/// whether the document changed.
pub fn merge_stdio_into(doc: &mut serde_json::Value) -> bool {
    let entries = stdio_entries();
    if entries.is_empty() {
        return false;
    }
    let obj = match doc.as_object_mut() {
        Some(o) => o,
        None => {
            *doc = serde_json::json!({});
            doc.as_object_mut().expect("just set to an object")
        }
    };
    let servers = obj
        .entry("mcpServers")
        .or_insert_with(|| serde_json::json!({}));
    let servers = match servers.as_object_mut() {
        Some(o) => o,
        None => {
            *servers = serde_json::json!({});
            servers.as_object_mut().expect("just set to an object")
        }
    };
    let mut changed = false;
    for (name, entry) in entries {
        if servers.get(&name) != Some(&entry) {
            servers.insert(name, entry);
            changed = true;
        }
    }
    changed
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::test_env_lock;
    use std::fs;

    /// Sets `KUBEADP_PLUGINS_DIR` for the test and restores it on drop. All
    /// tests touching the env hold the crate-wide test env lock.
    struct PluginsDirGuard<'a> {
        _dir: &'a Path,
        prev: Option<String>,
    }

    impl<'a> PluginsDirGuard<'a> {
        fn set(dir: &'a Path) -> Self {
            let prev = std::env::var(PLUGINS_DIR_ENV).ok();
            std::env::set_var(PLUGINS_DIR_ENV, dir);
            Self { _dir: dir, prev }
        }
    }

    impl Drop for PluginsDirGuard<'_> {
        fn drop(&mut self) {
            match &self.prev {
                Some(v) => std::env::set_var(PLUGINS_DIR_ENV, v),
                None => std::env::remove_var(PLUGINS_DIR_ENV),
            }
        }
    }

    /// Sets [`MCP_SERVERS_ENV`] for the test and removes it again on drop.
    struct ServersEnvGuard;

    fn set_servers_env(json: &str) -> ServersEnvGuard {
        std::env::set_var(MCP_SERVERS_ENV, json);
        ServersEnvGuard
    }

    impl Drop for ServersEnvGuard {
        fn drop(&mut self) {
            std::env::remove_var(MCP_SERVERS_ENV);
        }
    }

    /// Installs a fake npm package with the given `bin` field under
    /// `<dir>/node_modules/<package>` and returns the guard pinning the
    /// plugins base to `dir`.
    fn install_package<'a>(
        dir: &'a Path,
        package: &str,
        bin: &str,
        entry: &str,
    ) -> PluginsDirGuard<'a> {
        let pkg = dir.join("node_modules").join(package);
        fs::create_dir_all(&pkg).unwrap();
        fs::write(
            pkg.join("package.json"),
            format!(r#"{{"name":"{package}","bin":{bin}}}"#),
        )
        .unwrap();
        let entry_path = pkg.join(entry.trim_start_matches("./"));
        fs::create_dir_all(entry_path.parent().unwrap()).unwrap();
        fs::write(&entry_path, "// entry").unwrap();
        PluginsDirGuard::set(dir)
    }

    #[test]
    fn from_env_is_empty_without_the_variable() {
        let _guard = test_env_lock();
        std::env::remove_var(MCP_SERVERS_ENV);
        assert!(from_env().is_empty());
    }

    #[test]
    fn from_env_parses_the_operator_payload() {
        let _guard = test_env_lock();
        let _env = set_servers_env(
            r#"[{"name":"fs","package":"server-fs","args":["/ws"],"env":{"A":"b"}}]"#,
        );
        let servers = from_env();
        assert_eq!(servers.len(), 1);
        assert_eq!(servers[0].name, "fs");
        assert_eq!(servers[0].package, "server-fs");
        assert_eq!(servers[0].args, vec!["/ws"]);
        assert_eq!(servers[0].env.get("A").map(String::as_str), Some("b"));
    }

    #[test]
    fn from_env_degrades_to_empty_on_bad_json() {
        let _guard = test_env_lock();
        let _env = set_servers_env("not-json");
        assert!(from_env().is_empty());
    }

    #[test]
    fn resolves_a_string_bin_entry() {
        let _guard = test_env_lock();
        let t = tempfile::tempdir().unwrap();
        let _plugins = install_package(t.path(), "server-fs", r#""./bin/cli.js""#, "bin/cli.js");
        let server = MCPServer {
            name: "fs".into(),
            package: "server-fs".into(),
            args: vec!["/ws".into()],
            env: BTreeMap::new(),
        };
        let command = command_for(&server).unwrap();
        assert_eq!(command[0], "node");
        assert!(command[1].ends_with("node_modules/server-fs/bin/cli.js"));
        assert_eq!(command[2], "/ws");
    }

    #[test]
    fn resolves_a_scoped_package() {
        let _guard = test_env_lock();
        let t = tempfile::tempdir().unwrap();
        let _plugins = install_package(
            t.path(),
            "@org/server-fs",
            r#"{"server-fs":"./run.js"}"#,
            "run.js",
        );
        let server = MCPServer {
            name: "fs".into(),
            package: "@org/server-fs".into(),
            args: vec![],
            env: BTreeMap::new(),
        };
        let command = command_for(&server).unwrap();
        assert!(command[1].ends_with("node_modules/@org/server-fs/run.js"));
    }

    #[test]
    fn object_bin_prefers_the_server_name_then_the_base_name() {
        let _guard = test_env_lock();
        let t = tempfile::tempdir().unwrap();
        let _plugins = install_package(
            t.path(),
            "multi",
            r#"{"other":"./o.js","multi":"./m.js"}"#,
            "m.js",
        );
        let server = MCPServer {
            name: "fs".into(),
            package: "multi".into(),
            args: vec![],
            env: BTreeMap::new(),
        };
        let command = command_for(&server).unwrap();
        assert!(command[1].ends_with("multi/m.js"), "{command:?}");
    }

    #[test]
    fn skips_a_missing_package() {
        let _guard = test_env_lock();
        let t = tempfile::tempdir().unwrap();
        let _plugins = PluginsDirGuard::set(t.path());
        let server = MCPServer {
            name: "fs".into(),
            package: "gone".into(),
            args: vec![],
            env: BTreeMap::new(),
        };
        assert!(command_for(&server).is_none());
    }

    #[test]
    fn skips_a_package_without_bin() {
        let _guard = test_env_lock();
        let t = tempfile::tempdir().unwrap();
        let pkg = t.path().join("node_modules").join("nobin");
        fs::create_dir_all(&pkg).unwrap();
        fs::write(pkg.join("package.json"), r#"{"name":"nobin"}"#).unwrap();
        let _plugins = PluginsDirGuard::set(t.path());
        let server = MCPServer {
            name: "fs".into(),
            package: "nobin".into(),
            args: vec![],
            env: BTreeMap::new(),
        };
        assert!(command_for(&server).is_none());
    }

    #[test]
    fn opencode_merge_writes_local_entries_with_environment() {
        let _guard = test_env_lock();
        let t = tempfile::tempdir().unwrap();
        let _plugins = install_package(t.path(), "server-fs", r#""./cli.js""#, "cli.js");
        let _env = set_servers_env(r#"[{"name":"fs","package":"server-fs","env":{"K":"V"}}]"#);
        let mut doc = serde_json::json!({"mcp": {"a2a": {"type": "local"}}});
        assert!(merge_opencode_into(&mut doc));
        assert_eq!(doc["mcp"]["a2a"], serde_json::json!({"type": "local"}));
        assert_eq!(doc["mcp"]["fs"]["type"], "local");
        assert_eq!(doc["mcp"]["fs"]["command"][0], "node");
        assert!(doc["mcp"]["fs"]["command"][1]
            .as_str()
            .unwrap()
            .ends_with("cli.js"));
        assert_eq!(
            doc["mcp"]["fs"]["environment"],
            serde_json::json!({"K": "V"})
        );
    }

    #[test]
    fn opencode_merge_is_idempotent_and_keeps_unknown_entries() {
        let _guard = test_env_lock();
        let t = tempfile::tempdir().unwrap();
        let _plugins = install_package(t.path(), "server-fs", r#""./cli.js""#, "cli.js");
        let _env = set_servers_env(r#"[{"name":"fs","package":"server-fs"}]"#);
        let mut doc = serde_json::json!({});
        assert!(merge_opencode_into(&mut doc));
        assert!(!merge_opencode_into(&mut doc));
        assert_eq!(doc["mcp"]["fs"]["command"].as_array().unwrap().len(), 2);
    }

    #[test]
    fn stdio_merge_writes_command_args_env() {
        let _guard = test_env_lock();
        let t = tempfile::tempdir().unwrap();
        let _plugins = install_package(t.path(), "server-fs", r#""./cli.js""#, "cli.js");
        let _env = set_servers_env(
            r#"[{"name":"fs","package":"server-fs","args":["--x"],"env":{"K":"V"}}]"#,
        );
        let mut doc = serde_json::json!({"mcpServers": {}});
        assert!(merge_stdio_into(&mut doc));
        assert_eq!(doc["mcpServers"]["fs"]["command"], "node");
        assert!(doc["mcpServers"]["fs"]["args"][0]
            .as_str()
            .unwrap()
            .ends_with("cli.js"));
        assert_eq!(doc["mcpServers"]["fs"]["args"][1], "--x");
        assert_eq!(
            doc["mcpServers"]["fs"]["env"],
            serde_json::json!({"K": "V"})
        );
    }

    #[test]
    fn stdio_merge_without_servers_changes_nothing() {
        let _guard = test_env_lock();
        std::env::remove_var(MCP_SERVERS_ENV);
        let mut doc = serde_json::json!({"mcpServers": {"a2a": {}}});
        assert!(!merge_stdio_into(&mut doc));
        assert_eq!(
            doc,
            serde_json::json!({"mcpServers": {"a2a": {}}}),
            "the document is left untouched"
        );
    }
}
