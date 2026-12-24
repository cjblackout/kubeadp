// Copyright Contributors to the kubeadp project

//! Per-run Kubernetes access credentials (`spec.access`).
//!
//! The operator issues a short-lived ServiceAccount token bound to a run and
//! delivers the payload to this daemon: embedded in the job start request and
//! in the session apply request (so the files exist before the process
//! starts), afterwards renewed over the dedicated `access-token` routes. This
//! module materializes the payload as a private per-run directory holding
//! `token`, `ca.crt` and a `kubeconfig` whose user entry uses `tokenFile`, so
//! kubectl and every client library read a renewed token by themselves -- no
//! restart of the pod, the daemon or the run.
//!
//! The sandbox mounts the DIRECTORY (not the files) read-only at the same
//! path, so a renewed token written by rename inside the directory becomes
//! visible to the run, and `KUBECONFIG` points at the kubeconfig inside it.
//! The token is never stored in the state database, never returned by an API
//! and never logged; the marker under the state root records only THAT a run
//! has access, so a pod roll can recreate the (wiped) runtime directory.

use std::fs;
use std::io;
use std::path::{Path, PathBuf};

use serde::Deserialize;

/// Environment variable pointing the run at the per-run kubeconfig.
pub const KUBECONFIG_ENV: &str = "KUBECONFIG";
/// Token payload file names inside a per-run access directory.
pub const TOKEN_FILE: &str = "token";
pub const CA_FILE: &str = "ca.crt";
pub const KUBECONFIG_FILE: &str = "kubeconfig";
/// Override for the runtime root (tests and unusual deployments).
const ACCESS_ROOT_ENV: &str = "KUBEADP_ACCESS_ROOT";
/// Default runtime root: a tmpfs mount (`emptyDir` with `Medium: Memory`)
/// provided by the operator at `/run/kubeadp-agent`.
const RUNTIME_ROOT: &str = "/run/kubeadp-agent";
/// Fallback when no tmpfs is available (never the workspace: the run could
/// read the token through its own file grants).
const TEMP_ROOT: &str = "kubeadp-agent-access";

/// The Kubernetes API token the operator delivers for one run.
///
/// Deserialized from the operator's payloads; never serialized back (the
/// token must not leave the daemon through any API response). The `Debug`
/// implementation hides the token so accident logs stay safe.
#[derive(Clone, Deserialize)]
pub struct AccessTokenPayload {
    pub token: String,
    pub expires_at: String,
    #[serde(default)]
    pub server: String,
    #[serde(default)]
    pub ca: String,
    #[serde(default)]
    pub namespace: String,
}

impl std::fmt::Debug for AccessTokenPayload {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("AccessTokenPayload")
            .field("expires_at", &self.expires_at)
            .field("server", &self.server)
            .field("ca", &self.ca)
            .field("namespace", &self.namespace)
            .field("token", &"[REDACTED]")
            .finish()
    }
}

/// The runtime root holding one directory per run.
///
/// Preference order: the `KUBEADP_ACCESS_ROOT` override (tests), the tmpfs at
/// `/run/kubeadp-agent`, a scratch directory under the system temp path (a
/// daemon without the tmpfs mount still works; the directory is 0700 and the
/// files 0600, and it is never inside the workspace).
pub fn access_root() -> PathBuf {
    if let Ok(root) = std::env::var(ACCESS_ROOT_ENV) {
        if !root.trim().is_empty() {
            return PathBuf::from(root);
        }
    }
    let run = PathBuf::from(RUNTIME_ROOT);
    if ensure_dir(&run).is_ok() && is_writable(&run) {
        return run;
    }
    std::env::temp_dir().join(TEMP_ROOT)
}

fn jobs_root() -> PathBuf {
    access_root().join("jobs")
}

fn sessions_root() -> PathBuf {
    access_root().join("sessions")
}

pub fn job_access_dir(job_id: &str) -> PathBuf {
    jobs_root().join(job_id)
}

pub fn session_access_dir(session_id: &str) -> PathBuf {
    sessions_root().join(session_id)
}

