//! Discovery tests for the A2A sending side: the operator directory
//! (`build_ctx_from_directory`) against a local fake directory server, plus
//! the agent-entry URL derivation and the `A2A_URL_OVERRIDES` seam.
#![cfg(feature = "a2a")]

use kubeadp_agent::core::a2a::client::{build_ctx, build_ctx_from_directory, MAX_HOP};
use tokio::net::TcpListener;

/// Start a fake operator directory server that returns the given JSON body for
/// every `.../api/v1/a2a/v1/directory` request; return its base URL.
async fn fake_directory(body: serde_json::Value) -> String {
    let listener = TcpListener::bind("127.0.0.1:0").await.unwrap();
    let addr = listener.local_addr().unwrap();
    tokio::spawn(async move {
        loop {
            let (mut sock, _) = match listener.accept().await {
                Ok(x) => x,
                Err(_) => break,
            };
            let body = body.clone();
            tokio::spawn(async move {
                use tokio::io::{AsyncReadExt, AsyncWriteExt};
                let mut buf = [0u8; 4096];
                let _ = sock.read(&mut buf).await;
                let resp = format!(
                    "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
                    body.to_string().len(),
                    body
                );
                let _ = sock.write_all(resp.as_bytes()).await;
                let _ = sock.shutdown().await;
            });
        }
    });
    format!("http://{addr}")
}

fn entry(name: &str, ns: &str, url: &str) -> serde_json::Value {
    serde_json::json!({
        "name": name,
        "namespace": ns,
        "url": url,
        "kind": "agent",
        "role": "worker",
        "state": "ready",
    })
}

#[tokio::test]
#[allow(clippy::await_holding_lock)]
async fn directory_builds_registry_from_entries() {
    let _g = kubeadp_agent::test_env_lock();
    let body = serde_json::json!({
        "entries": [
            entry("alpha", "ops", "http://alpha.ops.svc:8081"),
            entry("beta", "ops", "http://beta.ops.svc:8082"),
        ],
        "total": 2,
    });
    let base = fake_directory(body).await;

    let ctx = build_ctx_from_directory(&base, None)
        .await
        .expect("build ctx");
    let agents = ctx.list_agents();
    assert_eq!(agents.len(), 2);
    let alpha = agents.iter().find(|a| a.name == "alpha").expect("alpha");
    assert_eq!(alpha.namespace, "ops");
    assert_eq!(alpha.url, "http://alpha.ops.svc:8081");
    assert!(alpha.card.is_none());
    let beta = agents.iter().find(|a| a.name == "beta").expect("beta");
    assert_eq!(beta.url, "http://beta.ops.svc:8082");
}

#[tokio::test]
#[allow(clippy::await_holding_lock)]
async fn directory_error_is_reportable() {
    let _g = kubeadp_agent::test_env_lock();
    // An unreachable operator is a hard discovery error (the caller falls back
    // to the static registry).
    let err = match build_ctx_from_directory("http://127.0.0.1:1", None).await {
        Ok(_) => panic!("an unreachable operator must be an error"),
        Err(e) => e.to_string(),
    };
    assert!(err.contains("operator directory"), "got: {err}");
}

#[tokio::test]
#[allow(clippy::await_holding_lock)]
async fn build_ctx_builds_registry_with_url_and_card() {
    let _g = kubeadp_agent::test_env_lock();
    // `build_ctx` (Service-list path) is kept for tests; a fake Kubernetes API
    // returns one labeled Service and the URL/port derivation is asserted.
    let body = serde_json::json!({
        "kind": "ServiceList",
        "items": [{
            "metadata": { "name": "alpha", "namespace": "ops", "labels": { "a2a.kubeadp/agent": "true" } },
            "spec": { "ports": [ { "name": "a2a", "port": 8081 } ] }
        }]
    });
    let base = fake_directory(body.clone()).await;
    // A direct list callback (no Kubernetes discovery involved).
    let item = body["items"][0].clone();
    let list = |_b: &str, _t: Option<&str>| {
        let item = item.clone();
        async move { Ok(vec![item]) }
    };
    let ctx = build_ctx(Some(base), list).await.expect("build ctx");

    let agents = ctx.list_agents();
    assert_eq!(agents.len(), 1);
    assert_eq!(agents[0].name, "alpha");
    assert_eq!(agents[0].namespace, "ops");
    assert_eq!(agents[0].url, "http://alpha.ops.svc:8081");
    // No URL override -> card fetch against the (unreachable) cluster URL
    // times out and is omitted, which is the correct best-effort behavior.
    assert!(agents[0].card.is_none());
}

#[tokio::test]
#[allow(clippy::await_holding_lock)]
async fn send_message_only_accepts_registry_names() {
    let _g = kubeadp_agent::test_env_lock();
    // A URL-looking agent argument is not a registry name -> refused before
    // any network call.
    let body = serde_json::json!({ "entries": [], "total": 0 });
    let base = fake_directory(body).await;
    let ctx = build_ctx_from_directory(&base, None)
        .await
        .expect("build ctx");

    let err = ctx
        .send_message("http://evil.example:8080", "hi", None, None, None)
        .await
        .unwrap_err();
    assert!(err.contains("no A2A agent named"), "got: {err}");
}

#[test]
fn debug_constants_signature() {
    assert_eq!(MAX_HOP, 4);
}
