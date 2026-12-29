//! The NATIVE antigravity plugin carrying the A2A hook channel (design §7.14,
//! phase 2; verified live against antigravity 1.5.5). antigravity rejects Claude-format
//! plugins for hooks (a converted plugin's `PreInvocation` is dropped) and
//! rejects `--settings` hooks, so the plugin is native: a plugin ROOT with
//! `.antigravity-plugin/plugin.json` plus `hooks.json` AT THE PLUGIN ROOT,
//! flat handler lists (no Claude `matcher`/`hooks` nesting):
//!
//! ```json
//! {"a2a":{"PreInvocation":[{"type":"command","command":"<abs> a2a-hook pre-invocation"}],
//!         "PostInvocation":[...],"Stop":[...]}}
//! ```
//!
//! Hook commands run via `sh -c` with cwd = the plugin dir, so the binary
//! path is ABSOLUTE. Each hook reads the run's inbox from the environment
//! (`KUBEADP_A2A_INBOX_DIR`, set per run by the launcher): `PreInvocation`
//! injects before every model call (the `hook` channel), `PostInvocation`
//! re-enters the loop with `terminationBehavior: force_continue` and `Stop`
//! returns `{"decision":"continue",...}` (the antigravity `idle_turn` channel). The
//! worker installs the plugin (`antigravity plugin install <dir>`); it never touches
//! the user's other plugins.

use std::path::{Path, PathBuf};
use std::time::{Duration, SystemTime, UNIX_EPOCH};

/// Name of the plugin under the run state root (`<state_root>/a2a-plugin/`).
pub const PLUGIN_DIR_NAME: &str = "a2a-plugin";

/// The plugin name (also the `hooks.json` top-level key antigravity matches under).
pub const PLUGIN_NAME: &str = "a2a";

/// How long the worker waits for `antigravity plugin install` (best effort: the
/// plugin files stay on disk and the hook channel simply never fires until
/// it is installed).
pub const INSTALL_TIMEOUT: Duration = Duration::from_secs(30);

/// The hook command for one event: the absolute launcher binary path plus
/// the a2a-hook event name (sh -c runs hooks with cwd = the plugin dir, so
/// the path must be absolute).
pub fn hook_command(event: &str) -> String {
    let exe = crate::sandbox::find_launcher_exe();
    // N12: the path is interpolated into `sh -c` -- quoted, so a path with
    // spaces or shell metacharacters stays one word.
    format!(
        "{} a2a-hook {}",
        crate::sandbox::shell_quote(&exe.to_string_lossy()),
        event
    )
}

/// The plugin directory for a run state root: `<state_root>/a2a-plugin/`.
pub fn plugin_dir_for(state_root: &Path) -> PathBuf {
    state_root.join(PLUGIN_DIR_NAME)
}

/// The `hooks.json` document: the plugin name matched against flat handler
/// lists, one per event, each a single `command` handler. Pure (no I/O).
pub fn hooks_json() -> serde_json::Value {
    serde_json::json!({
        PLUGIN_NAME: {
            "PreInvocation": [
                { "type": "command", "command": hook_command("pre-invocation") }
            ],
            "PostInvocation": [
                { "type": "command", "command": hook_command("post-invocation") }
            ],
            "Stop": [
                { "type": "command", "command": hook_command("stop") }
            ],
        }
    })
}

/// The `plugin.json` manifest inside `.antigravity-plugin/`. Pure (no I/O).
pub fn plugin_json() -> serde_json::Value {
    serde_json::json!({
        "name": PLUGIN_NAME,
        "version": env!("CARGO_PKG_VERSION"),
    })
}

/// Writes the NATIVE antigravity plugin into `dir`:
/// `<dir>/.antigravity-plugin/plugin.json` plus `hooks.json` AT THE PLUGIN
/// ROOT (next to the manifest), with the flat handler-list structure above.
/// Idempotent: an identical rewrite leaves the files unchanged.
pub fn write_plugin(dir: &Path) -> Result<(), String> {
    let marker = dir.join(".antigravity-plugin");
    std::fs::create_dir_all(&marker)
        .map_err(|e| format!("failed to create {}: {e}", marker.display()))?;
    let manifest = marker.join("plugin.json");
    let manifest_json = serde_json::to_string_pretty(&plugin_json())
        .map_err(|e| format!("failed to serialize plugin.json: {e}"))?;
    write_if_changed(&manifest, &manifest_json)?;
    let hooks = dir.join("hooks.json");
    let hooks_json_str = serde_json::to_string_pretty(&hooks_json())
        .map_err(|e| format!("failed to serialize hooks.json: {e}"))?;
    write_if_changed(&hooks, &hooks_json_str)?;
    Ok(())
}