/// The state-root marker recording that a job has access (survives pod rolls
/// with the state, unlike the token files on the tmpfs).
fn job_marker_path(state_root: &Path, job_id: &str) -> PathBuf {
    state_root.join("access-marks").join("jobs").join(job_id)
}

fn ensure_dir(dir: &Path) -> io::Result<()> {
    if dir.exists() {
        return set_dir_mode(dir, 0o700);
    }
    let mut builder = fs::DirBuilder::new();
    builder.recursive(true);
    #[cfg(unix)]
    {
        use std::os::unix::fs::DirBuilderExt;
        builder.mode(0o700);
    }
    builder.create(dir)?;
    #[cfg(unix)]
    {
        set_dir_mode(dir, 0o700)?;
    }
    Ok(())
}

#[cfg(unix)]
fn set_dir_mode(dir: &Path, mode: u32) -> io::Result<()> {
    use std::os::unix::fs::PermissionsExt;
    fs::set_permissions(dir, fs::Permissions::from_mode(mode))
}

#[cfg(not(unix))]
fn set_dir_mode(_dir: &Path, _mode: u32) -> io::Result<()> {
    Ok(())
}

fn is_writable(dir: &Path) -> bool {
    let probe = dir.join(format!(".probe-{}", std::process::id()));
    match fs::write(&probe, b"") {
        Ok(()) => {
            let _ = fs::remove_file(&probe);
            true
        }
        Err(_) => false,
    }
}

/// Atomically replace a file inside `dir`: write to a temporary name in the
/// SAME directory, then rename over the destination. Runs observe the new
/// content through their read-only directory mount without reopening
/// anything.
fn write_file_atomic(dir: &Path, name: &str, content: &str) -> io::Result<()> {
    let tmp = dir.join(format!(".{}.tmp-{}", name, std::process::id()));
    fs::write(&tmp, content)?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        fs::set_permissions(&tmp, fs::Permissions::from_mode(0o600))?;
    }
    let dest = dir.join(name);
    match fs::rename(&tmp, &dest) {
        Ok(()) => Ok(()),
        Err(e) => {
            let _ = fs::remove_file(&tmp);
            Err(e)
        }
    }
}

fn kubeconfig_yaml(dir: &Path, payload: &AccessTokenPayload) -> String {
    let server = if payload.server.trim().is_empty() {
        "https://kubernetes.default.svc"
    } else {
        payload.server.trim()
    };
    let ca_block = if payload.ca.trim().is_empty() {
        String::new()
    } else {
        format!(
            "    certificate-authority: {}\n",
            dir.join(CA_FILE).display()
        )
    };
    format!(
        "apiVersion: v1\nkind: Config\nclusters:\n- name: cluster\n  cluster:\n    server: {}\n{}users:\n- name: run\n  user:\n    tokenFile: {}\ncontexts:\n- name: run\n  context:\n    cluster: cluster\n    user: run\ncurrent-context: run\n",
        server,
        ca_block,
        dir.join(TOKEN_FILE).display()
    )
}

fn write_run_files(dir: &Path, payload: &AccessTokenPayload) -> io::Result<()> {
    ensure_dir(dir)?;
    write_file_atomic(dir, TOKEN_FILE, &format!("{}\n", payload.token))?;
    if !payload.ca.trim().is_empty() {
        write_file_atomic(dir, CA_FILE, &payload.ca)?;
    } else {
        let _ = fs::remove_file(dir.join(CA_FILE));
    }
    write_file_atomic(dir, KUBECONFIG_FILE, &kubeconfig_yaml(dir, payload))?;
    Ok(())
}

/// Store the token payload for a job and mark the job as having access.
///
/// The marker goes down BEFORE the directory is considered ready: a run that
/// starts while the marker exists (pod roll recovery) expects the operator to
/// re-deliver the token after the boot change.
pub fn install_job(
    state_root: &Path,
    job_id: &str,
    payload: &AccessTokenPayload,
) -> io::Result<()> {
    write_run_files(&job_access_dir(job_id), payload)?;
    let marker = job_marker_path(state_root, job_id);
    if let Some(parent) = marker.parent() {
        fs::create_dir_all(parent)?;
    }
    fs::write(&marker, b"")?;
    Ok(())
}

