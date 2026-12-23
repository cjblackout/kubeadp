//! Storage usage measurement for the worker's two persistent volumes.
//!
//! The worker keeps per-job state and the engine homes on the sessions volume
//! (`state_root`, which also contains the sandbox HOME) and project checkouts on
//! the workspace volume (`workspace_root`). Both grow without bound in
//! production, so the operator needs to know how much of each volume is actually
//! used -- in total, per engine, and per job -- to warn before a local-path
//! claim (which does not enforce its requested size) fills up.
//!
//! Measurement walks the two roots, sums the file blocks (`st_blocks`, the real
//! on-disk size; falls back to `st_size` when the block count is not
//! available), and never follows symbolic links. It is throttled to at most one
//! full walk per hour and is always run off the async threads by its callers
//! (see [`throttled`]).

use std::collections::BTreeMap;
use std::fs;
use std::path::Path;
use std::sync::{Mutex, OnceLock};
use std::time::{Duration, Instant};

use serde_json::{json, Value};

use crate::core::config::Config;

/// How often a full walk of the two volumes is performed. A measurement
/// younger than this is served from the in-memory cache.
pub const MEASURE_INTERVAL: Duration = Duration::from_secs(3600);

/// Engine label for the volume's own state (state database, job records, job
/// logs, per-job data) -- anything not owned by a specific engine.
pub const ENGINE_BASE: &str = "base";

/// A cached measurement of both volumes, taken at [`Cache::at`].
struct Cache {
    at: Instant,
    data: Value,
}

static CACHE: OnceLock<Mutex<Option<Cache>>> = OnceLock::new();

/// Sum of `used_bytes` across the sessions and workspace volumes.
pub fn total_used_bytes(data: &Value) -> u64 {
    let mut total = 0;
    if let Some(vols) = data.get("volumes").and_then(Value::as_object) {
        for vol in vols.values() {
            total =
                total.saturating_add(vol.get("used_bytes").and_then(Value::as_u64).unwrap_or(0));
        }
    }
    total
}

/// Measure storage at most once per [`MEASURE_INTERVAL`]. Within the window the
/// cached result is returned; otherwise the filesystem is walked and the cache
/// is refreshed. Safe to call repeatedly; run it on a blocking thread.
pub fn throttled(config: &Config) -> Value {
    let cache = CACHE.get_or_init(|| Mutex::new(None));
    let mut guard = cache.lock().unwrap_or_else(|e| e.into_inner());
    if let Some(c) = guard.as_ref() {
        if c.at.elapsed() < MEASURE_INTERVAL {
            return c.data.clone();
        }
    }
    let data = measure(config);
    *guard = Some(Cache {
        at: Instant::now(),
        data: data.clone(),
    });
    data
}

/// Discard the cached measurement so the next [`throttled`] call re-walks the
/// filesystem. Used by tests.
#[doc(hidden)]
pub fn reset_for_test() {
    if let Some(cache) = CACHE.get() {
        *cache.lock().unwrap_or_else(|e| e.into_inner()) = None;
    }
}

