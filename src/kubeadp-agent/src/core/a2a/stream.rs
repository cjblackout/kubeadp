//! Daemon-side audit streaming to the operator audit sink (SPEC §7.15, M5).
//!
//! A background task wakes every [`AUDIT_STREAM_INTERVAL_SECS`], reads the
//! metadata-only [`crate::core::a2a::audit`] rows newer than a persistent
//! cursor and POSTs them as one batch to the operator audit sink
//! (`POST {KUBEADP_A2A_OPERATOR_URL}/api/v1/a2a/v1/audit`), authenticated with
//! the daemon's kubeadp-mesh ServiceAccount token — exactly the credential the
//! directory client uses (SPEC §8: `KUBEADP_A2A_SA_TOKEN_FILE`, falling back to
//! the pod's projected ServiceAccount token).
//!
//! # Best-effort by design
//!
//! Streaming loss NEVER blocks message delivery (SPEC §7.15): every failure is
//! swallowed after a log line and the cursor only advances when the operator
//! acknowledged the batch with a 2xx, so an outage simply replays the batch
//! later. Without an operator URL (or without a token) the task idles.
//!
//! # Cursor
//!
//! The cursor is the ordering key of the last streamed row
//! ([`crate::core::a2a::audit::AuditStreamCursor`]), persisted as JSON in
//! `<state_root>/a2a-audit-stream.json`. Rows are streamed in
//! `(timestamp, run_id, message_id, outcome)` order, so a batch that ends
//! mid-timestamp resumes without skipping rows.
//!
//! # Denial capture
//!
//! Policy enforcement refusals that never become audit rows (the §7.4
//! step 1/2 refusals of an *unverified* sender are logged, not audited) can be
//! handed to [`record_denial`]; the streamer drains that bounded in-process
//! ring into the next batch so the operator sees them (its Events + denial
//! metrics). Each denial row carries the refusal reason.

use std::collections::VecDeque;
use std::path::{Path, PathBuf};
use std::sync::{Mutex, OnceLock};
use std::time::Duration;

use super::audit::{AuditRow, AuditStore, AuditStreamCursor};
use super::client::{
    server_ca_certs, server_ca_path, A2A_CONNECT_TIMEOUT, A2A_OPERATOR_URL_ENV,
    A2A_REQUEST_TIMEOUT, A2A_SA_TOKEN_FILE_ENV, SA_TOKEN_PATH,
};

/// How often the streamer wakes to push a batch (SPEC §7.15: streaming is
/// best-effort, buffered; 15 s keeps the operator ring near-real-time).
pub const AUDIT_STREAM_INTERVAL_SECS: u64 = 15;
/// Maximum rows per batch (the operator refuses batches above its own cap).
pub const AUDIT_STREAM_BATCH_ROWS: usize = 500;
/// Maximum denial rows buffered between batches (bounded memory: the oldest
/// are dropped beyond this).
pub const AUDIT_STREAM_MAX_DENIALS: usize = 1000;

/// The cursor file under the state root.
const CURSOR_FILE: &str = "a2a-audit-stream.json";

/// The operator audit sink path (SPEC §7.15; the M2 control-plane routes are
/// mounted under `/api/v1` on the operator server).
const AUDIT_SINK_PATH: &str = "/api/v1/a2a/v1/audit";

/// One denial captured on this daemon (metadata only).
#[derive(Debug, Clone)]
struct DenialRow {
    timestamp: u64,
    from_agent_id: String,
    to_agent_id: String,
    reason: String,
}

/// The bounded in-process denial ring.
fn denials() -> &'static Mutex<VecDeque<DenialRow>> {
    static DENIALS: OnceLock<Mutex<VecDeque<DenialRow>>> = OnceLock::new();
    DENIALS.get_or_init(|| Mutex::new(VecDeque::new()))
}

/// Records one policy enforcement refusal on this daemon for the next audit
/// batch (SPEC §7.15: denials are streamed with a refusal reason; metadata
/// only, never message text). Best effort: the ring is bounded and the oldest
/// denials are dropped beyond [`AUDIT_STREAM_MAX_DENIALS`].
pub fn record_denial(reason: &str, from_agent_id: &str, to_agent_id: &str) {
    if !super::audit::is_audit_enabled() {
        return;
    }
    record_denial_inner(reason, from_agent_id, to_agent_id);
}

