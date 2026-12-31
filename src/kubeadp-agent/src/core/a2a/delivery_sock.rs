//! The per-run A2A DeliverySocket (design stream 3 C4b, SPEC §6.9 /
//! §7.14): the Unix stream socket every run's sandbox reaches its inbox
//! through, bound by the host BEFORE the run is spawned, in a per-run 0700
//! owner-checked directory, serving the delivery API of
//! [`crate::core::a2a::local_api`] for THAT ONE run and nothing else.
//!
//! ```text
//! <state_root>/a2a-sock/<run_id>/delivery.sock
//! ```
//!
//! The socket is reachable in EVERY network mode (§6.9): a pathname unix
//! socket is not namespaced by a loopback-only netns, so the `relay` mode has
//! no effect on it -- the pod's TCP listener stays unreachable through the
//! relay and the destination filter of §6.7 needs no exception. The directory
//! lives in the state root at an ordinary path, the SAME read-only sandbox
//! path inside and outside the sandbox (it is regular `ro` policy, not a
//! special harness mount), so no backend needs a custom grant. Its in-sandbox
//! path is exported as [`SOCKET_ENV`] (`KUBEADP_A2A_LOCAL_SOCKET`), set by the
//! launcher only.
//!
//! # Lifecycle
//!
//! [`DeliverySocket::bind`] creates the directory (via the shared, symlink-
//! safe, owner-checked `create_owned_tmp_dir`), removes a stale socket from a
//! crashed launcher, binds the listener and fails closed (an error, exit 125
//! upstream) if the bind fails. One server thread per connection serves the
//! socket until [`DeliverySocket::stop`] / [`Drop`] shuts the listener down.
//! The socket is removed and its now-empty owned directory removed when the
//! run's process exits ([`remove_owned_dir`], best effort, guarded to never
//! follow a symlink).
//!
//! The server is a local service of the HOST process: for a session the
//! orchestrator serves the socket, for a job the worker does. The `state_root`
//! / run are fixed at bind time so a client can never select a database path.
//!
//! R12 (own delivery socket reachable in every backend and network mode;
//! another run's socket and credential file are not) is enforced by the
//! sandbox grants (only the run's own socket path is granted), not here.

use std::os::fd::AsRawFd;
use std::os::unix::fs::{MetadataExt, PermissionsExt};
use std::os::unix::net::{UnixListener, UnixStream};
use std::path::{Path, PathBuf};
use std::sync::atomic::{AtomicBool, AtomicUsize, Ordering};
use std::sync::Arc;
use std::time::SystemTime;

use crate::core::a2a::inbox::Inbox;
use crate::core::a2a::local_api::{serve_connection, LocalMemorySink, LocalSink};
use crate::sandbox::backend_kata::create_owned_tmp_dir;

/// The environment variable naming the in-sandbox path of the agent's
/// delivery socket (§6.9, env table §9.3): the receive side
/// ([`crate::core::a2a::receive`]) prefers it over the pod-local HTTP API
/// when the launcher set it. Set by the launcher only, never by the sandbox.
pub const SOCKET_ENV: &str = "KUBEADP_A2A_LOCAL_SOCKET";

/// The socket file name inside the per-agent directory.
pub const SOCKET_FILE: &str = "delivery.sock";

/// The read timeout applied to every accepted delivery-socket connection
/// (§6.9, item 9): a slow or silent client must not block a server thread
/// forever. Each connection serves exactly one request and is then closed, so
/// this bounds the total time one connection may occupy a thread.
pub const SOCKET_READ_TIMEOUT: std::time::Duration = std::time::Duration::from_secs(10);

/// The maximum number of concurrently served delivery-socket connections (and
/// therefore the maximum number of live server threads) per run. Connections
/// beyond the cap are refused instead of growing the thread count without
/// bound.
pub const MAX_CONCURRENT_CONNECTIONS: usize = 16;

/// The minimum age (10 minutes) a message-socket folder must have before the
/// sweep may remove it. A run that is just starting or being retried has its
/// folder already while its row still says done (or does not exist yet), and
/// the periodic sweep must not race the start of the run.
pub const SWEEP_MIN_AGE: std::time::Duration = std::time::Duration::from_secs(600);

/// The per-run directory holding the delivery socket, inside the host's state
/// root: `<state_root>/a2a-sock/<run_id>` (0700, owner-checked, §6.9). The
/// same path is used inside and outside the sandbox, so it needs no special
/// mount for any backend.
pub fn delivery_dir_path(state_root: &Path, run_id: &str) -> PathBuf {
    state_root.join("a2a-sock").join(run_id)
}

/// The delivery socket path for a run: `<dir>/delivery.sock`.
pub fn delivery_socket_path(state_root: &Path, run_id: &str) -> PathBuf {
    delivery_dir_path(state_root, run_id).join(SOCKET_FILE)
}

