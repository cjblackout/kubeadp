//! End-to-end test for the A2A sending-side MCP tools (`mcp-a2a`): binds a
//! real delivery socket with a fake in-memory [`LocalSink`] (the daemon-side
//! bridge, exactly the shape the launcher hands to `DeliverySocket`), points
//! `KUBEADP_A2A_LOCAL_SOCKET` at it so `ReceiveInbox::from_env()` selects the
//! socket variant, and drives `list_agents -> send_message / reply -> peer_*
//! -> wait_message` through the rmcp in-memory transport.
//!
//! Gated behind the `a2a` feature like the rest of the A2A surface.
#![cfg(feature = "a2a")]

use kubeadp_agent::core::a2a::delivery_sock::DeliverySocket;
use kubeadp_agent::core::a2a::local_api::{LocalSink, SendError, SendOutcome};
use kubeadp_agent::mcp_a2a::A2aMcpServer;
use rmcp::model::CallToolRequestParams;
use rmcp::ServiceExt;
use std::sync::{Arc, Mutex};

/// RAII guard that serializes env-mutating tests and restores the test
/// environment on drop (including on panic).
struct EnvGuard {
    _lock: std::sync::MutexGuard<'static, ()>,
}

impl Drop for EnvGuard {
    fn drop(&mut self) {
        std::env::remove_var("KUBEADP_A2A_INBOX_DIR");
        std::env::remove_var("KUBEADP_A2A_LOCAL_SOCKET");
        std::env::remove_var("A2A_SELF_NAME");
        std::env::remove_var("TMPDIR");
    }
}

/// The e2e tests mutate process-global env vars. The crate-wide test env lock
/// serializes them and `EnvGuard` restores a clean environment on drop.
fn env_lock() -> EnvGuard {
    let lock = kubeadp_agent::test_env_lock();
    EnvGuard { _lock: lock }
}

/// A fake daemon-side [`LocalSink`] that records the target/text it was asked
/// to send and serves the delivery API from canned data: `list` returns the
/// configured lines, `send`/`reply` record and answer `queued` (or the
/// configured server error code), and `files`/`cat`/`fetch` serve an own job
/// and refuse any other job (or refuse everything, to model a session host).
#[derive(Clone)]
struct MemorySink {
    sent: Arc<Mutex<Vec<(String, String)>>>, // (target, text)
    list: Vec<String>,
    send_error: Option<(String, String)>, // (code, message) from send/reply
    files: Option<serde_json::Value>,     // content for an own job
    refuse_all: bool,                     // model a session host (no job store)
}