fn record_denial_inner(reason: &str, from_agent_id: &str, to_agent_id: &str) {
    if reason.is_empty() {
        return;
    }
    let mut guard = denials().lock().unwrap_or_else(|e| e.into_inner());
    guard.push_back(DenialRow {
        timestamp: super::inbox::now_unix(),
        from_agent_id: from_agent_id.to_string(),
        to_agent_id: to_agent_id.to_string(),
        reason: reason.to_string(),
    });
    while guard.len() > AUDIT_STREAM_MAX_DENIALS {
        guard.pop_front();
    }
}

/// Drains the denial ring (oldest first).
fn drain_denials() -> Vec<DenialRow> {
    let mut guard = denials().lock().unwrap_or_else(|e| e.into_inner());
    guard.drain(..).collect()
}

/// The mesh credential for the audit sink: the file named by
/// `KUBEADP_A2A_SA_TOKEN_FILE`, else the pod's projected ServiceAccount token
/// (same resolution as the directory client, SPEC §8). `None` when neither is
/// readable — the stream fails closed and retries next tick.
pub(crate) fn mesh_token() -> Option<String> {
    let path = std::env::var(A2A_SA_TOKEN_FILE_ENV)
        .ok()
        .map(|p| p.trim().to_string())
        .filter(|p| !p.is_empty())
        .unwrap_or_else(|| SA_TOKEN_PATH.to_string());
    std::fs::read_to_string(&path)
        .ok()
        .map(|t| t.trim().to_string())
        .filter(|t| !t.is_empty())
}

/// The operator base URL (`KUBEADP_A2A_OPERATOR_URL`), when configured.
fn operator_url() -> Option<String> {
    std::env::var(A2A_OPERATOR_URL_ENV)
        .ok()
        .map(|u| u.trim().trim_end_matches('/').to_string())
        .filter(|u| !u.is_empty())
}

/// The batch row shape: the daemon audit metadata serialized to the operator
/// schema (`internal/server/types.A2AAuditEntry`). The run id stays local
/// (the operator ring keys by message id + namespace).
#[derive(Debug, serde::Serialize)]
struct StreamRow<'a> {
    timestamp: u64,
    #[serde(rename = "fromAgentId")]
    from_agent_id: &'a str,
    #[serde(rename = "toAgentId")]
    to_agent_id: &'a str,
    #[serde(rename = "messageId")]
    message_id: &'a str,
    #[serde(rename = "jobsetId", skip_serializing_if = "Option::is_none")]
    jobset_id: Option<&'a str>,
    #[serde(rename = "messageSize", skip_serializing_if = "is_zero")]
    message_size: i64,
    #[serde(rename = "channel", skip_serializing_if = "Option::is_none")]
    channel: Option<&'a str>,
    #[serde(rename = "deliveredAt", skip_serializing_if = "Option::is_none")]
    delivered_at: Option<u64>,
    #[serde(rename = "injectedAt", skip_serializing_if = "Option::is_none")]
    injected_at: Option<u64>,
    outcome: &'a str,
    #[serde(rename = "reason", skip_serializing_if = "Option::is_none")]
    reason: Option<&'a str>,
}

fn is_zero(v: &i64) -> bool {
    *v == 0
}

fn stream_row(row: &AuditRow) -> StreamRow<'_> {
    StreamRow {
        timestamp: row.timestamp,
        from_agent_id: &row.from_agent_id,
        to_agent_id: &row.to_agent_id,
        message_id: &row.message_id,
        jobset_id: row.jobset_id.as_deref(),
        message_size: row.message_size,
        channel: row.channel.as_deref(),
        delivered_at: row.delivered_at,
        injected_at: row.injected_at,
        outcome: &row.outcome,
        reason: None,
    }
}