/// Removes the message-socket folder (`<state_root>/a2a-sock/<run_id>`) of
/// every run that is no longer live.
///
/// The folder is created by [`DeliverySocket::bind`] and on the happy path is
/// removed when the run's launcher exits. A launcher that dies (or an agent
/// that restarts) while a run lives leaves the folder behind -- one such
/// folder survives days on disk. This sweep reclaims those leftovers and is
/// run at daemon startup and periodically, mirroring the credential sweeps.
///
/// A folder is kept whenever its `run_id` is a live job (non-terminal
/// `JobMetadata`) or a live session (present in the supervisor state with a
/// non-terminal status). It is never removed for a running job or session; a
/// job or session awaiting restart is treated as live. When the supervisor
/// state database cannot be read the sweep removes nothing at all, so a running
/// session can never lose its socket folder.
///
/// Returns how many folders were removed.
pub fn sweep_orphan_delivery_dirs(state_root: &Path) -> usize {
    use std::collections::HashSet;
    use std::fs;

    let base = state_root.join("a2a-sock");
    let Ok(entries) = fs::read_dir(&base) else {
        return 0;
    };

    // Resolve the live sessions once, from the supervisor state. Fail closed:
    // an unreadable state database means we cannot tell a live session from a
    // dead one, and a live session must never lose its socket folder.
    let live_sessions: HashSet<String> = match crate::state::StateDb::open(state_root) {
        Ok(db) => {
            let store = crate::state::SessionStore::new(db);
            match store.load() {
                Ok(Some(supervisor)) => supervisor
                    .sessions
                    .iter()
                    .filter(|(_, s)| !is_terminal_session(&s.status.to_string()))
                    .map(|(name, _)| name.clone())
                    .collect(),
                Ok(None) => HashSet::new(),
                Err(_) => return 0,
            }
        }
        Err(_) => return 0,
    };

    let mut removed = 0;
    for entry in entries.flatten() {
        let Ok(ft) = entry.file_type() else {
            continue;
        };
        if !ft.is_dir() {
            continue;
        }
        let Some(run_id) = entry.file_name().to_str().map(str::to_owned) else {
            continue;
        };
        if live_sessions.contains(&run_id) {
            continue;
        }
        // Fail closed on the job check: only a clean "no such job" may count
        // as gone. Any error reading the state or the row must keep the folder,
        // because a run that is just starting or retried may not have its row
        // yet -- and an unreadable database must never be read as "empty".
        let live_job = match crate::core::job::JobMetadata::load(state_root, &run_id) {
            Ok(m) => !m.status.is_some_and(|s| s.is_terminal()),
            Err(e) => !is_missing_job(&e),
        };
        if live_job {
            continue;
        }
        // Never remove a folder younger than ten minutes: it is probably a run
        // that is starting or being retried, whose folder exists ahead of its
        // state row. The periodic sweep must not race the start.
        if let Ok(meta) = std::fs::metadata(entry.path()) {
            if let Ok(modified) = meta.modified() {
                if let Ok(age) = SystemTime::now().duration_since(modified) {
                    if age < SWEEP_MIN_AGE {
                        continue;
                    }
                }
            }
        }
        // Never remove a folder whose socket still accepts a connection: a live
        // listener there means the run is (still) serving, even if its row lags
        // behind or its metadata read is ambiguous.
        if socket_accepts(&delivery_socket_path(state_root, &run_id)) {
            continue;
        }
        if fs::remove_dir_all(entry.path()).is_ok() {
            removed += 1;
        }
    }
    removed
}

/// Whether `err` is a clean "no such job" (`NotFound`), as opposed to any
/// database or corruption error. Only a clean not-found may count a folder's
/// run as gone; everything else fails closed (kept).
fn is_missing_job(err: &anyhow::Error) -> bool {
    err.downcast_ref::<crate::core::error::AgentRunError>()
        .is_some_and(|a| a.kind == crate::core::error::ErrorKind::NotFound)
}

/// Whether the run's delivery socket still accepts a connection, meaning a live
/// listener owns it. Connecting may briefly occupy a server thread that then
/// times out reading (bounded by [`SOCKET_READ_TIMEOUT`]); that is the cost of
/// not removing the folder of a run that is still serving.
fn socket_accepts(path: &Path) -> bool {
    UnixStream::connect(path).is_ok()
}

/// Whether a session status is terminal (`SessionStatus` rendered lowercase).
/// Starting, restarting, running and backoff are all live (a session in backoff
/// is still managed and may come back); failed, stopped and start-blocked are
/// final.
fn is_terminal_session(status: &str) -> bool {
    matches!(status, "failed" | "stopped" | "start_blocked")
}

/// A bound per-agent delivery socket.
///
/// The socket is a thin transport: each accepted connection is served on a
/// fresh thread (the store calls are blocking SQLite). The directory the
/// socket lives in is created 0700 and owner-checked by
/// [`create_owned_tmp_dir`]; a stale socket from a crashed launcher is
/// removed before the bind (the directory is ours, 0700). A bind failure is
/// a launch failure ([`DeliverySocket::bind`] returns `Err`; the launcher
/// aborts with exit 125 per §6.9).
pub struct DeliverySocket {
    listener: Option<UnixListener>,
    /// The private directory owning the socket (removed when the agent's
    /// process exits, best effort).
    dir: PathBuf,
    /// The run's inbox this socket serves, fixed at bind: the ONLY store the
    /// socket reaches, so a client can never select a database path.
    inbox: Inbox,
    /// The daemon-side outbound sender the socket uses for the `send`,
    /// `reply` and `list` delivery API calls. It runs inside the HOST process
    /// (never the sandbox) so it can hold the agent's own token to reach the
    /// kubeadp server ([`LocalSink`]). `None` while the socket only serves
    /// the receive side (peek/claim/drain/ack), and in unit tests that
    /// exercise delivery without a sink.
    sink: Option<Arc<dyn LocalSink>>,
    /// Optional host-side session memory handler for `memory_turn_start` /
    /// `memory_turn_end`. Holds resolved supervisor bank/URL/API key/state root
    /// so none of them ever enter the sandbox.
    memory: Option<Arc<dyn LocalMemorySink>>,
    /// The sender identity stamped onto outgoing messages: the host process's
    /// own `{kind}/{name}` in the agent namespace, never supplied by the
    /// sandbox client. Ignored by the client, filled by the host (§6.9).
    sender: String,
    /// Device and inode of the bound socket file. A resumed run binds a new
    /// socket at the same path while the old one may still be shutting down;
    /// only the own file is ever removed.
    file_id: Option<(u64, u64)>,
    /// Ends the server thread.
    stop: Arc<AtomicBool>,
}

impl std::fmt::Debug for DeliverySocket {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        // The sink is a trait object that may hold a token; only note whether
        // it is present, never the object itself.
        f.debug_struct("DeliverySocket")
            .field("listener", &self.listener)
            .field("dir", &self.dir)
            .field("inbox", &self.inbox)
            .field("sink", &self.sink.is_some())
            .field("memory", &self.memory.is_some())
            .field("sender", &self.sender)
            .finish()
    }
}