/// Walk both volumes and build the storage report.
///
/// `sessions.used_bytes` is the block sum of everything under `state_root`
/// (the sessions-volume root, which also contains the sandbox HOME and therefore
/// the engine homes and the per-job data directories). `workspace.used_bytes`
/// is the block sum under `workspace_root`. `engines` breaks the sessions bytes
/// down by engine home plus `base` for the rest; `jobs` breaks the per-job data
/// directories (`job-data/<id>`) down by job.
pub fn measure(config: &Config) -> Value {
    let mut engines: BTreeMap<String, u64> = BTreeMap::new();
    let mut jobs: BTreeMap<String, u64> = BTreeMap::new();
    let mut sessions_used: u64 = 0;
    let mut workspace_used: u64 = 0;

    // The sessions volume is the PVC mounted at `state_root`; in production the
    // sandbox HOME (and therefore the engine homes) lives under it, so walking
    // `state_root` captures the whole sessions volume. If the HOME is configured
    // elsewhere, walk it too so engine data is not missed.
    if config.state_root.exists() {
        walk(
            &config.state_root,
            true,
            &mut engines,
            &mut jobs,
            &mut sessions_used,
        );
    }
    let home_outside_state = config.sandbox_home.starts_with(&config.state_root).is_err()
        && config.sandbox_home.exists();
    if home_outside_state {
        walk(
            &config.sandbox_home,
            true,
            &mut engines,
            &mut jobs,
            &mut sessions_used,
        );
    }
    if config.workspace_root.exists() {
        walk(
            &config.workspace_root,
            false,
            &mut engines,
            &mut jobs,
            &mut workspace_used,
        );
    }

    let attributed: u64 = engines.values().sum();
    engines.insert(
        ENGINE_BASE.to_string(),
        sessions_used.saturating_sub(attributed),
    );

    let mut engines_out = serde_json::Map::new();
    for (name, bytes) in engines {
        engines_out.insert(name, json!(bytes));
    }
    let mut jobs_out = serde_json::Map::new();
    for (id, bytes) in jobs {
        jobs_out.insert(id, json!(bytes));
    }

    json!({
        "measured_at": chrono::Utc::now().to_rfc3339(),
        "volumes": {
            "sessions": { "used_bytes": sessions_used },
            "workspace": { "used_bytes": workspace_used },
        },
        "engines": engines_out,
        "jobs": jobs_out,
        "total_bytes": sessions_used.saturating_add(workspace_used),
    })
}

/// Recursively sum the file blocks under `path`. When `classify` (the sessions
/// volume) is set, each file is also attributed to its engine and, when under
/// `job-data/<id>`, to that job. Symlinks are never followed.
fn walk(
    path: &Path,
    classify: bool,
    engines: &mut BTreeMap<String, u64>,
    jobs: &mut BTreeMap<String, u64>,
    total: &mut u64,
) {
    let entries = match fs::read_dir(path) {
        Ok(e) => e,
        Err(_) => return,
    };
    for entry in entries.flatten() {
        let file = entry.path();
        let file_type = match entry.file_type() {
            Ok(ft) => ft,
            Err(_) => continue,
        };
        // Never follow symlinks: a symlink to a file contributes nothing and a
        // symlink to a directory is not recursed into.
        if file_type.is_symlink() {
            continue;
        }
        let meta = match entry.metadata() {
            Ok(m) => m,
            Err(_) => continue,
        };
        if meta.is_file() {
            let bytes = file_blocks(&meta);
            *total = total.saturating_add(bytes);
            if classify {
                attribute(path, &file, bytes, engines, jobs);
            }
        } else if file_type.is_dir() {
            walk(&file, classify, engines, jobs, total);
        }
    }
}

/// Attribute `bytes` at `file` to its engine and, when the file lives under
/// `job-data/<id>/`, to that job (per-job data directories are the single
/// source of per-job attribution).
fn attribute(
    _root: &Path,
    file: &Path,
    bytes: u64,
    engines: &mut BTreeMap<String, u64>,
    jobs: &mut BTreeMap<String, u64>,
) {
    let mut components = file.components().peekable();
    while let Some(comp) = components.next() {
        match comp.as_os_str().to_str() {
            Some("job-data") => {
                if let Some(job_id) = components.next() {
                    let id = job_id.as_os_str().to_string_lossy().to_string();
                    *jobs.entry(id).or_insert(0) += bytes;
                    return;
                }
                break;
            }
            Some("opencode") => {
                *engines.entry("opencode".to_string()).or_insert(0) += bytes;
                return;
            }
            Some("antigravity-cli") => {
                *engines.entry("antigravity".to_string()).or_insert(0) += bytes;
                return;
            }
            Some(".claude") => {
                *engines.entry("claude-code".to_string()).or_insert(0) += bytes;
                return;
            }
            _ => {}
        }
    }
}