/// Spawns the audit streamer for the pod's state root on a background OS
/// thread: one pass at startup, then one per [`AUDIT_STREAM_INTERVAL_SECS`],
/// forever. Best effort — failures never block message delivery.
pub fn start_audit_stream_task(state_root: PathBuf) {
    if !super::audit::is_audit_enabled() {
        return;
    }
    let spawned = std::thread::Builder::new()
        .name("a2a-audit-stream".to_string())
        .spawn(move || loop {
            match stream_once(&state_root) {
                Ok(_) => crate::logging::succeeded("a2a:audit-stream"),
                Err(err) => crate::logging::fail_event(
                    tracing::Level::ERROR,
                    "a2a:audit-stream",
                    &crate::logging::FailureContext {
                        component: "a2a",
                        msg: "a2a audit stream error",
                        ..Default::default()
                    },
                    "retry",
                    &err.to_string(),
                ),
            }
            std::thread::sleep(Duration::from_secs(AUDIT_STREAM_INTERVAL_SECS));
        });
    if let Err(err) = spawned {
        tracing::error!(
            component = "a2a",
            error = %err,
            action = "degraded",
            "failed to spawn a2a audit streamer thread"
        );
    }
}

/// One streamer pass: pushes the rows newer than the persisted cursor (plus
/// drained denials) as one batch. Returns whether a batch was sent. Best
/// effort: without an operator URL or token it is a no-op success.
fn stream_once(state_root: &Path) -> Result<bool, String> {
    stream_once_with_enabled(state_root, super::audit::is_audit_enabled())
}

fn stream_once_with_enabled(state_root: &Path, enabled: bool) -> Result<bool, String> {
    if !enabled {
        return Ok(false);
    }
    let Some(base) = operator_url() else {
        return Ok(false);
    };
    let Some(token) = mesh_token() else {
        return Ok(false);
    };

    let cursor = load_cursor(state_root);
    let store = AuditStore::new(state_root);
    let rows = store.rows_since(&cursor, AUDIT_STREAM_BATCH_ROWS);
    let denial_rows = drain_denials();
    if rows.is_empty() && denial_rows.is_empty() {
        return Ok(false);
    }

    let mut batch: Vec<StreamRow<'_>> = rows.iter().map(stream_row).collect();
    for denial in &denial_rows {
        batch.push(StreamRow {
            timestamp: denial.timestamp,
            from_agent_id: &denial.from_agent_id,
            to_agent_id: &denial.to_agent_id,
            message_id: "",
            jobset_id: None,
            message_size: 0,
            channel: None,
            delivered_at: None,
            injected_at: None,
            outcome: "rejected",
            reason: Some(&denial.reason),
        });
    }
    let body = serde_json::to_string(&serde_json::json!({ "rows": batch }))
        .map_err(|e| format!("failed to serialize the audit batch: {e}"))?;

    post_batch(&base, &token, &body)?;

    if let Some(last) = rows.last() {
        save_cursor(
            state_root,
            &AuditStreamCursor {
                timestamp: last.timestamp,
                run_id: last.run_id.clone(),
                message_id: last.message_id.clone(),
                outcome: last.outcome.clone(),
            },
        );
    }
    Ok(true)
}

/// The shared blocking HTTP client (its internal runtime thread is built once;
/// the streamer is one dedicated OS thread, like the receive-side client).
fn http_client() -> Option<&'static reqwest::blocking::Client> {
    static CLIENT: OnceLock<Option<reqwest::blocking::Client>> = OnceLock::new();
    CLIENT
        .get_or_init(|| {
            let mut builder = reqwest::blocking::Client::builder();
            if let Some(path) = server_ca_path() {
                match server_ca_certs(&path) {
                    Ok(certs) => {
                        for cert in certs {
                            builder = builder.add_root_certificate(cert);
                        }
                    }
                    Err(e) => {
                        // Do not build a client that cannot talk to a TLS operator:
                        // reading/configuring the CA failed, so it would only fail
                        // the handshake. Log the reason once (the client is built
                        // once per process).
                        tracing::warn!(
                            component = "a2a",
                            error = %e,
                            action = "degraded",
                            "operator server CA unusable; audit stream disabled"
                        );
                        return None;
                    }
                }
            }
            builder
                .connect_timeout(A2A_CONNECT_TIMEOUT)
                .timeout(A2A_REQUEST_TIMEOUT)
                .build()
                .ok()
        })
        .as_ref()
}