impl LocalSink for MemorySink {
    fn send(
        &self,
        target: &serde_json::Value,
        _context_id: Option<&str>,
        text: &str,
        _message_id: &str,
        _hop: u32,
    ) -> Result<SendOutcome, SendError> {
        if let Some((code, message)) = &self.send_error {
            return Err(SendError::new(code.clone(), message.clone()));
        }
        self.sent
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

    fn files(&self, _job: &str, _path: Option<&str>) -> Result<serde_json::Value, SendError> {
        if self.refuse_all || self.files.is_none() {
            return Err(SendError::new(
                "policy_denied".to_string(),
                "the A2A policy does not allow this read".to_string(),
            ));
        }
        Ok(self.files.clone().unwrap())
    }

    fn cat(&self, _job: &str, _path: &str) -> Result<serde_json::Value, SendError> {
        if self.refuse_all || self.files.is_none() {
            return Err(SendError::new(
                "policy_denied".to_string(),
                "the A2A policy does not allow this read".to_string(),
            ));
        }
        Ok(self.files.clone().unwrap())
    }

    fn fetch(&self, _job: &str, _paths: &[String]) -> Result<serde_json::Value, SendError> {
        if self.refuse_all || self.files.is_none() {
            return Err(SendError::new(
                "policy_denied".to_string(),
                "the A2A policy does not allow this read".to_string(),
            ));
        }
        Ok(self.files.clone().unwrap())
    }
}

/// Bind a real delivery socket over `sink` in a fresh temp state root and
/// return the socket (dropping it cleans up the per-run directory) plus its
/// path and the owning tempdir (kept alive for the duration of the test). The
/// socket's server thread runs until the socket is dropped.
fn bind_socket(
    sink: Box<dyn LocalSink>,
    run: &str,
) -> (DeliverySocket, std::path::PathBuf, tempfile::TempDir) {
    let root = tempfile::tempdir().unwrap();
    let state_root = root.path().join("state-root");
    std::fs::create_dir_all(&state_root).unwrap();
    let sock = DeliverySocket::bind(&state_root, run, Some(sink), format!("job/{run}"), None)
        .unwrap_or_else(|e| panic!("bind failed: {e}"));
    let path = sock.path().clone();
    (sock, path, root)
}

/// Point the test environment at a bound socket so `ReceiveInbox::from_env()`
/// selects the socket variant.
fn point_at(sock_path: &std::path::Path) {
    std::env::set_var(
        "KUBEADP_A2A_INBOX_DIR",
        sock_path.parent().unwrap().to_string_lossy().to_string(),
    );
    std::env::set_var(
        "KUBEADP_A2A_LOCAL_SOCKET",
        sock_path.to_string_lossy().to_string(),
    );
}

/// The daemon receives the target as the address object of the server's send route.
fn assert_target(target: &str, kind: &str, name: &str) {
    let got: serde_json::Value = serde_json::from_str(target).unwrap();
    let want = serde_json::json!({
        "namespace": "default", "agent": "alpha", "kind": kind, "name": name
    });
    assert_eq!(got, want);
}

/// Drive the in-memory MCP transport around a server; returns the client as a
/// type-erased function that keeps the `RunningService` type out of the
/// helper's signature.
async fn mcp_client(
    server: A2aMcpServer,
) -> rmcp::service::RunningService<rmcp::service::RoleClient, ()> {
    let (server_transport, client_transport) = tokio::io::duplex(8192);
    tokio::spawn(async move {
        if let Ok(running) = server.serve(server_transport).await {
            let _ = running.waiting().await;
        }
    });
    ().serve(client_transport).await.expect("client handshake")
}

/// The tool set and the core round trip over a real socket: `list_agents`
/// returns the sink's reachable set, `send_message`/`reply` deliver through the
/// socket to the daemon sink and report `delivered`/`delivery`, and the
/// `peer_*` tools serve an own job from the host.
#[tokio::test]
#[allow(clippy::await_holding_lock)]
async fn mcp_a2a_tools_round_trip_over_the_socket() {
    let _guard = env_lock();
    let sink = MemorySink {
        sent: Arc::new(Mutex::new(Vec::new())),
        list: vec![
            "default/orch/session/sess-a running".to_string(),
            "default/alpha/job/job-b queued".to_string(),
        ],
        send_error: None,
        files: Some(serde_json::json!({
            "path": ".",
            "entries": [
                { "name": "README.md", "type": "file" }
            ]
        })),
        refuse_all: false,
    };
    let (_sock, path, _root) = bind_socket(Box::new(sink.clone()), "run-1");
    point_at(&path);

    let server = A2aMcpServer::new(kubeadp_agent::core::a2a::client::empty_ctx());
    let client = mcp_client(server).await;

    // 0. The tool set contains the sending tools (get_task is gone).
    let tools_list = client.list_tools(None).await.expect("list tools");
    let names: Vec<&str> = tools_list.tools.iter().map(|t| t.name.as_ref()).collect();
    for expected in [
        "list_agents",
        "send_message",
        "reply",
        "peer_files",
        "peer_cat",
        "peer_fetch",
    ] {
        assert!(
            names.contains(&expected),
            "tool {expected} must be in the list, got {names:?}"
        );
    }
    assert!(
        !names.contains(&"get_task"),
        "get_task is removed: {names:?}"
    );

    // 1. list_agents: the sink's reachable set, one compact line each.
    let res = client
        .call_tool(CallToolRequestParams::new("list_agents"))
        .await
        .expect("call list_agents");
    assert_eq!(
        res.is_error,
        Some(false),
        "list_agents error: {:?}",
        res.content
    );
    let text = res.content[0].as_text().unwrap().text.clone();
    let val: serde_json::Value = serde_json::from_str(&text).unwrap();
    let agents = val["agents"].as_array().unwrap();
    assert_eq!(agents.len(), 2);
    assert_eq!(agents[0], "default/orch/session/sess-a running");
    assert_eq!(agents[1], "default/alpha/job/job-b queued");

    // 2. send_message to a full address through the socket.
    let res = client
        .call_tool(
            CallToolRequestParams::new("send_message").with_arguments(
                serde_json::json!({
                    "to": "default/alpha/job/job-b",
                    "text": "hello peer"
                })
                .as_object()
                .unwrap()
                .clone(),
            ),
        )
        .await
        .expect("call send_message");
    assert_eq!(
        res.is_error,
        Some(false),
        "send_message error: {:?}",
        res.content
    );
    let text = res.content[0].as_text().unwrap().text.clone();
    let val: serde_json::Value = serde_json::from_str(&text).unwrap();
    assert_eq!(val["delivered"], true);
    assert_eq!(val["delivery"], "queued");
    {
        let sent = sink.sent.lock().unwrap();
        assert_eq!(sent.len(), 1);
        assert_target(&sent[0].0, "job", "job-b");
        assert!(sent[0].1.contains("hello peer"));
    }

    // 3. reply back to a claimed sender.
    let res = client
        .call_tool(
            CallToolRequestParams::new("reply").with_arguments(
                serde_json::json!({
                    "to": "default/alpha/session/sess-b",
                    "text": "thanks"
                })
                .as_object()
                .unwrap()
                .clone(),
            ),
        )
        .await
        .expect("call reply");
    assert_eq!(res.is_error, Some(false), "reply error: {:?}", res.content);
    {
        let sent = sink.sent.lock().unwrap();
        assert_eq!(sent.len(), 2);
        assert_target(&sent[1].0, "session", "sess-b");
    }

    // 4. peer_files serves an own job from the host.
    let res = client
        .call_tool(
            CallToolRequestParams::new("peer_files").with_arguments(
                serde_json::json!({ "job": "default/alpha/job/job-b" })
                    .as_object()
                    .unwrap()
                    .clone(),
            ),
        )
        .await
        .expect("call peer_files");
    assert_eq!(
        res.is_error,
        Some(false),
        "peer_files error: {:?}",
        res.content
    );
    let text = res.content[0].as_text().unwrap().text.clone();
    let val: serde_json::Value = serde_json::from_str(&text).unwrap();
    assert_eq!(val["files"]["entries"][0]["name"], "README.md");

    // 5. peer_cat reads a file from an own job.
    let res = client
        .call_tool(
            CallToolRequestParams::new("peer_cat").with_arguments(
                serde_json::json!({ "job": "default/alpha/job/job-b", "path": "README.md" })
                    .as_object()
                    .unwrap()
                    .clone(),
            ),
        )
        .await
        .expect("call peer_cat");
    assert_eq!(
        res.is_error,
        Some(false),
        "peer_cat error: {:?}",
        res.content
    );
}

/// A non-full address is refused with a clear error naming the format.
#[tokio::test]
#[allow(clippy::await_holding_lock)]
async fn mcp_a2a_refuses_a_non_full_address() {
    let _guard = env_lock();
    let sink = MemorySink {
        sent: Arc::new(Mutex::new(Vec::new())),
        list: Vec::new(),
        send_error: None,
        files: None,
        refuse_all: true,
    };
    let (_sock, path, _root) = bind_socket(Box::new(sink), "run-addr");
    point_at(&path);

    let server = A2aMcpServer::new(kubeadp_agent::core::a2a::client::empty_ctx());
    let client = mcp_client(server).await;

    // Three parts, not four: refused, naming the format.
    let res = client
        .call_tool(
            CallToolRequestParams::new("send_message").with_arguments(
                serde_json::json!({ "to": "default/alpha/job", "text": "hi" })
                    .as_object()
                    .unwrap()
                    .clone(),
            ),
        )
        .await
        .expect("call send_message with a short address");
    assert_eq!(res.is_error, Some(true));
    let text = res.content[0].as_text().unwrap().text.clone();
    assert!(
        text.contains("full address") && text.contains("namespace/agent/kind/name"),
        "the refusal names the format: {text}"
    );
}

/// A server error code from the sink (e.g. `policy_denied`) reaches the tool
/// verbatim.
#[tokio::test]
#[allow(clippy::await_holding_lock)]
async fn mcp_a2a_server_error_code_is_kept() {
    let _guard = env_lock();
    let sink = MemorySink {
        sent: Arc::new(Mutex::new(Vec::new())),
        list: Vec::new(),
        send_error: Some(("policy_denied".to_string(), "A2A policy denied".to_string())),
        files: None,
        refuse_all: true,
    };
    let (_sock, path, _root) = bind_socket(Box::new(sink), "run-err");
    point_at(&path);

    let server = A2aMcpServer::new(kubeadp_agent::core::a2a::client::empty_ctx());
    let client = mcp_client(server).await;

    let res = client
        .call_tool(
            CallToolRequestParams::new("send_message").with_arguments(
                serde_json::json!({ "to": "default/a/job/j", "text": "hi" })
                    .as_object()
                    .unwrap()
                    .clone(),
            ),
        )
        .await
        .expect("call send_message denied");
    assert_eq!(res.is_error, Some(true));
    let text = res.content[0].as_text().unwrap().text.clone();
    assert!(
        text.contains("policy_denied"),
        "the server code is kept: {text}"
    );
}

/// A read the server denies (here a sink that answers `policy_denied` for every
/// file/cat/fetch call, as a session host would) surfaces the server's error
/// code unchanged.
#[tokio::test]
#[allow(clippy::await_holding_lock)]
async fn mcp_a2a_peer_tools_keep_the_servers_refusal_code() {
    let _guard = env_lock();
    // A sink with no job content answers every file/cat/fetch as policy_denied.
    let sink = MemorySink {
        sent: Arc::new(Mutex::new(Vec::new())),
        list: Vec::new(),
        send_error: None,
        files: None,
        refuse_all: true,
    };
    let (_sock, path, _root) = bind_socket(Box::new(sink), "run-sess");
    point_at(&path);

    let server = A2aMcpServer::new(kubeadp_agent::core::a2a::client::empty_ctx());
    let client = mcp_client(server).await;

    let res = client
        .call_tool(
            CallToolRequestParams::new("peer_files").with_arguments(
                serde_json::json!({ "job": "default/other/job/job-9" })
                    .as_object()
                    .unwrap()
                    .clone(),
            ),
        )
        .await
        .expect("call peer_files on a denied job");
    assert_eq!(res.is_error, Some(true));
    let text = res.content[0].as_text().unwrap().text.clone();
    assert!(
        text.contains("policy_denied"),
        "a denied read keeps the server's code: {text}"
    );
}

/// Without the socket variable every tool answers `a2a_unavailable`.
#[tokio::test]
#[allow(clippy::await_holding_lock)]
async fn mcp_a2a_refuses_without_a_socket() {
    let _guard = env_lock();
    // No KUBEADP_A2A_LOCAL_SOCKET: the inbox resolves to nothing.
    std::env::remove_var("KUBEADP_A2A_INBOX_DIR");
    std::env::remove_var("KUBEADP_A2A_LOCAL_SOCKET");

    let server = A2aMcpServer::new(kubeadp_agent::core::a2a::client::empty_ctx());
    let client = mcp_client(server).await;

    let res = client
        .call_tool(
            CallToolRequestParams::new("send_message").with_arguments(
                serde_json::json!({ "to": "default/a/job/j", "text": "hi" })
                    .as_object()
                    .unwrap()
                    .clone(),
            ),
        )
        .await
        .expect("tool call");
    assert_eq!(res.is_error, Some(true));
    let text = format!("{:?}", res.content);
    assert!(text.contains("a2a_unavailable"), "result: {text}");
}