/// Real disk usage of a file: `st_blocks * 512`, or the apparent size when the
/// block count is unavailable.
fn file_blocks(meta: &fs::Metadata) -> u64 {
    #[cfg(target_os = "linux")]
    {
        use std::os::unix::fs::MetadataExt;
        let blocks = meta.blocks();
        if blocks > 0 {
            return blocks * 512;
        }
    }
    meta.len()
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::fs;
    use tempfile::tempdir;

    fn test_config(state_root: &Path, workspace_root: &Path, sandbox_home: &Path) -> Config {
        let mut c = Config::default();
        c.state_root = state_root.to_path_buf();
        c.workspace_root = workspace_root.to_path_buf();
        c.sandbox_home = sandbox_home.to_path_buf();
        c
    }

    #[test]
    fn measures_total_per_engine_and_per_job_without_following_links() {
        let tmp = tempdir().unwrap();
        let root = tmp.path();
        let state_root = root.join("state");
        let workspace_root = root.join("workspace");
        let sandbox_home = state_root.join("home");
        let config = test_config(&state_root, &workspace_root, &sandbox_home);

        // Sessions volume: state db + per-job opencode data + Antigravity log.
        fs::create_dir_all(state_root.join("job-data/job-1/data/opencode")).unwrap();
        fs::write(state_root.join("state.sqlite"), vec![0u8; 1000]).unwrap();
        fs::write(
            state_root.join("job-data/job-1/data/opencode/opencode.db"),
            vec![0u8; 2000],
        )
        .unwrap();
        fs::create_dir_all(sandbox_home.join(".gemini/antigravity-cli")).unwrap();
        fs::write(
            sandbox_home.join(".gemini/antigravity-cli/remote-control.log"),
            vec![0u8; 3000],
        )
        .unwrap();

        // Workspace volume: a project checkout file.
        fs::create_dir_all(workspace_root.join("projects/demo")).unwrap();
        fs::write(
            workspace_root.join("projects/demo/file.txt"),
            vec![0u8; 4000],
        )
        .unwrap();

        // A symlink must NOT be followed (it points to a large file outside).
        let outside = root.join("outside.txt");
        fs::write(&outside, vec![0u8; 99999]).unwrap();
        let link = workspace_root.join("projects/demo/link.txt");
        #[cfg(unix)]
        std::os::unix::fs::symlink(&outside, &link).unwrap();

        // Expected on-disk sizes use the same block accounting the measurement
        // does (st_blocks, not the apparent write size).
        let b = |p: &Path| file_blocks(&fs::metadata(p).unwrap());
        let state_db = b(&state_root.join("state.sqlite"));
        let job_oc_db = b(&state_root.join("job-data/job-1/data/opencode/opencode.db"));
        let agy_log = b(&sandbox_home.join(".gemini/antigravity-cli/remote-control.log"));
        let ws_file = b(&workspace_root.join("projects/demo/file.txt"));

        let data = measure(&config);
        let vols = data["volumes"].as_object().unwrap();
        assert_eq!(
            vols["sessions"]["used_bytes"].as_u64(),
            Some(state_db + job_oc_db + agy_log)
        );
        assert_eq!(vols["workspace"]["used_bytes"].as_u64(), Some(ws_file));
        assert_eq!(
            data["total_bytes"].as_u64(),
            Some(state_db + job_oc_db + agy_log + ws_file)
        );

        // Per-engine: opencode (job db), antigravity (its log), base (state db).
        let engines = data["engines"].as_object().unwrap();
        assert_eq!(engines["opencode"].as_u64(), Some(job_oc_db));
        assert_eq!(engines["antigravity"].as_u64(), Some(agy_log));
        assert_eq!(engines["base"].as_u64(), Some(state_db));

        // Per-job: job-1 = its opencode.db block size.
        let jobs = data["jobs"].as_object().unwrap();
        assert_eq!(jobs["job-1"].as_u64(), Some(job_oc_db));
    }

    #[test]
    fn total_used_bytes_sums_volumes() {
        let data = json!({ "volumes": { "sessions": { "used_bytes": 10 }, "workspace": { "used_bytes": 5 } } });
        assert_eq!(total_used_bytes(&data), 15);
    }
}