impl DeliverySocket {
    /// Binds the delivery socket for a run `run_id` of the host `state_root`
    /// with an optional daemon-side outbound sink and optional host-side
    /// session memory handler.
    ///
    /// Fails closed: creates the 0700 owner-checked directory, removes a
    /// stale socket file, and binds the listener. Any failure (a symlink or
    /// foreign-owned directory, an occupied/bind-refused path) is an `Err`
    /// the launcher turns into exit 125 (§6.9).
    pub fn bind(
        state_root: &Path,
        run_id: &str,
        sink: Option<Box<dyn LocalSink>>,
        sender: String,
        memory: Option<Box<dyn LocalMemorySink>>,
    ) -> Result<Self, String> {
        let dir = delivery_dir_path(state_root, run_id);
        let socket = Self::bind_in(dir, state_root, run_id, sink, sender, memory)?;
        let server = Server {
            listener: socket
                .listener
                .as_ref()
                .and_then(|l| l.try_clone().ok())
                .ok_or("kubeadp-agent a2a: cannot share the delivery socket")?,
            inbox: socket.inbox.clone(),
            sink: socket.sink.clone(),
            memory: socket.memory.clone(),
            sender: socket.sender.clone(),
            stop: Arc::clone(&socket.stop),
        };
        std::thread::Builder::new()
            .name(format!("a2a-socket-{run_id}"))
            .spawn(move || server.run())
            .map_err(|e| format!("kubeadp-agent a2a: cannot serve the delivery socket: {e}"))?;
        Ok(socket)
    }

    /// Intermediate constructor (also used by tests with an injected base
    /// directory so unit tests never bind under a real state-root path).
    fn bind_in(
        base_dir: PathBuf,
        state_root: &Path,
        run_id: &str,
        sink: Option<Box<dyn LocalSink>>,
        sender: String,
        memory: Option<Box<dyn LocalMemorySink>>,
    ) -> Result<Self, String> {
        let dir = base_dir;
        // A unix socket path is bounded by the kernel (typically `sun_path`,
        // limited to ~108 bytes on Linux): reject a longer one up front with a
        // clear error instead of a confusing bind failure.
        if dir.join(SOCKET_FILE).as_os_str().len() > 107 {
            return Err(format!(
                "kubeadp-agent a2a: delivery socket path too long ({} bytes, max 107): {dir:?}",
                dir.join(SOCKET_FILE).as_os_str().len()
            ));
        }
        create_owned_tmp_dir(&dir)?;
        let sock = dir.join(SOCKET_FILE);
        // A stale socket from a crashed launcher: the directory is ours (0700,
        // owner-checked above), so removing the socket file is safe.
        let _ = std::fs::remove_file(&sock);
        let listener = UnixListener::bind(&sock).map_err(|e| {
            format!("kubeadp-agent a2a: cannot bind the delivery socket at {sock:?}: {e}")
        })?;
        // The socket must be reachable by the agent sandbox (same owner) and
        // by nothing else: tighten it to 0600 (the default would be 0777 &
        // ~umask, which on a per-agent 0700 dir is already private, but an
        // explicit 0600 keeps it private even if the dir mode ever loosens).
        let _ = std::fs::set_permissions(&sock, std::fs::Permissions::from_mode(0o600));
        let inbox_dir = crate::core::a2a::inbox::inbox_dir_for(state_root, run_id);
        let inbox = Inbox::new(&inbox_dir);
        Ok(Self {
            listener: Some(listener),
            dir,
            inbox,
            sink: sink.map(Arc::from),
            memory: memory.map(Arc::from),
            sender,
            file_id: file_id(&sock),
            stop: Arc::new(AtomicBool::new(false)),
        })
    }

    /// The bound socket path (also the value of [`SOCKET_ENV`] for `host` /
    /// `shared` net modes; a harness mount may expose a different in-sandbox
    /// path).
    pub fn path(&self) -> PathBuf {
        self.dir.join(SOCKET_FILE)
    }

    /// The fixed inbox this socket serves.
    pub fn inbox(&self) -> &Inbox {
        &self.inbox
    }

    /// Accepts exactly ONE connection and serves it, returning `true` when a
    /// connection was handled. A unit-test helper; production sockets are
    /// served by [`Server::run`].
    #[cfg(test)]
    pub(crate) fn serve_one(&self) -> bool {
        let Some(listener) = &self.listener else {
            return false;
        };
        match listener.accept() {
            Ok((stream, _)) => {
                let _ = stream.set_read_timeout(Some(SOCKET_READ_TIMEOUT));
                let mut stream = stream;
                serve_connection(
                    &mut stream,
                    &self.inbox,
                    self.sink.as_deref(),
                    &self.sender,
                    self.memory.as_deref(),
                );
                true
            }
            Err(_) => false,
        }
    }

    /// Stops serving and removes the own socket file. Idempotent.
    pub fn remove(&mut self) {
        self.stop.store(true, Ordering::Relaxed);
        self.listener = None;
        let path = self.path();
        if self.file_id.is_some() && self.file_id == file_id(&path) {
            let _ = std::fs::remove_file(&path);
        }
        self.file_id = None;
    }
}

impl Drop for DeliverySocket {
    fn drop(&mut self) {
        self.remove();
        // Only an empty directory is removed, so the socket of a resumed run
        // stays.
        remove_owned_dir(&self.dir);
    }
}

/// Device and inode of the file at `path`.
fn file_id(path: &Path) -> Option<(u64, u64)> {
    let meta = std::fs::symlink_metadata(path).ok()?;
    Some((meta.dev(), meta.ino()))
}

/// The server thread of one [`DeliverySocket`].
struct Server {
    listener: UnixListener,
    inbox: Inbox,
    sink: Option<Arc<dyn LocalSink>>,
    memory: Option<Arc<dyn LocalMemorySink>>,
    sender: String,
    stop: Arc<AtomicBool>,
}

impl Server {
    /// How often the thread looks at its stop flag while nobody connects.
    const STOP_POLL_MS: i32 = 500;

