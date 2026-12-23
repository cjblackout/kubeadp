//! Measured use of the two persistent volumes of an Agent.
//!
//! Local volumes do not enforce their requested size, so the operator needs the
//! real use to warn before the disk of a node fills up. A walk over a workspace
//! can take minutes; [`refresh`] therefore runs on a background thread and
//! [`latest`] only returns its last result.

use std::collections::BTreeMap;
use std::fs;
use std::os::unix::fs::MetadataExt;
use std::path::Path;
use std::sync::Mutex;
use std::time::Duration;

use serde_json::{json, Value};

use crate::core::config::Config;

/// Time between two measurements.
pub const MEASURE_INTERVAL: Duration = Duration::from_secs(3600);

/// Data that belongs to no engine (state database, job records, logs).
const BASE: &str = "base";

static LATEST: Mutex<Option<Value>> = Mutex::new(None);

/// The last measurement, or `None` before the first one is complete.
pub fn latest() -> Option<Value> {
    LATEST.lock().unwrap_or_else(|e| e.into_inner()).clone()
}

/// Measures both volumes and keeps the result for [`latest`]. Blocking.
pub fn refresh(config: &Config) {
    let data = measure(config);
    *LATEST.lock().unwrap_or_else(|e| e.into_inner()) = Some(data);
}

/// Starts the thread that measures at once and then every [`MEASURE_INTERVAL`].
pub fn spawn_timer(config: Config) -> std::io::Result<()> {
    std::thread::Builder::new()
        .name("storage-usage".to_string())
        .spawn(move || loop {
            refresh(&config);
            std::thread::sleep(MEASURE_INTERVAL);
        })
        .map(|_| ())
}

fn measure(config: &Config) -> Value {
    let mut engines = BTreeMap::new();
    let mut sessions = 0;
    let mut add = |path: &Path, bytes: u64| {
        *engines.entry(engine_of(path)).or_insert(0) += bytes;
        sessions += bytes;
    };
    walk(&config.state_root, &config.state_root, &mut add);
    if !config.sandbox_home.starts_with(&config.state_root) {
        walk(&config.sandbox_home, &config.sandbox_home, &mut add);
    }
    let mut workspace = 0;
    walk(
        &config.workspace_root,
        &config.workspace_root,
        &mut |_, bytes| workspace += bytes,
    );
    json!({
        "measured_at": chrono::Utc::now().to_rfc3339(),
        "volumes": {
            "sessions": { "used_bytes": sessions },
            "workspace": { "used_bytes": workspace },
        },
        "engines": engines,
        "total_bytes": sessions + workspace,
    })
}

/// Reports every regular file below `dir` with its path relative to `root` and
/// its size on disk. Symbolic links are not followed, unreadable entries and
/// files that vanish meanwhile are left out.
fn walk(root: &Path, dir: &Path, add: &mut dyn FnMut(&Path, u64)) {
    let Ok(entries) = fs::read_dir(dir) else {
        return;
    };
    for entry in entries.flatten() {
        let path = entry.path();
        let Ok(meta) = fs::symlink_metadata(&path) else {
            continue;
        };
        if meta.is_dir() {
            walk(root, &path, add);
        } else if meta.is_file() {
            add(
                path.strip_prefix(root).unwrap_or(&path),
                meta.blocks() * 512,
            );
        }
    }
}

/// The engine that owns a file of the sessions volume.
fn engine_of(path: &Path) -> &'static str {
    path.components()
        .find_map(|c| match c.as_os_str().to_str()? {
            "opencode" => Some("opencode"),
            ".gemini" => Some("antigravity"),
            ".claude" => Some("claude-code"),
            _ => None,
        })
        .unwrap_or(BASE)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn measures_volumes_and_engines_without_following_links() {
        let tmp = tempfile::tempdir().unwrap();
        // The name of the root itself must not count as an engine.
        let state = tmp.path().join("opencode");
        let workspace = tmp.path().join("workspace");
        let config = Config {
            state_root: state.clone(),
            workspace_root: workspace.clone(),
            sandbox_home: state.join("home"),
            ..Default::default()
        };
        let write = |path: &Path, len: usize| {
            fs::create_dir_all(path.parent().unwrap()).unwrap();
            fs::write(path, vec![1u8; len]).unwrap();
            fs::File::open(path).unwrap().sync_all().unwrap();
            fs::metadata(path).unwrap().blocks() * 512
        };
        let base = write(&state.join("state.sqlite"), 1000);
        let opencode = write(&state.join("job-data/a/data/opencode/opencode.db"), 9000);
        let antigravity = write(&state.join("home/.gemini/antigravity-cli/x.log"), 5000);
        let project = write(&workspace.join("projects/demo/file"), 4000);
        let outside = tmp.path().join("outside");
        write(&outside, 100_000);
        std::os::unix::fs::symlink(&outside, workspace.join("projects/demo/link")).unwrap();

        refresh(&config);
        let data = latest().unwrap();
        let sessions = base + opencode + antigravity;
        assert_eq!(data["volumes"]["sessions"]["used_bytes"], json!(sessions));
        assert_eq!(data["volumes"]["workspace"]["used_bytes"], json!(project));
        assert_eq!(data["total_bytes"], json!(sessions + project));
        assert_eq!(
            data["engines"],
            json!({"base": base, "opencode": opencode, "antigravity": antigravity})
        );
    }
}