/// Writes `content` to `path` only when the current content differs (so an
/// identical rewrite never bumps the mtime), via a temp file and rename.
fn write_if_changed(path: &Path, content: &str) -> Result<(), String> {
    if let Ok(existing) = std::fs::read_to_string(path) {
        if existing == content {
            return Ok(());
        }
    }
    let tmp = path.with_extension(format!(
        "tmp-{}-{}-{}",
        std::process::id(),
        now_unix(),
        rand::random::<u32>()
    ));
    std::fs::write(&tmp, content.as_bytes())
        .map_err(|e| format!("failed to write {}: {e}", tmp.display()))?;
    std::fs::rename(&tmp, path).map_err(|e| {
        let _ = std::fs::remove_file(&tmp);
        format!("failed to publish {}: {e}", path.display())
    })
}

/// Installs the plugin for the worker's runs (the content is
/// run-independent -- each hook reads the run's inbox from the environment
/// -- so one install covers every run): writes it under
/// `<state_root>/a2a-plugin/` and runs `<antigravity> plugin install <dir>` with the
/// job's antigravity home (`HOME`). Best effort: a missing antigravity binary or a failed
/// install is an error for the caller to log (the hook channel then never
/// fires; `tool_result` still delivers) -- never aborts the worker.
pub fn install(
    state_root: &Path,
    antigravity_path: &Path,
    antigravity_home: &Path,
) -> Result<(), String> {
    let dir = plugin_dir_for(state_root);
    write_plugin(&dir)?;
    if !antigravity_path.is_file() {
        return Err(format!(
            "antigravity binary {} not found: the a2a plugin is written ({}) but not installed",
            antigravity_path.display(),
            dir.display()
        ));
    }
    let mut cmd = crate::core::program::engine_program(
        antigravity_path,
        antigravity_home,
        std::slice::from_ref(&dir),
    )
    .map_err(|e| format!("cannot start `antigravity plugin install`: {e}"))?;
    cmd.arg("plugin")
        .arg("install")
        .arg(&dir)
        .env("HOME", antigravity_home)
        .env_remove("ANTIGRAVITY_API_KEY")
        .stdin(std::process::Stdio::null())
        .stdout(std::process::Stdio::null())
        .stderr(std::process::Stdio::null());
    #[cfg(unix)]
    {
        use std::os::unix::process::CommandExt;
        // Put the child in its own process group so a timeout kills the entire
        // tree rather than leaving grandchildren alive.
        unsafe {
            cmd.pre_exec(|| {
                libc::setpgid(0, 0);
                Ok(())
            });
        }
    }
    let child = crate::core::spawn::spawn_command_tracked(&mut cmd, "antigravity plugin install")
        .map_err(|e| format!("failed to run `antigravity plugin install {dir:?}`: {e}"))?;
    match wait_with_timeout(child, INSTALL_TIMEOUT) {
        Ok(status) if status.success() => Ok(()),
        Ok(status) => Err(format!(
            "`antigravity plugin install` failed (exit {status}); the plugin is written at {}",
            dir.display()
        )),
        Err(_) => Err(format!(
            "`antigravity plugin install` timed out after {}s; the plugin is written at {}",
            INSTALL_TIMEOUT.as_secs(),
            dir.display()
        )),
    }
}

/// Unix seconds now (local: the plugin writer is not a2a-gated).
fn now_unix() -> u64 {
    SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|d| d.as_secs())
        .unwrap_or(0)
}

/// Kills a child's process group (falling back to the single PID) and reaps it.
fn kill_and_reap(child: &mut std::process::Child) {
    let pid = child.id();
    #[cfg(unix)]
    let _ = crate::core::commands::kill::send_signal(pid, "KILL");
    let _ = child.kill();
    let _ = child.wait();
}