    /// Serves until the stop flag is set: one thread and ONE delivery API call
    /// ([`serve_connection`]) per connection, because the store calls are
    /// blocking. [`SOCKET_READ_TIMEOUT`] bounds a slow client and
    /// [`MAX_CONCURRENT_CONNECTIONS`] the threads; a connection beyond the cap
    /// is closed.
    fn run(self) {
        let active = Arc::new(AtomicUsize::new(0));
        while !self.stop.load(Ordering::Relaxed) {
            let mut fd = libc::pollfd {
                fd: self.listener.as_raw_fd(),
                events: libc::POLLIN,
                revents: 0,
            };
            // SAFETY: one valid pollfd that outlives the call.
            if unsafe { libc::poll(&mut fd, 1, Self::STOP_POLL_MS) } <= 0 {
                continue;
            }
            let stream = match self.listener.accept() {
                Ok((stream, _)) => stream,
                Err(_) => {
                    // For example no free file descriptor: try again later.
                    std::thread::sleep(std::time::Duration::from_millis(100));
                    continue;
                }
            };
            if active.load(Ordering::Relaxed) >= MAX_CONCURRENT_CONNECTIONS {
                continue;
            }
            let _ = stream.set_read_timeout(Some(SOCKET_READ_TIMEOUT));
            let inbox = self.inbox.clone();
            let sink = self.sink.clone();
            let memory = self.memory.clone();
            let sender = self.sender.clone();
            let slot = ConnectionSlot::take(&active);
            let _ = std::thread::Builder::new()
                .name(format!("a2a-delivery-{}", self.inbox.run_id()))
                .spawn(move || {
                    let _slot = slot;
                    let mut stream = stream;
                    serve_connection(
                        &mut stream,
                        &inbox,
                        sink.as_deref(),
                        &sender,
                        memory.as_deref(),
                    );
                });
        }
    }
}

/// One counted connection; given back on every exit of its thread.
struct ConnectionSlot(Arc<AtomicUsize>);

impl ConnectionSlot {
    fn take(active: &Arc<AtomicUsize>) -> Self {
        active.fetch_add(1, Ordering::Relaxed);
        Self(Arc::clone(active))
    }
}

impl Drop for ConnectionSlot {
    fn drop(&mut self) {
        self.0.fetch_sub(1, Ordering::Relaxed);
    }
}