/// Drop the job's access directory and marker (run ended, access revoked,
/// job deleted, or the job is unknown after a restart).
pub fn remove_job(state_root: &Path, job_id: &str) {
    let _ = fs::remove_dir_all(job_access_dir(job_id));
    let _ = fs::remove_file(job_marker_path(state_root, job_id));
}

/// The access directory of a job that SHOULD have access (marker present):
/// recreated after a pod roll wiped the tmpfs, `None` for runs without
/// access. The controller re-delivers the token after a boot change.
pub fn prepare_job_access(state_root: &Path, job_id: &str) -> Option<PathBuf> {
    if !job_marker_path(state_root, job_id).exists() {
        return None;
    }
    let dir = job_access_dir(job_id);
    ensure_dir(&dir).ok()?;
    Some(dir)
}

/// Create (or recreate) the empty access directory of a session with
/// `spec.access`. The token files arrive separately (apply payload or
/// `PUT /api/v1/sessions/{name}/access-token`).
pub fn ensure_session_dir(session_id: &str) -> io::Result<PathBuf> {
    let dir = session_access_dir(session_id);
    ensure_dir(&dir)?;
    Ok(dir)
}

/// Store the token payload for a session.
pub fn install_session(session_id: &str, payload: &AccessTokenPayload) -> io::Result<()> {
    write_run_files(&session_access_dir(session_id), payload)
}

/// Drop the session's access directory (session deleted or access revoked).
pub fn remove_session(session_id: &str) {
    let _ = fs::remove_dir_all(session_access_dir(session_id));
}

/// Remove job access for jobs that no longer exist or have finished.
/// Returns the number of cleaned runs.
pub fn sweep_jobs(state_root: &Path) -> usize {
    let marks = state_root.join("access-marks").join("jobs");
    let Ok(entries) = fs::read_dir(&marks) else {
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
            remove_job(state_root, &job_id);
            removed += 1;
        }
    }
    removed
}

/// Remove session access for sessions that are no longer known to the
/// supervisor. Returns the number of cleaned runs.
pub fn sweep_sessions(active: &std::collections::HashSet<String>) -> usize {
    let Ok(entries) = fs::read_dir(sessions_root()) else {
        return 0;
    };
    let mut removed = 0;
    for entry in entries.flatten() {
        let Some(session_id) = entry.file_name().to_str().map(|s| s.to_string()) else {
            continue;
        };
        if !active.contains(&session_id) {
            remove_session(&session_id);
            removed += 1;
        }
    }
    removed
}

/// Test-only lock guarding the process-global `KUBEADP_ACCESS_ROOT` env
/// switch (tests of the HTTP handlers set it to redirect the access root).
#[cfg(test)]
pub(crate) fn lock_access_root_env() -> std::sync::MutexGuard<'static, ()> {
    TEST_ENV_LOCK.lock().unwrap_or_else(|e| e.into_inner())
}

#[cfg(test)]
static TEST_ENV_LOCK: std::sync::Mutex<()> = std::sync::Mutex::new(());

#[cfg(test)]
mod tests {
    use super::*;

    static ENV_LOCK: std::sync::Mutex<()> = std::sync::Mutex::new(());

    fn with_access_root<T>(root: &Path, f: impl FnOnce() -> T) -> T {
        let _guard = ENV_LOCK.lock().unwrap();
        let previous = std::env::var(ACCESS_ROOT_ENV).ok();
        std::env::set_var(ACCESS_ROOT_ENV, root);
        let result = f();
        match previous {
            Some(value) => std::env::set_var(ACCESS_ROOT_ENV, value),
            None => std::env::remove_var(ACCESS_ROOT_ENV),
        }
        result
    }