/// Waits for `child` up to `timeout`, killing its process group and reaping it
/// on expiry or wait error.
fn wait_with_timeout(
    mut child: std::process::Child,
    timeout: Duration,
) -> Result<std::process::ExitStatus, ()> {
    let tracked = crate::core::reaper::TrackedChild::new(child.id());
    let deadline = std::time::Instant::now() + timeout;
    loop {
        let poll_status = match child.try_wait() {
            Ok(status) => status,
            Err(e) => match tracked.recover_echild(&e) {
                Some(status) => Some(status),
                None => {
                    kill_and_reap(&mut child);
                    return Err(());
                }
            },
        };
        if let Some(status) = poll_status {
            return Ok(status);
        }
        if std::time::Instant::now() >= deadline {
            kill_and_reap(&mut child);
            return Err(());
        }
        std::thread::sleep(Duration::from_millis(100));
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn hooks_json_structure_matches_the_design_exactly() {
        let v = hooks_json();
        // The plugin name is the ONLY top-level key, with flat handler lists
        // (no matcher/hooks nesting) for the three events.
        let obj = v.as_object().unwrap();
        assert_eq!(obj.len(), 1, "exactly one plugin entry: {v}");
        let a2a = obj.get(PLUGIN_NAME).unwrap().as_object().unwrap();
        assert_eq!(
            a2a.keys().cloned().collect::<Vec<_>>(),
            vec![
                "PreInvocation".to_string(),
                "PostInvocation".to_string(),
                "Stop".to_string()
            ],
            "flat handler lists for the three events: {v}"
        );
        // Each handler is a command handler carrying the ABSOLUTE binary path
        // (sh -c runs with cwd = the plugin dir) plus the a2a-hook event.
        for (event, key) in [
            ("pre-invocation", "PreInvocation"),
            ("post-invocation", "PostInvocation"),
            ("stop", "Stop"),
        ] {
            let handlers = a2a[key].as_array().unwrap();
            assert_eq!(handlers.len(), 1, "{key}: {v}");
            assert_eq!(handlers[0]["type"], "command", "{key}: {v}");
            let command = handlers[0]["command"].as_str().unwrap();
            // N12: the binary path is shell-quoted; the quoted path is absolute.
            let quoted = command
                .strip_suffix(&format!(" a2a-hook {event}"))
                .unwrap_or(command);
            assert!(
                quoted.starts_with('\'')
                    && quoted.ends_with('\'')
                    && quoted[1..quoted.len() - 1].starts_with('/'),
                "quoted absolute path: {command}"
            );
            assert_eq!(command, hook_command(event), "{key}: {v}");
            assert!(
                command.ends_with(&format!("a2a-hook {event}")),
                "{key}: {v}"
            );
        }
        // No Claude-format fields anywhere.
        let serialized = serde_json::to_string(&v).unwrap();
        assert!(!serialized.contains("hookSpecificOutput"));
        assert!(!serialized.contains("matcher"));
        assert!(!serialized.contains("additionalContext"));
    }

    #[test]
    fn write_plugin_creates_the_layout_and_is_idempotent() {
        let tmp = tempfile::tempdir().unwrap();
        let dir = tmp.path().join("a2a-plugin");
        write_plugin(&dir).unwrap();
        // The manifest lives inside .antigravity-plugin/, the hooks at the
        // plugin ROOT next to it.
        assert!(dir.join(".antigravity-plugin/plugin.json").is_file());
        assert!(dir.join("hooks.json").is_file());
        let parsed: serde_json::Value =
            serde_json::from_str(&std::fs::read_to_string(dir.join("hooks.json")).unwrap())
                .unwrap();
        assert_eq!(
            parsed,
            hooks_json(),
            "hooks.json structure exactly as designed"
        );
        let parsed: serde_json::Value = serde_json::from_str(
            &std::fs::read_to_string(dir.join(".antigravity-plugin/plugin.json")).unwrap(),
        )
        .unwrap();
        assert_eq!(parsed, plugin_json());
        // Idempotent: an identical rewrite leaves the files unchanged.
        let before = std::fs::read(dir.join("hooks.json")).unwrap();
        write_plugin(&dir).unwrap();
        assert_eq!(std::fs::read(dir.join("hooks.json")).unwrap(), before);
    }

    #[test]
    fn hook_command_uses_the_absolute_launcher_path() {
        let cmd = hook_command("pre-invocation");
        // N12: the binary path is shell-quoted inside the `sh -c` command;
        // the quoted path itself is absolute.
        let quoted = cmd
            .strip_suffix(" a2a-hook pre-invocation")
            .expect("suffix, got: {cmd}");
        assert!(
            quoted.starts_with('\'') && quoted.ends_with('\''),
            "quoted: {cmd}"
        );
        assert!(
            quoted[1..quoted.len() - 1].starts_with('/'),
            "absolute: {cmd}"
        );
        assert_eq!(
            plugin_dir_for(Path::new("/state")),
            PathBuf::from("/state/a2a-plugin")
        );
    }

    #[test]
    fn shell_quote_is_safe_for_hostile_paths() {
        // N12: a path with spaces or shell metacharacters stays ONE word.
        for hostile in [
            "/opt/my tools/agent-run",
            "/opt/agent;rm -rf /",
            "/opt/%(evil)/agent-run",
            "/opt/a'b/agent-run",
            "/opt/a`b`/agent-run",
        ] {
            let quoted = crate::sandbox::shell_quote(hostile);
            assert!(
                quoted.starts_with('\'') && quoted.ends_with('\''),
                "{hostile}"
            );
            // No unquoted metacharacter survives outside the quotes: the
            // only characters outside the leading/trailing quotes are the
            // escaped inner quote sequence.
            let inner = &quoted[1..quoted.len() - 1];
            if !hostile.contains('\'') {
                assert_eq!(inner, hostile, "{hostile}");
            }
        }
        assert_eq!(crate::sandbox::shell_quote("/opt/a'b"), "'/opt/a'\\''b'");
    }

    #[cfg(unix)]
    #[test]
    fn wait_with_timeout_kills_process_group_and_reaps_grandchild() {
        use std::os::unix::process::CommandExt;

        let tmp = tempfile::tempdir().unwrap();
        let pid_file = tmp.path().join("grandchild.pid");
        let script = tmp.path().join("spawn-grandchild.sh");
        crate::core::spawn::write_executable_script(
            &script,
            &format!(
                "#!/bin/sh\nsleep 60 &\necho $! > '{}'\nwait\n",
                pid_file.display()
            ),
        )
        .unwrap();

        let mut cmd = std::process::Command::new(&script);
        cmd.stdin(std::process::Stdio::null())
            .stdout(std::process::Stdio::null())
            .stderr(std::process::Stdio::null());
        unsafe {
            cmd.pre_exec(|| {
                libc::setpgid(0, 0);
                Ok(())
            });
        }
        let child =
            crate::core::spawn::spawn_command_tracked(&mut cmd, "spawn-grandchild").unwrap();
        let child_pid = child.id();

        // Wait until the grandchild PID is completely written before timing out:
        // the shell creates the file before it writes the number.
        let deadline = std::time::Instant::now() + Duration::from_secs(5);
        let grandchild_pid: u32 = loop {
            let text = std::fs::read_to_string(&pid_file).unwrap_or_default();
            if text.ends_with('\n') {
                break text.trim().parse().expect("valid grandchild pid");
            }
            assert!(
                std::time::Instant::now() < deadline,
                "grandchild pid was not written"
            );
            std::thread::sleep(Duration::from_millis(20));
        };

        let res = wait_with_timeout(child, Duration::from_millis(150));
        assert!(res.is_err(), "expected timeout error");

        // Both the child and its grandchild in the same process group must be gone.
        let check_deadline = std::time::Instant::now() + Duration::from_secs(2);
        while crate::core::job::is_pid_alive(grandchild_pid)
            && std::time::Instant::now() < check_deadline
        {
            std::thread::sleep(Duration::from_millis(20));
        }
        assert!(
            !crate::core::job::is_pid_alive(child_pid),
            "child {child_pid} still alive after timeout"
        );
        assert!(
            !crate::core::job::is_pid_alive(grandchild_pid),
            "grandchild {grandchild_pid} still alive after timeout"
        );
    }
}
