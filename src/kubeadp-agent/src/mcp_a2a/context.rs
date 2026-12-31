//! MCP stdio entry for the A2A sending side (`kubeadp-agent mcp-a2a`).
//!
//! Peer discovery is implemented here (the real source passed to
//! [`crate::core::a2a::client::build_ctx_from_directory`]): it reads the
//! operator's directory — the authoritative peer index over Agents,
//! AgentSessions and Jobs served at `GET /api/v1/a2a/v1/directory` (SPEC
//! §7.7/§7.9) — and builds the agent registry from it. Discovery never talks
//! to the Kubernetes API. The operator base URL comes from
//! `KUBEADP_A2A_OPERATOR_URL` (injected by the controller, or `A2A_KUBE_API`
//! for tests) and directory requests authenticate with the agent's own mesh
//! token (`KUBEADP_A2A_SA_TOKEN_FILE`, falling back to the in-cluster
//! service-account token).

use crate::core::a2a::client::{A2A_OPERATOR_URL_ENV, A2A_SA_TOKEN_FILE_ENV, SA_TOKEN_PATH};

/// Build the MCP server around a freshly-discovered A2A client context.
///
/// A discovery failure at startup (e.g. the MCP client is being set up before
/// the operator is reachable) does not kill the server: it starts with an
/// empty registry and every tool reports its error, which is far friendlier
/// for a stdio MCP client than an immediate exit. When the static `A2A_PEERS`
/// registry is configured, the fallback uses ONLY that registry (so a
/// sandboxed job with no operator access still gets its configured peers),
/// rather than an empty one.
pub async fn build_server(
    operator_url: Option<String>,
) -> Result<crate::mcp_a2a::A2aMcpServer, Box<dyn std::error::Error + Send + Sync>> {
    // The operator base URL: the explicit parameter (test-hooks) wins, else
    // `KUBEADP_A2A_OPERATOR_URL` (injected into pods by the controller).
    let operator_url = match operator_url {
        Some(url) => Some(url),
        None => std::env::var(A2A_OPERATOR_URL_ENV).ok(),
    };
    let operator_url = operator_url.unwrap_or_else(|| {
        tracing::warn!(
            component = "mcp-a2a",
            env = A2A_OPERATOR_URL_ENV,
            error = "operator URL env not set",
            action = "degraded",
            "using empty operator URL"
        );
        String::new()
    });

    let ctx = match crate::core::a2a::client::build_ctx_from_directory(
        &operator_url,
        directory_token().as_deref(),
    )
    .await
    {
        Ok(ctx) => ctx,
        Err(e) => {
            tracing::warn!(
                component = "mcp-a2a",
                error = %e,
                action = "degraded",
                "agent discovery failed; starting with a fallback registry"
            );
            let fallback = crate::core::a2a::client::static_peers_ctx();
            if fallback.list_agents().is_empty() {
                tracing::warn!(
                    component = "mcp-a2a",
                    error = "no static A2A_PEERS configured",
                    action = "degraded",
                    "starting with an empty registry"
                );
            } else {
                tracing::info!(
                    component = "mcp-a2a",
                    count = fallback.list_agents().len(),
                    "using static A2A_PEERS fallback registry"
                );
            }
            fallback
        }
    };
    Ok(crate::mcp_a2a::A2aMcpServer::new(ctx))
}

/// The token used to authenticate directory requests: the agent's own mesh
/// token (`KUBEADP_A2A_SA_TOKEN_FILE`), falling back to the in-cluster
/// service-account token.
fn directory_token() -> Option<String> {
    std::env::var(A2A_SA_TOKEN_FILE_ENV)
        .ok()
        .and_then(|p| read_optional(&p))
        .or_else(|| read_optional(SA_TOKEN_PATH))
}

fn read_optional(path: &str) -> Option<String> {
    std::fs::read_to_string(path)
        .ok()
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn optional_read_trims() {
        let dir = tempfile::tempdir().unwrap();
        let p = dir.path().join("x");
        std::fs::write(&p, "  value  \n").unwrap();
        assert_eq!(
            read_optional(p.to_str().unwrap()),
            Some("value".to_string())
        );
        assert_eq!(read_optional("/nonexistent/path"), None);
    }

    /// `static_peers_ctx` builds a context purely from `A2A_PEERS` (the
    /// no-operator fallback): the static entries become the registry and the
    /// self-name is honoured as-is.
    #[test]
    fn static_peers_ctx_registers_configured_peers() {
        let _g = crate::test_env_lock();
        use crate::core::a2a::client::A2A_PEERS_ENV;

        std::env::set_var(
            A2A_PEERS_ENV,
            "worker=http://worker.invalid:8002, other/agent=http://agent.invalid:8002",
        );
        std::env::set_var("A2A_SELF_NAME", "kubeadp-agent-worker-service/job-a1");
        let ctx = crate::core::a2a::client::static_peers_ctx();
        let agents = ctx.list_agents();
        let names: Vec<&str> = agents.iter().map(|a| a.name.as_str()).collect();
        assert!(
            names.contains(&"worker") && names.contains(&"agent"),
            "static peers are registered: {names:?}"
        );
        // The per-job self-name survives into the context.
        assert_eq!(
            ctx.self_name(),
            "kubeadp-agent-worker-service/job-a1",
            "per-job self-name is honoured"
        );
        // A bare peer is placed in the pod namespace when known.
        let worker = ctx
            .list_agents()
            .into_iter()
            .find(|a| a.name == "worker")
            .expect("worker peer present");
        std::env::remove_var(A2A_PEERS_ENV);
        std::env::remove_var("A2A_SELF_NAME");
        if std::fs::read_to_string("/var/run/secrets/kubernetes.io/serviceaccount/namespace")
            .ok()
            .map(|s| s.trim().to_string())
            .filter(|s| !s.is_empty())
            .is_some()
        {
            assert!(
                !worker.namespace.is_empty(),
                "bare peer gets the pod namespace"
            );
        }
    }

    /// `directory_token` prefers the projected mesh token file over the
    /// in-cluster service-account token and ignores empty files.
    #[test]
    fn directory_token_prefers_mesh_token_file() {
        let _g = crate::test_env_lock();
        let dir = tempfile::tempdir().unwrap();
        let mesh = dir.path().join("mesh-token");
        std::fs::write(&mesh, "mesh-token-value\n").unwrap();
        let old_mesh = std::env::var_os(A2A_SA_TOKEN_FILE_ENV);
        std::env::set_var(A2A_SA_TOKEN_FILE_ENV, mesh.to_str().unwrap());
        assert_eq!(directory_token(), Some("mesh-token-value".to_string()));
        match old_mesh {
            Some(v) => std::env::set_var(A2A_SA_TOKEN_FILE_ENV, v),
            None => std::env::remove_var(A2A_SA_TOKEN_FILE_ENV),
        }
    }
}