    fn payload() -> AccessTokenPayload {
        AccessTokenPayload {
            token: "eyJhbGciOiJSUzI1NiJ9.test-token-value.signature".to_string(),
            expires_at: "2026-12-24T12:00:00Z".to_string(),
            server: "https://kubernetes.default.svc.cluster.local".to_string(),
            ca: "-----BEGIN CERTIFICATE-----\nCA\n-----END CERTIFICATE-----\n".to_string(),
            namespace: "team-a".to_string(),
        }
    }

    #[test]
    fn install_job_writes_files_with_private_modes() {
        let tmp = tempfile::tempdir().unwrap();
        let root = tmp.path().join("runtime");
        let state = tmp.path().join("state");
        with_access_root(&root, || {
            install_job(&state, "job-1", &payload()).unwrap();
            let dir = root.join("jobs").join("job-1");
            #[cfg(unix)]
            {
                use std::os::unix::fs::PermissionsExt;
                let mode = |p: &Path| fs::metadata(p).unwrap().permissions().mode() & 0o777;
                assert_eq!(mode(&dir), 0o700);
                assert_eq!(mode(&dir.join(TOKEN_FILE)), 0o600);
                assert_eq!(mode(&dir.join(KUBECONFIG_FILE)), 0o600);
            }
            assert!(state
                .join("access-marks")
                .join("jobs")
                .join("job-1")
                .exists());
            assert_eq!(
                fs::read_to_string(dir.join(TOKEN_FILE)).unwrap(),
                format!("{}\n", payload().token)
            );
        });
    }

    #[test]
    fn kubeconfig_uses_token_file_and_absolute_ca() {
        let tmp = tempfile::tempdir().unwrap();
        with_access_root(tmp.path(), || {
            let dir = job_access_dir("job-2");
            write_run_files(&dir, &payload()).unwrap();
            let kubeconfig = fs::read_to_string(dir.join(KUBECONFIG_FILE)).unwrap();
            assert!(kubeconfig.contains("server: https://kubernetes.default.svc.cluster.local"));
            assert!(kubeconfig.contains(&format!("tokenFile: {}", dir.join(TOKEN_FILE).display())));
            assert!(kubeconfig.contains(&format!(
                "certificate-authority: {}",
                dir.join(CA_FILE).display()
            )));
            assert!(kubeconfig.contains("current-context: run"));
            // No CA: the certificate-authority line is omitted.
            let bare = AccessTokenPayload {
                ca: String::new(),
                ..payload()
            };
            write_run_files(&dir, &bare).unwrap();
            let kubeconfig = fs::read_to_string(dir.join(KUBECONFIG_FILE)).unwrap();
            assert!(!kubeconfig.contains("certificate-authority"));
            assert!(!dir.join(CA_FILE).exists());
        });
    }

    #[test]
    fn renewal_replaces_files_by_rename_in_place() {
        let tmp = tempfile::tempdir().unwrap();
        let state = tmp.path().join("state");
        with_access_root(tmp.path().join("runtime").as_path(), || {
            install_job(&state, "job-3", &payload()).unwrap();
            let token_path = job_access_dir("job-3").join(TOKEN_FILE);
            let old = fs::read_to_string(&token_path).unwrap();
            let renewed = AccessTokenPayload {
                token: "eyJhbGciOiJSUzI1NiJ9.renewed-token.signature".to_string(),
                ..payload()
            };
            install_job(&state, "job-3", &renewed).unwrap();
            let new = fs::read_to_string(&token_path).unwrap();
            assert_ne!(old, new);
            assert!(new.contains("renewed-token"));
        });
    }

    #[test]
    fn remove_job_drops_directory_and_marker() {
        let tmp = tempfile::tempdir().unwrap();
        let state = tmp.path().join("state");
        with_access_root(tmp.path().join("runtime").as_path(), || {
            install_job(&state, "job-4", &payload()).unwrap();
            assert!(job_access_dir("job-4").exists());
            remove_job(&state, "job-4");
            assert!(!job_access_dir("job-4").exists());
            assert!(!state
                .join("access-marks")
                .join("jobs")
                .join("job-4")
                .exists());
        });
    }