/// Removes `dir` only when it is a real directory owned by the current user
/// (symlink-safe best effort): never follows a pre-planted symlink, and never
/// touches a foreign-owned directory. Used to remove the private delivery
/// directory after the agent's process exits.
pub fn remove_owned_dir(dir: &Path) {
    let euid = unsafe { libc::geteuid() };
    let Ok(meta) = std::fs::symlink_metadata(dir) else {
        return;
    };
    if meta.file_type().is_symlink() {
        return;
    }
    if !meta.is_dir() || meta.uid() != euid {
        return;
    }
    // Remove only an EMPTY directory (the socket file is already gone): never
    // recursively delete anything that ended up there.
    let empty = std::fs::read_dir(dir)
        .map(|mut i| i.next().is_none())
        .unwrap_or(false);
    if empty {
        let _ = std::fs::remove_dir(dir);
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::core::a2a::inbox::{now_unix, QueuedMessage};
    use crate::core::a2a::local_api::{LocalRequest, LocalResponse, SendError, SendOutcome};
    use std::io::{Read, Write};
    use std::os::unix::net::UnixStream;
    use tempfile::tempdir;

    fn msg(id: &str, text: &str) -> QueuedMessage {
        QueuedMessage {
            message_id: id.to_string(),
            sender: "peer".to_string(),
            hop: 1,
            context_id: None,
            task_id: None,
            framed: format!("--- A2A INCOMING MESSAGE ---\n{text}"),
            queued_at: now_unix(),
        }
    }

    /// Writes one JSON request line and reads one JSON response line.
    fn roundtrip(stream: &mut UnixStream, method: &str) -> LocalResponse {
        let line = serde_json::json!({ "method": method }).to_string();
        stream.write_all(line.as_bytes()).unwrap();
        stream.write_all(b"\n").unwrap();
        stream.flush().unwrap();
        let mut byte = [0u8; 1];
        let mut buf = Vec::new();
        loop {
            let n = stream.read(&mut byte).unwrap();
            if n == 0 {
                break;
            }
            if byte[0] == b'\n' {
                break;
            }
            buf.push(byte[0]);
        }
        serde_json::from_str(&String::from_utf8(buf).unwrap()).unwrap()
    }

    /// Binds a delivery socket in a tempdir base (never a real state-root
    /// path) and serves ONE request over it on a thread
    /// ([`DeliverySocket::serve_one`]) -- the test equivalent of the
    /// production thread-per-connection loop, without a thread that would
    /// block on `accept` forever and hang the suite. The socket is shared
    /// (`Arc`) so the server thread and the test can both hold it, and the
    /// tempdir stays alive for the whole test (dropping it would delete the
    /// socket path out from under the client).
    struct Running {
        sock: std::sync::Arc<DeliverySocket>,
        path: PathBuf,
        inbox: Inbox,
        _root: tempfile::TempDir,
    }

    fn start(run: &str) -> Running {
        let root = tempdir().unwrap();
        let state_root = root.path().join("state-root");
        std::fs::create_dir_all(&state_root).unwrap();
        let base = root.path().join("delivery"); // injected base dir
        let sock = std::sync::Arc::new(
            DeliverySocket::bind_in(base, &state_root, run, None, String::new(), None)
                .unwrap_or_else(|e| panic!("bind failed: {e}")),
        );
        let path = sock.path();
        let inbox = Inbox::new(crate::core::a2a::inbox::inbox_dir_for(&state_root, run));
        Running {
            sock,
            path,
            inbox,
            _root: root,
        }
    }

    /// Spawns the one-request server for `running.sock`; the test keeps its
    /// own `Arc` handle to query the inbox afterwards.
    fn serve(running: &Running) -> std::thread::JoinHandle<bool> {
        let sock = std::sync::Arc::clone(&running.sock);
        std::thread::spawn(move || sock.serve_one())
    }

    #[test]
    fn bind_creates_0700_owner_checked_dir_and_0600_socket() {
        let root = tempdir().unwrap();
        let state_root = root.path().join("state-root");
        std::fs::create_dir_all(&state_root).unwrap();
        let base = root.path().join("delivery");
        let sock = DeliverySocket::bind_in(
            base.clone(),
            &state_root,
            "run-mode",
            None,
            String::new(),
            None,
        )
        .unwrap();
        let dir_meta = std::fs::symlink_metadata(&base).unwrap();
        use std::os::unix::fs::PermissionsExt as _;
        assert_eq!(
            dir_meta.permissions().mode() & 0o777,
            0o700,
            "the per-agent dir is 0700"
        );
        let sock_meta = std::fs::symlink_metadata(sock.path()).unwrap();
        assert_eq!(
            sock_meta.permissions().mode() & 0o777,
            0o600,
            "the socket file is 0600"
        );
        assert_eq!(sock.path().file_name().unwrap(), "delivery.sock");
        drop(sock);
    }

    #[test]
    fn bind_refuses_a_symlink_dir() {
        let root = tempdir().unwrap();
        let state_root = root.path().join("state-root");
        std::fs::create_dir_all(&state_root).unwrap();
        let target = root.path().join("target");
        std::fs::create_dir_all(&target).unwrap();
        let base = root.path().join("delivery-link");
        std::os::unix::fs::symlink(&target, &base).unwrap();
        let err = DeliverySocket::bind_in(base, &state_root, "run-x", None, String::new(), None)
            .unwrap_err();
        assert!(err.contains("symlink"), "fail closed on a symlink: {err}");
    }

    #[test]
    fn bind_failure_is_an_error() {
        let root = tempdir().unwrap();
        let state_root = root.path().join("state-root");
        std::fs::create_dir_all(&state_root).unwrap();
        // A base dir that cannot be made into a directory (a file in the way).
        let base = root.path().join("occupied");
        std::fs::write(&base, b"x").unwrap();
        assert!(
            DeliverySocket::bind_in(base, &state_root, "run-x", None, String::new(), None).is_err()
        );
    }

    #[test]
    fn drain_over_the_socket_reaches_the_inbox_and_acks() {
        let running = start("run-drain");
        running.inbox.enqueue(msg("m1", "hello from peer")).unwrap();
        let srv = serve(&running);
        let mut client = UnixStream::connect(&running.path).unwrap();
        let mut req = crate::core::a2a::local_api::LocalRequest::new("drain");
        req.channel = Some("tool_result".to_string());
        let resp: LocalResponse = {
            let line = serde_json::to_string(&req).unwrap();
            client.write_all(line.as_bytes()).unwrap();
            client.write_all(b"\n").unwrap();
            client.flush().unwrap();
            let mut byte = [0u8; 1];
            let mut buf = Vec::new();
            loop {
                let n = client.read(&mut byte).unwrap();
                if n == 0 {
                    break;
                }
                if byte[0] == b'\n' {
                    break;
                }
                buf.push(byte[0]);
            }
            serde_json::from_str(&String::from_utf8(buf).unwrap()).unwrap()
        };
        assert!(resp.ok, "drain over the socket: {resp:?}");
        assert_eq!(resp.count, Some(1));
        assert_eq!(resp.messages.as_ref().unwrap()[0].message_id, "m1");
        // The message was acknowledged: no longer pending.
        drop(client);
        assert!(srv.join().unwrap(), "the server served one connection");
        assert_eq!(running.inbox.pending_count(), 0);
    }

    #[test]
    fn peek_over_the_socket_reports_without_consuming() {
        let running = start("run-peek");
        running.inbox.enqueue(msg("m1", "pending")).unwrap();
        let srv = serve(&running);
        let mut client = UnixStream::connect(&running.path).unwrap();
        let resp = roundtrip(&mut client, "peek");
        assert!(resp.ok, "{resp:?}");
        assert_eq!(resp.count, Some(1));
        assert_eq!(running.inbox.pending_count(), 1);
        drop(client);
        assert!(srv.join().unwrap(), "the server served one connection");
    }

    #[test]
    fn remove_owned_dir_only_removes_an_empty_owned_dir() {
        let tmp = tempdir().unwrap();
        let path = tmp.path().join("priv");
        std::fs::create_dir_all(&path).unwrap();
        std::fs::write(path.join(SOCKET_FILE), b"").unwrap();
        std::fs::remove_file(path.join(SOCKET_FILE)).unwrap();
        remove_owned_dir(&path);
        assert!(!path.exists(), "the now-empty private dir is removed");
        // A non-empty directory is NOT removed.
        let kept = tmp.path().join("kept");
        std::fs::create_dir_all(&kept).unwrap();
        std::fs::write(kept.join("f"), b"x").unwrap();
        remove_owned_dir(&kept);
        assert!(kept.exists(), "a non-empty dir is never removed");
        // A symlink is never followed.
        let target = tmp.path().join("target");
        std::fs::create_dir_all(&target).unwrap();
        let link = tmp.path().join("link");
        std::os::unix::fs::symlink(&target, &link).unwrap();
        remove_owned_dir(&link);
        assert!(target.exists(), "the symlink target is untouched");
    }

    #[test]
    fn socket_is_removed_by_remove() {
        let root = tempdir().unwrap();
        let state_root = root.path().join("state-root");
        std::fs::create_dir_all(&state_root).unwrap();
        let base = root.path().join("delivery");
        let mut sock =
            DeliverySocket::bind_in(base, &state_root, "run-rm", None, String::new(), None)
                .unwrap();
        let path = sock.path().clone();
        assert!(path.exists());
        sock.remove();
        assert!(!path.exists(), "the socket file is removed");
        drop(sock);
    }

    /// A fake [`LocalSink`] that records the target/text it was asked to send
    /// (the host stamps the sender inside the real [`OutboundSender`], so the
    /// socket never hands a sender to the sink), so a test can verify the
    /// socket routes a send through the sink without trusting the client's
    /// `from`.
    struct RecordingSink {
        recorded: std::sync::Arc<std::sync::Mutex<Vec<(String, String)>>>, // (target, text)
        list: Vec<String>,
        fail: Option<(String, String)>, // (code, message) to return from send
    }

    impl Clone for RecordingSink {
        fn clone(&self) -> Self {
            Self {
                recorded: Arc::clone(&self.recorded),
                list: self.list.clone(),
                fail: self.fail.clone(),
            }
        }
    }

    impl LocalSink for RecordingSink {
        fn send(
            &self,
            target: &serde_json::Value,
            _context_id: Option<&str>,
            text: &str,
            _message_id: &str,
            _hop: u32,
        ) -> Result<SendOutcome, SendError> {
            if let Some((code, message)) = &self.fail {
                return Err(SendError::new(code.clone(), message.clone()));
            }
            self.recorded
                .lock()
                .unwrap()
                .push((target.to_string(), text.to_string()));
            Ok(SendOutcome {
                delivery: "queued".to_string(),
            })
        }

        fn list(&self) -> Result<Vec<String>, SendError> {
            Ok(self.list.clone())
        }
    }

    /// Sends one `send` delivery request over the socket at `path` and returns
    /// the parsed response.
    fn socket_send(
        path: &Path,
        method: &str,
        from: &str,
        target: &serde_json::Value,
        text: &str,
    ) -> LocalResponse {
        let mut client = UnixStream::connect(path).unwrap();
        let req = serde_json::json!({
            "method": method,
            "from": { "kind": "job", "name": from },
            "target": target,
            "text": text,
        });
        client.write_all(req.to_string().as_bytes()).unwrap();
        client.write_all(b"\n").unwrap();
        client.flush().unwrap();
        let mut byte = [0u8; 1];
        let mut buf = Vec::new();
        loop {
            let n = client.read(&mut byte).unwrap();
            if n == 0 {
                break;
            }
            if byte[0] == b'\n' {
                break;
            }
            buf.push(byte[0]);
        }
        serde_json::from_str(&String::from_utf8(buf).unwrap()).unwrap()
    }

    /// Binds a socket with the given sink and spawns ONE `serve_one` server
    /// thread, returning a handle that drops the socket when the test ends.
    struct WithSink {
        sock: std::sync::Arc<DeliverySocket>,
        path: PathBuf,
        _root: tempfile::TempDir,
    }

    fn start_with_sink(sink: Box<dyn LocalSink>, sender: &str, run: &str) -> WithSink {
        let root = tempdir().unwrap();
        let state_root = root.path().join("state-root");
        std::fs::create_dir_all(&state_root).unwrap();
        let base = root.path().join("delivery");
        let sock = std::sync::Arc::new(
            DeliverySocket::bind_in(base, &state_root, run, Some(sink), sender.to_string(), None)
                .unwrap_or_else(|e| panic!("bind failed: {e}")),
        );
        let path = sock.path();
        WithSink {
            sock,
            path,
            _root: root,
        }
    }

    #[test]
    fn send_over_socket_stamps_host_sender_and_ignores_client_from() {
        let sink = std::sync::Arc::new(RecordingSink {
            recorded: std::sync::Arc::new(std::sync::Mutex::new(Vec::new())),
            list: Vec::new(),
            fail: None,
        });
        let running = start_with_sink(Box::new((*sink).clone()), "job/my-run", "run-send");
        let srv = {
            let sock = std::sync::Arc::clone(&running.sock);
            std::thread::spawn(move || sock.serve_one())
        };

        let target =
            serde_json::json!({ "namespace": "ns", "agent": "a2", "kind": "job", "name": "j2" });
        // The client claims to be `job/other`, but the host must stamp `job/my-run`.
        let resp = socket_send(&running.path, "send", "other", &target, "hello");
        assert!(resp.ok, "send succeeded: {resp:?}");
        assert_eq!(resp.delivery.as_deref(), Some("queued"));
        assert!(srv.join().unwrap(), "the server served one connection");
        let recorded = sink.recorded.lock().unwrap().clone();
        assert_eq!(recorded.len(), 1, "the sink received one send");
        // The host stamps the sender inside the OutboundSender; the socket hands
        // the sink only the target and text, never a client-supplied `from`, so
        // a run cannot send as another run.
        assert_eq!(recorded[0].0, target.to_string());
        assert_eq!(recorded[0].1, "hello");
    }

    #[test]
    fn send_error_is_passed_over_the_socket() {
        let sink = std::sync::Arc::new(RecordingSink {
            recorded: std::sync::Arc::new(std::sync::Mutex::new(Vec::new())),
            list: Vec::new(),
            fail: Some(("policy_denied".to_string(), "A2A policy denied".to_string())),
        });
        let running = start_with_sink(Box::new((*sink).clone()), "job/my-run", "run-send-err");
        let srv = {
            let sock = std::sync::Arc::clone(&running.sock);
            std::thread::spawn(move || sock.serve_one())
        };

        let target =
            serde_json::json!({ "namespace": "ns", "agent": "a2", "kind": "job", "name": "j2" });
        let resp = socket_send(&running.path, "send", "other", &target, "hello");
        assert!(!resp.ok, "the error is surfaced: {resp:?}");
        assert!(srv.join().unwrap(), "the server served one connection");
        assert!(
            resp.error
                .as_deref()
                .unwrap_or("")
                .contains("policy_denied"),
            "policy_denied reaches the run: {resp:?}"
        );
    }

    #[test]
    fn list_returns_compact_lines_from_the_sink() {
        let sink = std::sync::Arc::new(RecordingSink {
            recorded: std::sync::Arc::new(std::sync::Mutex::new(Vec::new())),
            list: vec![
                "ns/agent2 job/j2".to_string(),
                "ns/agent3 session/s3".to_string(),
            ],
            fail: None,
        });
        let running = start_with_sink(Box::new((*sink).clone()), "job/my-run", "run-list");
        let srv = {
            let sock = std::sync::Arc::clone(&running.sock);
            std::thread::spawn(move || sock.serve_one())
        };

        let mut client = UnixStream::connect(&running.path).unwrap();
        let req = serde_json::json!({ "method": "list" });
        client.write_all(req.to_string().as_bytes()).unwrap();
        client.write_all(b"\n").unwrap();
        client.flush().unwrap();
        let mut byte = [0u8; 1];
        let mut buf = Vec::new();
        loop {
            let n = client.read(&mut byte).unwrap();
            if n == 0 {
                break;
            }
            if byte[0] == b'\n' {
                break;
            }
            buf.push(byte[0]);
        }
        let resp: LocalResponse = serde_json::from_str(&String::from_utf8(buf).unwrap()).unwrap();
        assert!(resp.ok, "list succeeded: {resp:?}");
        assert!(srv.join().unwrap(), "the server served one connection");
        let entries = resp.entries.unwrap();
        assert_eq!(entries.len(), 2);
        assert_eq!(entries[0], "ns/agent2 job/j2");
        assert_eq!(entries[1], "ns/agent3 session/s3");
    }

    #[test]
    fn send_requires_a_sink_and_fails_closed() {
        let running = start("run-send-none");
        let target =
            serde_json::json!({ "namespace": "ns", "agent": "a2", "kind": "job", "name": "j2" });
        let srv = {
            let sock = std::sync::Arc::clone(&running.sock);
            std::thread::spawn(move || sock.serve_one())
        };
        let resp = socket_send(&running.path, "send", "other", &target, "hello");
        assert!(!resp.ok, "a receive-only socket refuses send: {resp:?}");
        assert!(srv.join().unwrap(), "the server served one connection");
    }

    #[test]
    fn bind_places_the_socket_under_state_root_a2a_sock_run_and_cleans_up() {
        let root = tempdir().unwrap();
        let state_root = root.path().join("state-root");
        std::fs::create_dir_all(&state_root).unwrap();
        let run_id = "job-abc";
        let dir = delivery_dir_path(&state_root, run_id);
        let sock_path = delivery_socket_path(&state_root, run_id);
        assert_eq!(sock_path, dir.join(SOCKET_FILE));

        let sock = DeliverySocket::bind(&state_root, run_id, None, String::new(), None)
            .expect("bind succeeds");
        // The socket lives under `<state_root>/a2a-sock/<run_id>` (0700),
        // same path inside and outside the sandbox.
        assert!(dir.is_dir());
        assert!(sock_path.exists());
        drop(sock);
        // The owned directory is removed when the socket goes away.
        assert!(!sock_path.exists());
        assert!(
            !dir.exists(),
            "the per-run directory is cleaned up after the run"
        );
    }

    #[test]
    fn bind_rejects_a_socket_path_longer_than_107_bytes() {
        // A unix socket path is bounded by the kernel (~107-byte `sun_path`):
        // the bind must fail closed with a clear error instead of a confusing
        // `UnixListener::bind` failure.
        let root = tempdir().unwrap();
        let state_root = root.path().join("state-root");
        std::fs::create_dir_all(&state_root).unwrap();
        let long_run = "j".repeat(200);
        let err = DeliverySocket::bind(&state_root, &long_run, None, String::new(), None)
            .expect_err("an over-long socket path is refused");
        assert!(err.contains("too long"), "clear error: {err}");
    }

    /// One request over a socket path, as a run sends it.
    fn request(path: &Path, method: &str) -> LocalResponse {
        let mut stream = UnixStream::connect(path).expect("the socket is served");
        let line = serde_json::to_string(&LocalRequest::new(method)).unwrap();
        writeln!(stream, "{line}").unwrap();
        let mut answer = String::new();
        stream.read_to_string(&mut answer).unwrap();
        serde_json::from_str(&answer).unwrap()
    }

    /// Rewinds a folder's mtime past the sweep's 10-minute age guard, so a test
    /// folder freshly created in-process is old enough to be a removal
    /// candidate (only the liveness checks then decide the outcome).
    fn backdate_dir(path: &Path) {
        let f = std::fs::File::open(path).unwrap();
        let t = std::fs::FileTimes::new().set_modified(
            std::time::SystemTime::now() - SWEEP_MIN_AGE - std::time::Duration::from_secs(60),
        );
        f.set_times(t).unwrap();
    }

    #[test]
    fn a_bound_socket_answers_until_it_is_dropped() {
        let root = tempdir().unwrap();
        let sock = DeliverySocket::bind(root.path(), "served", None, String::new(), None).unwrap();
        let path = sock.path();
        for _ in 0..(MAX_CONCURRENT_CONNECTIONS + 2) {
            assert!(request(&path, "peek").ok);
        }
        drop(sock);
        assert!(UnixStream::connect(&path).is_err());
    }

    #[test]
    fn the_end_of_an_old_run_keeps_the_socket_of_its_resumed_run() {
        let root = tempdir().unwrap();
        let old = DeliverySocket::bind(root.path(), "resumed", None, String::new(), None).unwrap();
        let new = DeliverySocket::bind(root.path(), "resumed", None, String::new(), None).unwrap();
        drop(old);
        assert!(request(&new.path(), "peek").ok);
    }

    #[test]
    fn sweep_orphan_delivery_dirs_keeps_live_runs_and_removes_finished_ones() {
        use crate::core::job::{JobMetadata, JobStatus};
        use crate::orchestrate::state::{SessionState, SessionStatus, SupervisorState};
        use chrono::Utc;
        use std::collections::HashMap;
        use std::path::PathBuf;

        let root = tempdir().unwrap();
        let state = root.path();

        // Message-socket folders left on disk for a mix of runs.
        let dirs = [
            "ghost",
            "done-job",
            "live-job",
            "dead-session",
            "live-session",
        ];
        for d in dirs {
            std::fs::create_dir_all(delivery_dir_path(state, d)).unwrap();
            // The removable folders would be too young (under the 10-minute
            // sweep guard) right after creation; backdate every folder so the
            // liveness checks -- not the age guard -- decide the outcome.
            backdate_dir(&delivery_dir_path(state, d));
        }

        // A finished job and a running job, persisted in the state database.
        for (job_id, status) in [
            ("done-job", JobStatus::Done),
            ("live-job", JobStatus::Running),
        ] {
            let meta = JobMetadata {
                job_id: job_id.to_string(),
                project: "p".to_string(),
                prompt: "do something".to_string(),
                resolved_prompt: "do something".to_string(),
                model: None,
                effort: None,
                sandbox: false,
                mode: "accept-edits".to_string(),
                add_dirs: vec![],
                print_timeout: None,
                created_at: Utc::now(),
                worktree_path: PathBuf::from("/w"),
                branch: format!("job/{job_id}"),
                base_ref: "main".to_string(),
                conversation_id: None,
                retry_count: 0,
                pid: None,
                exit_code: None,
                status: Some(status),
                hindsight: None,
                auto_recall: None,
                auto_retain: None,
                retry_prompt: None,
                read_only: false,
                external_worktree: false,
                pid_start_time: None,
                hindsight_bank: None,
                proxy: None,
                max_runtime: None,
                started_at: None,
                hindsight_query: None,
                hindsight_turn_sync: None,
                compact_before_retry: None,
                sandbox_info: None,
                finished_at: None,
                engine: None,
                forked_from: None,
                continuation_count: 0,
                reason: None,
            };
            meta.insert_new(state, None).unwrap();
        }

        // A stopped (final) session and a live one, recorded in the supervisor
        // state the sweep reads to decide liveness.
        let mut live_sess = SessionState::new("live-session".to_string());
        live_sess.status = SessionStatus::Running;
        let mut dead_sess = SessionState::new("dead-session".to_string());
        dead_sess.status = SessionStatus::Stopped;
        let mut sessions = HashMap::new();
        sessions.insert("live-session".to_string(), live_sess);
        sessions.insert("dead-session".to_string(), dead_sess);
        let sup = SupervisorState {
            supervisor_pid: 1234,
            heartbeat: "2026-01-01T00:00:00Z".to_string(),
            heartbeat_epoch: 100,
            heartbeat_epoch_ms: 100_000,
            status: "running".to_string(),
            sessions,
        };
        let db = crate::state::StateDb::open(state).unwrap();
        crate::state::SessionStore::new(db).save(&sup).unwrap();

        let removed = sweep_orphan_delivery_dirs(state);

        assert_eq!(
            removed, 3,
            "ghost dir + finished job + stopped session are removed"
        );
        assert!(!delivery_dir_path(state, "ghost").exists());
        assert!(!delivery_dir_path(state, "done-job").exists());
        assert!(!delivery_dir_path(state, "dead-session").exists());
        assert!(
            delivery_dir_path(state, "live-job").exists(),
            "the socket folder of a running job is kept"
        );
        assert!(
            delivery_dir_path(state, "live-session").exists(),
            "the socket folder of a running session is kept"
        );
    }

    #[test]
    fn sweep_keeps_everything_when_the_state_database_is_unreadable() {
        // Regresses the fail-open defect: an unreadable state database used to
        // yield an empty live set AND a failing per-job load, so EVERY folder
        // was removed -- including those of running jobs and sessions. It must
        // now fail closed and remove nothing.
        let root = tempdir().unwrap();
        let state = root.path();
        for d in ["ghost", "done-job"] {
            std::fs::create_dir_all(delivery_dir_path(state, d)).unwrap();
            backdate_dir(&delivery_dir_path(state, d));
        }
        // Make StateDb::open fail: a directory where the sqlite database file
        // is expected cannot be opened as a connection.
        std::fs::create_dir_all(state.join("state.sqlite")).unwrap();
        let removed = sweep_orphan_delivery_dirs(state);
        assert_eq!(removed, 0, "an unreadable database keeps every folder");
        assert!(
            delivery_dir_path(state, "ghost").exists(),
            "an undecidable folder is kept"
        );
        assert!(
            delivery_dir_path(state, "done-job").exists(),
            "an undecidable folder is kept"
        );
    }

    #[test]
    fn sweep_keeps_a_folder_younger_than_ten_minutes() {
        // A run that is just starting or being retried has its folder already
        // while its row still says done (or does not exist yet). A folder
        // younger than ten minutes must never be removed, even though its run
        // has no row at all (a clean not-found).
        let root = tempdir().unwrap();
        let state = root.path();
        std::fs::create_dir_all(delivery_dir_path(state, "brand-new")).unwrap();
        // Not backdated: stays fresh, so only the age guard protects it.
        let removed = sweep_orphan_delivery_dirs(state);
        assert_eq!(removed, 0);
        assert!(delivery_dir_path(state, "brand-new").exists());
    }

    #[test]
    fn sweep_keeps_a_folder_whose_socket_is_still_serving() {
        // A run with no state row at all but a live delivery socket: the sweep
        // must not remove the folder while anything still accepts on it, even
        // when it is old enough for the age guard to have passed.
        let root = tempdir().unwrap();
        let state = root.path();
        let _sock = DeliverySocket::bind(state, "serving", None, String::new(), None).unwrap();
        backdate_dir(&delivery_dir_path(state, "serving"));
        let removed = sweep_orphan_delivery_dirs(state);
        assert_eq!(removed, 0, "a folder with a live socket is kept");
        assert!(delivery_dir_path(state, "serving").exists());
        drop(_sock);
    }

    #[test]
    fn is_missing_job_only_counts_a_clean_not_found_as_gone() {
        use crate::core::error::{AgentRunError, ErrorKind};
        let missing: anyhow::Error =
            AgentRunError::not_found("job_not_found", "no such job").into();
        assert!(is_missing_job(&missing), "a clean not-found counts as gone");
        assert_eq!(
            missing.downcast_ref::<AgentRunError>().unwrap().kind,
            ErrorKind::NotFound
        );
        let broken: anyhow::Error =
            AgentRunError::internal("db_unavailable", "database unavailable").into();
        assert!(
            !is_missing_job(&broken),
            "a database error must NOT count as gone (fail closed)"
        );
    }
}
