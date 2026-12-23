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

use std::io;
use std::os::unix::fs::{MetadataExt, PermissionsExt};
use std::os::unix::net::UnixListener;
use std::path::{Path, PathBuf};
use std::sync::Arc;

use crate::core::a2a::inbox::Inbox;
use crate::core::a2a::local_api::{serve_connection_full, LocalSink};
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
    /// The sender identity stamped onto outgoing messages: the host process's
    /// own `{kind}/{name}` in the agent namespace, never supplied by the
    /// sandbox client. Ignored by the client, filled by the host (§6.9).
    sender: String,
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
            .field("sender", &self.sender)
            .finish()
    }
}

impl DeliverySocket {
    /// Binds the delivery socket for a run `run_id` of the host `state_root`
    /// (the run's inbox is resolved through the shared
    /// [`crate::core::a2a::inbox::inbox_dir_for`]).
    ///
    /// Fails closed: creates the 0700 owner-checked directory, removes a
    /// stale socket file, and binds the listener. Any failure (a symlink or
    /// foreign-owned directory, an occupied/bind-refused path) is an `Err`
    /// the launcher turns into exit 125 (§6.9).
    pub fn bind(state_root: &Path, run_id: &str) -> Result<Self, String> {
        Self::bind_in(
            delivery_dir_path(state_root, run_id),
            state_root,
            run_id,
            None,
            String::new(),
        )
    }

    /// Binds the delivery socket with a daemon-side outbound sink and the host
    /// process's own sender identity. The produciton launcher calls this so
    /// the socket can also serve `send`/`reply`/`list` (the host sends to the
    /// kubeadp server with its own token); the sink is kept OUT of the
    /// sandbox. See [`LocalSink`].
    pub fn bind_with_sink(
        state_root: &Path,
        run_id: &str,
        sink: Box<dyn LocalSink>,
        sender: String,
    ) -> Result<Self, String> {
        Self::bind_in(
            delivery_dir_path(state_root, run_id),
            state_root,
            run_id,
            Some(sink),
            sender,
        )
    }

    /// Intermediate constructor (also used by tests with an injected base
    /// directory so unit tests never bind under a real state-root path).
    fn bind_in(
        base_dir: PathBuf,
        state_root: &Path,
        run_id: &str,
        sink: Option<Box<dyn LocalSink>>,
        sender: String,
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
            sender,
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

    /// Serves the socket on one thread per accepted connection until the
    /// listener is removed ([`DeliverySocket::remove`] / [`Drop`]). Each
    /// connection runs ONE delivery API call ([`serve_connection`]) and is
    /// closed, so a stuck client can never hold a server thread. The store
    /// calls are blocking SQLite, hence the per-connection thread.
    ///
    /// A connection whose client is slow or silent is bounded by
    /// [`SOCKET_READ_TIMEOUT`]: the accepted stream has a read timeout set
    /// before it is served, so a connection that does not finish its single
    /// request promptly is answered with a fail-closed error and closed. The
    /// number of live connection threads is capped at
    /// [`MAX_CONCURRENT_CONNECTIONS`]; connections beyond the cap are dropped
    /// rather than unboundedly growing the thread count.
    pub fn serve(&self) {
        let Some(listener) = &self.listener else {
            return;
        };
        let active = Arc::new(std::sync::atomic::AtomicUsize::new(0));
        loop {
            match listener.accept() {
                Ok((stream, _)) => {
                    if active.load(std::sync::atomic::Ordering::Relaxed)
                        >= MAX_CONCURRENT_CONNECTIONS
                    {
                        // At the per-run connection cap: refuse rather than
                        // grow the thread count without bound.
                        continue;
                    }
                    let _ = stream.set_read_timeout(Some(SOCKET_READ_TIMEOUT));
                    let inbox = self.inbox.clone();
                    let sink = self.sink.clone();
                    let sender = self.sender.clone();
                    let active = Arc::clone(&active);
                    active.fetch_add(1, std::sync::atomic::Ordering::Relaxed);
                    let _ = std::thread::Builder::new()
                        .name(format!("a2a-delivery-{}", self.inbox.run_id()))
                        .spawn(move || {
                            let mut stream = stream;
                            serve_connection_full(&mut stream, &inbox, sink.as_deref(), &sender);
                            active.fetch_sub(1, std::sync::atomic::Ordering::Relaxed);
                        });
                }
                Err(e) if e.kind() == io::ErrorKind::Interrupted => continue,
                Err(_) => break,
            }
        }
    }

    /// Accepts exactly ONE connection and serves it, returning `true` when a
    /// connection was handled. A unit-test helper: the production loop is
    /// [`DeliverySocket::serve`], which never returns and would block a test
    /// forever.
    #[cfg(test)]
    pub(crate) fn serve_one(&self) -> bool {
        let Some(listener) = &self.listener else {
            return false;
        };
        match listener.accept() {
            Ok((stream, _)) => {
                let _ = stream.set_read_timeout(Some(SOCKET_READ_TIMEOUT));
                let mut stream = stream;
                serve_connection_full(&mut stream, &self.inbox, self.sink.as_deref(), &self.sender);
                true
            }
            Err(_) => false,
        }
    }

    /// Removes the socket file and shuts the listener down (a blocked
    /// `accept` returns and the serve thread ends). Called by the launcher
    /// when the agent's process exits (§6.9: the socket is removed at exit).
    /// Best effort, idempotent.
    pub fn remove(&mut self) {
        if self.listener.is_some() {
            // Unlink the socket path so a future bind can reuse it and the
            // blocked accept returns.
            let _ = std::fs::remove_file(self.path());
        }
        self.listener = None;
    }

    /// Shuts the listener down without removing the socket file (the last
    /// `stop` still unlinks it; kept as the [`Drop`] path).
    fn shutdown(&mut self) {
        if self.listener.is_some() {
            let _ = std::fs::remove_file(self.path());
        }
        self.listener = None;
    }
}

impl Drop for DeliverySocket {
    fn drop(&mut self) {
        self.shutdown();
        // The per-run socket is transient: remove its (now empty) owned
        // directory too, so no `a2a-sock/<run_id>` is left behind after the
        // run (best effort, symlink-safe, owner-checked).
        remove_owned_dir(&self.dir);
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
    use crate::core::a2a::local_api::{LocalResponse, SendError, SendOutcome};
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
            DeliverySocket::bind_in(base, &state_root, run, None, String::new())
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
        let sock =
            DeliverySocket::bind_in(base.clone(), &state_root, "run-mode", None, String::new())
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
        let err =
            DeliverySocket::bind_in(base, &state_root, "run-x", None, String::new()).unwrap_err();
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
        assert!(DeliverySocket::bind_in(base, &state_root, "run-x", None, String::new()).is_err());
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
            DeliverySocket::bind_in(base, &state_root, "run-rm", None, String::new()).unwrap();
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
            DeliverySocket::bind_in(base, &state_root, run, Some(sink), sender.to_string())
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

        let sock = DeliverySocket::bind(&state_root, run_id).expect("bind succeeds");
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
        let err = DeliverySocket::bind(&state_root, &long_run)
            .expect_err("an over-long socket path is refused");
        assert!(err.contains("too long"), "clear error: {err}");
    }
}
