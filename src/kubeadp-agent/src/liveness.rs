// Copyright Contributors to the kubeadp project

//! Dedicated liveness endpoint for the agent daemon.
//!
//! The main tokio runtime serves the whole API, and under heavy job load its
//! worker threads can sit inside blocking calls (SQLite state access, /proc
//! reads) for longer than a liveness probe timeout. An in-runtime `/healthz`
//! then stops answering although the process is fine, and kubelet restarts
//! the container, killing the running jobs.
//!
//! This module therefore listens on its own port from a dedicated OS thread
//! that runs its own single-threaded tokio runtime. The handler takes no
//! lock, reads no file and no database, and is not queued behind any other
//! request: it only checks a [`Heartbeat`] that a task on the *main* runtime
//! updates periodically. While the main runtime makes any progress the
//! heartbeat stays fresh, so a merely busy daemon answers 200; only a main
//! runtime that stops making progress goes stale and is reported as 503.
//!
//! Before the first tick the route answers 503 `not_ready`, which keeps the
//! startup-probe gate working: the startup probe targets this endpoint, and
//! it only passes once the main runtime has started and ticked.

use std::net::SocketAddr;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::Arc;
use std::time::Duration;

/// Cadence of the heartbeat task on the main runtime.
pub const TICK_INTERVAL: Duration = Duration::from_secs(5);

/// Maximum age the liveness route tolerates before it reports failure.
///
/// 12x the tick interval: comfortably absorbs dropped ticks under a tight
/// CPU quota (job processes run at a lower nice value than the daemon, so
/// the tick task only misses ticks while the whole container is saturated),
/// and it matches the 60s heartbeat-staleness threshold the orchestrator
/// readiness check already uses. A heartbeat older than this means the main
/// runtime made no progress for a full minute, i.e. it is genuinely stuck,
/// not merely busy.
pub const MAX_HEARTBEAT_AGE: Duration = Duration::from_secs(60);

/// Port offset of the liveness listener from the API port, used by the
/// controller and by the daemon's own fallback when no explicit address is
/// configured.
pub const PORT_OFFSET: u16 = 1000;

/// Environment variable the controller sets for the liveness listener
/// address; the daemon falls back to deriving it from the API port.
pub const LIVENESS_LISTEN_ENV: &str = "AGENT_RUN_LIVENESS_LISTEN";

/// Heartbeat updated by a task on the main runtime and read by the liveness
/// route on its dedicated thread. Zero means "never ticked" (the runtime
/// has not started serving yet).
#[derive(Debug, Default)]
pub struct Heartbeat {
    last_tick_ms: AtomicU64,
}

impl Heartbeat {
    /// A heartbeat that has not been ticked yet.
    pub fn new() -> Self {
        Self::default()
    }

    /// Record that the main runtime made progress now.
    pub fn tick(&self) {
        let now_ms = now_epoch_ms();
        self.last_tick_ms.store(now_ms, Ordering::Relaxed);
    }

    /// Age of the last tick, or `None` if the runtime never ticked yet.
    pub fn age(&self) -> Option<Duration> {
        let last = self.last_tick_ms.load(Ordering::Relaxed);
        if last == 0 {
            return None;
        }
        Some(Duration::from_millis(now_epoch_ms().saturating_sub(last)))
    }
}

fn now_epoch_ms() -> u64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_millis() as u64)
        .unwrap_or(0)
}

/// Start the liveness listener on a dedicated OS thread.
///
/// The thread builds its own single-threaded tokio runtime and binds its own
/// TCP listener, so serving `/healthz` never shares a worker thread, a lock
/// or a request queue with the main API. If `bound` is `Some`, the actually
/// bound address (needed when listening on port 0) is sent through it.
pub fn spawn(
    listen: SocketAddr,
    heartbeat: Arc<Heartbeat>,
    max_age: Duration,
    bound: Option<std::sync::mpsc::Sender<SocketAddr>>,
) -> std::io::Result<std::thread::JoinHandle<()>> {
    std::thread::Builder::new()
        .name("liveness".into())
        .spawn(move || {
            let Ok(rt) = tokio::runtime::Builder::new_current_thread()
                .enable_all()
                .build()
            else {
                tracing::error!(
                    component = "liveness",
                    error = "failed to build tokio runtime",
                    action = "gave-up",
                    "liveness probe failed to start"
                );
                return;
            };
            rt.block_on(async move {
                let Ok(listener) = tokio::net::TcpListener::bind(listen).await else {
                    tracing::error!(
                        component = "liveness",
                        addr = %listen,
                        error = "failed to bind liveness listener",
                        action = "gave-up",
                        "liveness probe failed to bind"
                    );
                    return;
                };
                if let Some(tx) = bound {
                    let _ = tx.send(listener.local_addr().unwrap_or(listen));
                }
                if let Err(e) = axum::serve(listener, router(heartbeat, max_age)).await {
                    tracing::error!(
                        component = "liveness",
                        addr = %listen,
                        error = %e,
                        action = "gave-up",
                        "liveness probe server exited"
                    );
                }
            });
        })
}

fn router(heartbeat: Arc<Heartbeat>, max_age: Duration) -> axum::Router {
    axum::Router::new().route(
        "/healthz",
        axum::routing::get(move || response(Arc::clone(&heartbeat), max_age)),
    )
}