/// POSTs one batch to the operator audit sink. Only a 2xx answer advances the
/// cursor; anything else is an error the caller logs (the batch replays).
fn post_batch(base: &str, token: &str, body: &str) -> Result<(), String> {
    let url = format!("{base}{AUDIT_SINK_PATH}");
    let client =
        http_client().ok_or_else(|| "failed to build the audit HTTP client".to_string())?;
    let resp = client
        .post(&url)
        .header("content-type", "application/json")
        .bearer_auth(token)
        .body(body.to_string())
        .send()
        .map_err(|e| format!("audit sink request to {url} failed: {e}"))?;
    if !resp.status().is_success() {
        let status = resp.status();
        let text = resp.text().unwrap_or_default();
        return Err(format!("audit sink {url} answered HTTP {status}: {text}"));
    }
    Ok(())
}

/// Loads the persisted cursor; a missing or corrupt file starts over (the
/// batch replays; the operator ring tolerates the duplicate rows).
fn load_cursor(state_root: &Path) -> AuditStreamCursor {
    let Ok(raw) = std::fs::read_to_string(state_root.join(CURSOR_FILE)) else {
        return AuditStreamCursor::start();
    };
    let Ok(value) = serde_json::from_str::<serde_json::Value>(&raw) else {
        return AuditStreamCursor::start();
    };
    AuditStreamCursor {
        timestamp: value.get("timestamp").and_then(|v| v.as_u64()).unwrap_or(0),
        run_id: value
            .get("runId")
            .and_then(|v| v.as_str())
            .unwrap_or_default()
            .to_string(),
        message_id: value
            .get("messageId")
            .and_then(|v| v.as_str())
            .unwrap_or_default()
            .to_string(),
        outcome: value
            .get("outcome")
            .and_then(|v| v.as_str())
            .unwrap_or_default()
            .to_string(),
    }
}