    #[test]
    fn prepare_job_access_requires_marker_and_recreates_dir() {
        let tmp = tempfile::tempdir().unwrap();
        let state = tmp.path().join("state");
        with_access_root(tmp.path().join("runtime").as_path(), || {
            install_job(&state, "job-5", &payload()).unwrap();
            // A pod roll wipes the tmpfs; the marker recreates the directory.
            std::fs::remove_dir_all(job_access_dir("job-5")).unwrap();
            let dir = prepare_job_access(&state, "job-5").unwrap();
            assert!(dir.exists());
            // Without a marker there is no access.
            assert!(prepare_job_access(&state, "job-other").is_none());
        });
    }

    fn test_meta(
        job_id: &str,
        status: crate::core::job::JobStatus,
    ) -> crate::core::job::JobMetadata {
        use chrono::Utc;
        use std::path::PathBuf;
        crate::core::job::JobMetadata {
            job_id: job_id.to_string(),
            project: "p".to_string(),
            prompt: "p".to_string(),
            resolved_prompt: "p".to_string(),
            model: None,
            effort: None,
            sandbox: false,
            mode: "accept-edits".to_string(),
            add_dirs: vec![],
            print_timeout: None,
            created_at: Utc::now(),
            worktree_path: PathBuf::from("/workspace/wt"),
            branch: format!("agent-run/{job_id}"),
            base_ref: "main".to_string(),
            conversation_id: None,
            retry_count: 0,
            pid: Some(1),
            exit_code: None,
            status: Some(status),
            hindsight: None,
            auto_recall: None,
            auto_retain: None,
            hindsight_turn_sync: None,
            retry_prompt: None,
            read_only: false,
            external_worktree: false,
            pid_start_time: None,
            hindsight_bank: None,
            proxy: None,
            max_runtime: None,
            started_at: Some(Utc::now()),
            hindsight_query: None,
            sandbox_info: None,
            engine: None,
            finished_at: None,
            forked_from: None,
            continuation_count: 0,
        }
    }

    #[test]
    fn sweep_jobs_removes_finished_and_unknown_jobs() {
        use crate::core::job::{ensure_state_store, JobStatus};

        let tmp = tempfile::tempdir().unwrap();
        let state = tmp.path().join("state");
        ensure_state_store(&state).unwrap();
        with_access_root(tmp.path().join("runtime").as_path(), || {
            // Unknown job: cleaned.
            install_job(&state, "job-gone", &payload()).unwrap();
            // A finished job is cleaned, a running one is kept.
            test_meta("job-done", JobStatus::Done).save(&state).unwrap();
            install_job(&state, "job-done", &payload()).unwrap();
            test_meta("job-running", JobStatus::Running)
                .save(&state)
                .unwrap();
            install_job(&state, "job-running", &payload()).unwrap();

            assert_eq!(sweep_jobs(&state), 2);
            assert!(!job_access_dir("job-gone").exists());
            assert!(!job_access_dir("job-done").exists());
            assert!(job_access_dir("job-running").exists());
        });
    }

    #[test]
    fn session_dirs_and_sweep() {
        let tmp = tempfile::tempdir().unwrap();
        with_access_root(tmp.path(), || {
            ensure_session_dir("sess-1").unwrap();
            install_session("sess-1", &payload()).unwrap();
            ensure_session_dir("sess-2").unwrap();
            let active: std::collections::HashSet<String> =
                ["sess-1".to_string()].into_iter().collect();
            assert_eq!(sweep_sessions(&active), 1);
            assert!(session_access_dir("sess-1").exists());
            assert!(!session_access_dir("sess-2").exists());
            remove_session("sess-1");
            assert!(!session_access_dir("sess-1").exists());
        });
    }

    #[test]
    fn debug_output_hides_the_token() {
        let rendered = format!("{:?}", payload());
        assert!(!rendered.contains("test-token-value"));
        assert!(rendered.contains("[REDACTED]"));
    }
}