/// The whole body of the liveness check: one atomic read. No lock, no file,
/// no database, no queue.
async fn response(
    heartbeat: Arc<Heartbeat>,
    max_age: Duration,
) -> (axum::http::StatusCode, axum::Json<serde_json::Value>) {
    use axum::http::StatusCode;
    use axum::Json;
    use serde_json::json;

    match heartbeat.age() {
        None => (
            StatusCode::SERVICE_UNAVAILABLE,
            Json(json!({
                "status": "not_ready",
                "error": "main runtime has not started yet",
                "code": "not_ready"
            })),
        ),
        Some(age) if age > max_age => (
            StatusCode::SERVICE_UNAVAILABLE,
            Json(json!({
                "status": "failing",
                "error": "main runtime heartbeat is stale",
                "code": "liveness_stale",
                "heartbeat_age_ms": age.as_millis() as u64
            })),
        ),
        Some(age) => (
            StatusCode::OK,
            Json(json!({
                "status": "ok",
                "heartbeat_age_ms": age.as_millis() as u64
            })),
        ),
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::{Read, Write};
    use std::net::TcpStream;
    use std::time::Instant;

    /// Minimal HTTP/1.1 GET over a raw TCP connection (no HTTP client
    /// dependency is available in this crate). Returns status and body.
    fn http_get(addr: SocketAddr, path: &str) -> (u16, String) {
        let mut stream = TcpStream::connect(addr).expect("connect liveness listener");
        stream
            .write_all(
                format!("GET {path} HTTP/1.1\r\nHost: {addr}\r\nConnection: close\r\n\r\n")
                    .as_bytes(),
            )
            .expect("write request");
        let mut buf = Vec::new();
        stream.read_to_end(&mut buf).expect("read response");
        let text = String::from_utf8_lossy(&buf).into_owned();
        let status = text
            .split(' ')
            .nth(1)
            .expect("status code in response line")
            .parse::<u16>()
            .expect("numeric status code");
        (status, text)
    }

    /// With every worker thread of the main runtime blocked, the liveness
    /// route (dedicated thread) still answers in time, and keeps answering
    /// after the workers are released.
    #[test]
    fn answers_in_time_while_main_runtime_workers_are_blocked() {
        let heartbeat = Arc::new(Heartbeat::new());
        let (tx, rx) = std::sync::mpsc::channel();
        let handle = spawn(
            "127.0.0.1:0".parse().unwrap(),
            Arc::clone(&heartbeat),
            MAX_HEARTBEAT_AGE,
            Some(tx),
        )
        .expect("start liveness thread");
        let addr = rx.recv().expect("bound address");

        // The main runtime, as in production: multi-threaded, and a
        // heartbeat task on it.
        let rt = tokio::runtime::Builder::new_multi_thread()
            .worker_threads(2)
            .enable_all()
            .build()
            .expect("build main runtime");
        let hb_task = Arc::clone(&heartbeat);
        rt.spawn(async move {
            hb_task.tick();
            let mut iv = tokio::time::interval(TICK_INTERVAL);
            iv.set_missed_tick_behavior(tokio::time::MissedTickBehavior::Delay);
            loop {
                iv.tick().await;
                hb_task.tick();
            }
        });

        // Block both worker threads of the main runtime the same way a
        // blocking call on a tokio worker thread does.
        for _ in 0..2 {
            rt.spawn(async {
                tokio::task::yield_now().await;
                std::thread::sleep(Duration::from_millis(2000));
            });
        }

        // Give the blockers a moment to hold the workers, then the liveness
        // route must still answer promptly even though the heartbeat task
        // cannot run.
        std::thread::sleep(Duration::from_millis(300));
        let started = Instant::now();
        let (status, body) = http_get(addr, "/healthz");
        let elapsed = started.elapsed();
        assert_eq!(status, 200, "blocked main runtime: {body}");
        assert!(
            elapsed < Duration::from_millis(2000),
            "liveness answer took {elapsed:?} while workers blocked"
        );

        // After the workers are released the heartbeat ticks again and the
        // route keeps answering.
        std::thread::sleep(Duration::from_millis(2200));
        let (status, body) = http_get(addr, "/healthz");
        assert_eq!(status, 200, "after unblock: {body}");

        // All spawned work has finished, so dropping the runtime is cheap.
        // The liveness thread is left running: it serves until the process
        // exits (joining it would block on the live listener).
        drop(rt);
        drop(handle);
    }

    /// Before the first tick the route reports not_ready (startup gate),
    /// after a tick it passes, and once the heartbeat stops it fails with
    /// liveness_stale after the tolerated age.
    #[test]
    fn fails_when_the_heartbeat_stops() {
        let heartbeat = Arc::new(Heartbeat::new());
        let (tx, rx) = std::sync::mpsc::channel();
        let handle = spawn(
            "127.0.0.1:0".parse().unwrap(),
            Arc::clone(&heartbeat),
            Duration::from_millis(300),
            Some(tx),
        )
        .expect("start liveness thread");
        let addr = rx.recv().expect("bound address");

        // Not ticked yet: startup gate must hold.
        let (status, body) = http_get(addr, "/healthz");
        assert_eq!(status, 503, "not_ready body: {body}");
        assert!(body.contains("not_ready"));

        heartbeat.tick();
        let (status, body) = http_get(addr, "/healthz");
        assert_eq!(status, 200, "fresh heartbeat: {body}");

        // The main runtime is stuck now: no further ticks. After the
        // tolerated age the route must fail.
        std::thread::sleep(Duration::from_millis(450));
        let (status, body) = http_get(addr, "/healthz");
        assert_eq!(status, 503, "stale heartbeat: {body}");
        assert!(body.contains("liveness_stale"));

        // Left running; the process exits with the thread.
        drop(handle);
    }
}