/// Persists the cursor (best effort: losing it replays a batch).
fn save_cursor(state_root: &Path, cursor: &AuditStreamCursor) {
    let raw = serde_json::json!({
        "timestamp": cursor.timestamp,
        "runId": cursor.run_id,
        "messageId": cursor.message_id,
        "outcome": cursor.outcome,
    });
    if let Ok(raw) = serde_json::to_string(&raw) {
        let _ = std::fs::write(state_root.join(CURSOR_FILE), raw);
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::a2a::audit::outcome;
    use std::io::{Read as _, Write};

    fn audit_row(ts: u64, run: &str, mid: &str, outcome_: &str) -> AuditRow {
        AuditRow {
            run_id: run.to_string(),
            message_id: mid.to_string(),
            from_agent_id: "sender".to_string(),
            to_agent_id: "receiver".to_string(),
            jobset_id: Some("jobset-1".to_string()),
            message_size: 64,
            channel: None,
            delivered_at: Some(ts),
            injected_at: None,
            outcome: outcome_.to_string(),
            timestamp: ts,
        }
    }

    fn tempdir() -> PathBuf {
        // unique per call: tests run in parallel and remove their directory
        static NEXT: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(0);
        let dir = std::env::temp_dir().join(format!(
            "a2a-stream-test-{}-{}-{}",
            std::process::id(),
            super::super::inbox::now_unix(),
            NEXT.fetch_add(1, std::sync::atomic::Ordering::Relaxed)
        ));
        std::fs::create_dir_all(&dir).unwrap();
        dir
    }

    fn find(hay: &[u8], needle: &[u8]) -> Option<usize> {
        hay.windows(needle.len()).position(|w| w == needle)
    }

    /// Reads one full HTTP request (headers + Content-Length body).
    fn read_request(stream: &mut std::net::TcpStream) -> Option<String> {
        let mut buf = Vec::new();
        let mut chunk = [0u8; 4096];
        loop {
            if let Some(pos) = find(&buf, b"\r\n\r\n") {
                let head = String::from_utf8_lossy(&buf[..pos]).to_string();
                let clen = head
                    .lines()
                    .find_map(|l| {
                        let (k, v) = l.split_once(':')?;
                        if k.trim().eq_ignore_ascii_case("content-length") {
                            v.trim().parse::<usize>().ok()
                        } else {
                            None
                        }
                    })
                    .unwrap_or(0);
                let total = pos + 4 + clen;
                while buf.len() < total {
                    let n = stream.read(&mut chunk).ok()?;
                    if n == 0 {
                        break;
                    }
                    buf.extend_from_slice(&chunk[..n]);
                }
                return Some(String::from_utf8_lossy(&buf[..total]).to_string());
            }
            let n = stream.read(&mut chunk).ok()?;
            if n == 0 {
                return None;
            }
            buf.extend_from_slice(&chunk[..n]);
        }
    }

    /// A fake operator: records every request (method, path, auth header,
    /// body) and answers with the given status.
    fn fake_operator(status: u16) -> (String, std::sync::Arc<Mutex<Vec<String>>>) {
        let listener = std::net::TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = listener.local_addr().unwrap();
        let requests = std::sync::Arc::new(Mutex::new(Vec::new()));
        let requests_cl = requests.clone();
        std::thread::spawn(move || {
            for stream in listener.incoming() {
                let mut stream = match stream {
                    Ok(s) => s,
                    Err(_) => break,
                };
                let requests = requests_cl.clone();
                std::thread::spawn(move || {
                    if let Some(req) = read_request(&mut stream) {
                        requests.lock().unwrap().push(req);
                    }
                    let resp = format!(
                        "HTTP/1.1 {status} TEST\r\nContent-Type: application/json\r\nContent-Length: 14\r\nConnection: close\r\n\r\n{{\"accepted\":1}}\r\n"
                    );
                    let _ = stream.write_all(resp.as_bytes());
                    let _ = stream.flush();
                });
            }
        });
        (format!("http://{addr}"), requests)
    }

    #[test]
    fn cursor_roundtrips_through_the_state_root() {
        let dir = tempdir();
        let cursor = AuditStreamCursor {
            timestamp: 1700,
            run_id: "run-a".to_string(),
            message_id: "m-1".to_string(),
            outcome: outcome::QUEUED.to_string(),
        };
        save_cursor(&dir, &cursor);
        assert_eq!(load_cursor(&dir), cursor);
        // A corrupt file starts over.
        std::fs::write(dir.join(CURSOR_FILE), "not json").unwrap();
        assert_eq!(load_cursor(&dir), AuditStreamCursor::start());
        std::fs::remove_dir_all(&dir).ok();
    }

    #[test]
    fn denial_ring_is_bounded_and_drained() {
        // The denial ring is process-global: serialize against the other
        // tests that drain it.
        let _g = crate::test_env_lock();
        denials().lock().unwrap().clear();
        for i in 0..(AUDIT_STREAM_MAX_DENIALS + 10) {
            record_denial_inner("policy_denied", "from", &format!("to-{i}"));
        }
        let drained = drain_denials();
        assert_eq!(drained.len(), AUDIT_STREAM_MAX_DENIALS);
        assert_eq!(drained[0].reason, "policy_denied");
        assert!(drained.last().unwrap().to_agent_id.starts_with("to-"));
        // Empty reasons are ignored.
        record_denial_inner("", "from", "to");
        assert!(drain_denials().is_empty());
    }

    #[test]
    fn stream_once_disabled_default_sends_nothing() {
        let dir = tempdir();
        assert!(!stream_once(&dir).unwrap());
    }

    #[test]
    fn stream_once_posts_rows_and_advances_the_cursor_on_2xx() {
        let dir = tempdir();
        let store = AuditStore::with_enabled(&dir, true);
        store
            .record(audit_row(1700, "run-a", "m-1", outcome::QUEUED))
            .unwrap();
        store
            .record(audit_row(1701, "run-a", "m-1", outcome::INJECTED))
            .unwrap();
        let (base, requests) = fake_operator(200);

        let _g = crate::test_env_lock();
        std::env::set_var(A2A_OPERATOR_URL_ENV, &base);
        let token_file = dir.join("token");
        std::fs::write(&token_file, " test-mesh-token \n").unwrap();
        std::env::set_var(A2A_SA_TOKEN_FILE_ENV, &token_file);

        let sent = stream_once_with_enabled(&dir, true).unwrap();
        assert!(sent, "a batch must be sent");

        let req = requests.lock().unwrap();
        assert_eq!(req.len(), 1, "one POST: {:?}", *req);
        assert!(
            req[0].starts_with("POST /api/v1/a2a/v1/audit "),
            "path: {}",
            req[0]
        );
        assert!(
            req[0].contains("authorization: Bearer test-mesh-token"),
            "mesh bearer auth: {}",
            req[0]
        );
        assert!(
            req[0].contains("\"fromAgentId\":\"sender\""),
            "body: {}",
            req[0]
        );
        assert!(
            req[0].contains("\"outcome\":\"injected\""),
            "body: {}",
            req[0]
        );
        assert!(!req[0].contains("\"runId\""), "no run id leak: {}", req[0]);
        drop(req);

        // The cursor advanced to the LAST row: a re-run sends nothing.
        let cursor = load_cursor(&dir);
        assert_eq!(cursor.message_id, "m-1");
        assert_eq!(cursor.outcome, outcome::INJECTED);
        assert!(!stream_once(&dir).unwrap(), "nothing new to stream");

        std::env::remove_var(A2A_OPERATOR_URL_ENV);
        std::env::remove_var(A2A_SA_TOKEN_FILE_ENV);
        std::fs::remove_dir_all(&dir).ok();
    }

    #[test]
    fn stream_once_keeps_the_cursor_on_a_failed_batch() {
        let dir = tempdir();
        let store = AuditStore::with_enabled(&dir, true);
        store
            .record(audit_row(1700, "run-a", "m-1", outcome::REJECTED))
            .unwrap();
        let (base, requests) = fake_operator(503);

        let _g = crate::test_env_lock();
        std::env::set_var(A2A_OPERATOR_URL_ENV, &base);
        let token_file = dir.join("token");
        std::fs::write(&token_file, "test-mesh-token").unwrap();
        std::env::set_var(A2A_SA_TOKEN_FILE_ENV, &token_file);

        let err = stream_once_with_enabled(&dir, true).unwrap_err();
        assert!(err.contains("503"), "error names the status: {err}");
        assert_eq!(
            load_cursor(&dir),
            AuditStreamCursor::start(),
            "a failed batch never advances the cursor"
        );
        assert_eq!(requests.lock().unwrap().len(), 1);

        std::env::remove_var(A2A_OPERATOR_URL_ENV);
        std::env::remove_var(A2A_SA_TOKEN_FILE_ENV);
        std::fs::remove_dir_all(&dir).ok();
    }

    #[test]
    fn stream_once_idles_without_operator_url_or_token() {
        let dir = tempdir();
        let _g = crate::test_env_lock();
        // No mesh token anywhere (a nonexistent token file, so this stays
        // deterministic even on an in-cluster runner with a projected
        // ServiceAccount token at the fallback path).
        std::env::set_var(
            A2A_SA_TOKEN_FILE_ENV,
            dir.join("no-such-token-file").display().to_string(),
        );
        // No operator URL: idle success.
        assert!(!stream_once(&dir).unwrap());
        // Operator URL but no token: fail closed, idle.
        std::env::set_var(A2A_OPERATOR_URL_ENV, "http://127.0.0.1:1");
        assert!(!stream_once(&dir).unwrap());
        std::env::remove_var(A2A_OPERATOR_URL_ENV);
        std::env::remove_var(A2A_SA_TOKEN_FILE_ENV);
        std::fs::remove_dir_all(&dir).ok();
    }

    #[test]
    fn stream_once_includes_drained_denials() {
        let dir = tempdir();
        let (base, requests) = fake_operator(200);
        denials().lock().unwrap().clear();
        record_denial_inner("no_shared_jobset", "sender", "receiver");

        let _g = crate::test_env_lock();
        std::env::set_var(A2A_OPERATOR_URL_ENV, &base);
        let token_file = dir.join("token");
        std::fs::write(&token_file, "test-mesh-token").unwrap();
        std::env::set_var(A2A_SA_TOKEN_FILE_ENV, &token_file);

        assert!(stream_once_with_enabled(&dir, true).unwrap());
        let req = requests.lock().unwrap();
        assert_eq!(req.len(), 1);
        assert!(
            req[0].contains("\"reason\":\"no_shared_jobset\""),
            "denial streamed with its reason: {}",
            req[0]
        );
        assert!(
            req[0].contains("\"outcome\":\"rejected\""),
            "body: {}",
            req[0]
        );
        drop(req);

        std::env::remove_var(A2A_OPERATOR_URL_ENV);
        std::env::remove_var(A2A_SA_TOKEN_FILE_ENV);
        std::fs::remove_dir_all(&dir).ok();
    }
}
