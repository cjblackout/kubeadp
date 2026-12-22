//! Cluster-plane REST client and output formatting (Phase C3).
//!
//! Talks to the operator server REST API (`internal/server`) using `ureq`.

use anyhow::{anyhow, Context, Result};
use clap::ValueEnum;
use rustls::pki_types::pem::PemObject;
use serde_json::Value;
use std::io::Write;
use std::sync::Arc;
use std::thread;
use std::time::Duration;

#[derive(Debug, Clone, Copy, PartialEq, Eq, ValueEnum)]
pub enum OutputFormat {
    Table,
    Wide,
    Json,
    Yaml,
    Name,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum ResourceKind {
    Agents,
    Jobs,
    Templates,
    Sessions,
    Projects,
    Teams,
    Registries,
    Cronjobs,
}

impl ResourceKind {
    pub fn parse(s: &str) -> Result<Self> {
        match s.to_ascii_lowercase().as_str() {
            "agent" | "agents" => Ok(Self::Agents),
            "job" | "jobs" => Ok(Self::Jobs),
            "template" | "templates" | "agenttemplate" | "agenttemplates" => Ok(Self::Templates),
            "session" | "sessions" | "agentsession" | "agentsessions" => Ok(Self::Sessions),
            "project" | "projects" => Ok(Self::Projects),
            "team" | "teams" => Ok(Self::Teams),
            "registry" | "registries" => Ok(Self::Registries),
            "cronjob" | "cronjobs" => Ok(Self::Cronjobs),
            _ => Err(anyhow!(
                "unknown resource '{}'; expected one of: agents, jobs, templates, sessions, projects, teams, registries, cronjobs",
                s
            )),
        }
    }
}

/// Connect timeout for every cluster-plane request.
const CONNECT_TIMEOUT: Duration = Duration::from_secs(10);
/// Overall (total) timeout for every cluster-plane request, covering DNS
/// resolution, the connection, redirects and reading the body.
const TOTAL_TIMEOUT: Duration = Duration::from_secs(120);

pub struct ClusterClient {
    base_url: String,
    token: Option<String>,
    agent: ureq::Agent,
}

impl ClusterClient {
    /// Build a client for `base_url`. When the base URL is HTTPS and a
    /// `ca_bundle` path is given, the bundle is loaded and trusted for
    /// server verification; a missing or malformed bundle is a hard error.
    /// The agent carries a connect timeout and a total timeout on every
    /// request so a slow or unreachable operator can never hang the CLI.
    pub fn new(
        base_url: impl Into<String>,
        token: Option<String>,
        ca_bundle: Option<&str>,
    ) -> Result<Self> {
        let base_url = base_url.into().trim_end_matches('/').to_string();
        let agent = Self::build_agent(&base_url, ca_bundle, CONNECT_TIMEOUT, TOTAL_TIMEOUT)?;
        Ok(Self {
            base_url,
            token,
            agent,
        })
    }

    fn build_agent(
        base_url: &str,
        ca_bundle: Option<&str>,
        connect_timeout: Duration,
        total_timeout: Duration,
    ) -> Result<ureq::Agent> {
        let mut builder = ureq::AgentBuilder::new()
            .timeout_connect(connect_timeout)
            .timeout(total_timeout);
        if base_url.starts_with("https://") {
            if let Some(path) = ca_bundle {
                builder = builder.tls_config(Self::build_tls_config(path)?);
            }
        }
        Ok(builder.build())
    }

    /// Build a rustls client config that trusts the webpki default root set
    /// plus the certificates in the PEM file at `path` (additive: the bundle
    /// augments, never replaces, the built-in roots).
    fn build_tls_config(path: &str) -> Result<Arc<rustls::ClientConfig>> {
        let pem = std::fs::read_to_string(path)
            .with_context(|| format!("failed to read CA bundle '{}'", path))?;
        let roots = Self::load_roots(&pem)
            .with_context(|| format!("failed to parse a certificate in CA bundle '{}'", path))?;
        // Name the `ring` provider explicitly: the test binary compiles both
        // `ring` and `aws-lc-rs` (the a2a tree), so rustls cannot auto-detect a
        // single process-level provider and `ClientConfig::builder()` would
        // panic. `ring` is this crate's single crypto provider.
        let provider = Arc::new(rustls::crypto::ring::default_provider());
        let config = rustls::ClientConfig::builder_with_provider(provider)
            .with_safe_default_protocol_versions()?
            .with_root_certificates(roots)
            .with_no_client_auth();
        Ok(Arc::new(config))
    }

    /// Build the root cert store from the webpki default roots plus every
    /// certificate in the PEM document `pem` (additive: the bundle augments,
    /// never replaces, the built-in roots). An empty document yields just the
    /// default roots.
    fn load_roots(pem: &str) -> Result<rustls::RootCertStore> {
        let mut roots = rustls::RootCertStore::empty();
        for anchor in webpki_roots::TLS_SERVER_ROOTS {
            roots.roots.push(anchor.clone());
        }
        for cert in rustls::pki_types::CertificateDer::pem_slice_iter(pem.as_bytes()) {
            roots.add(cert?)?;
        }
        Ok(roots)
    }

    pub fn list_path(kind: ResourceKind, namespace: &str, all_namespaces: bool) -> Result<String> {
        if all_namespaces {
            return match kind {
                ResourceKind::Agents => Ok("/api/v1/agents".to_string()),
                ResourceKind::Jobs => Ok("/api/v1/jobs".to_string()),
                ResourceKind::Templates => Ok("/api/v1/agenttemplates".to_string()),
                ResourceKind::Sessions => Ok("/api/v1/agentsessions".to_string()),
                ResourceKind::Registries => Ok("/api/v1/registries".to_string()),
                ResourceKind::Cronjobs => Ok("/api/v1/cronjobs".to_string()),
                ResourceKind::Projects | ResourceKind::Teams => Err(anyhow!(
                    "--all-namespaces is not supported for this resource (no cluster-wide route in operator REST API)"
                )),
            };
        }
        Ok(match kind {
            ResourceKind::Agents => format!("/api/v1/namespaces/{}/agents/", namespace),
            ResourceKind::Jobs => format!("/api/v1/namespaces/{}/jobs/", namespace),
            ResourceKind::Templates => format!("/api/v1/namespaces/{}/agenttemplates/", namespace),
            ResourceKind::Sessions => format!("/api/v1/namespaces/{}/agentsessions/", namespace),
            ResourceKind::Projects => format!("/api/v1/namespaces/{}/projects", namespace),
            ResourceKind::Teams => format!("/api/v1/namespaces/{}/teams/", namespace),
            ResourceKind::Registries => format!("/api/v1/namespaces/{}/registries/", namespace),
            ResourceKind::Cronjobs => format!("/api/v1/namespaces/{}/cronjobs/", namespace),
        })
    }

    pub fn get_path(kind: ResourceKind, namespace: &str, name: &str) -> String {
        match kind {
            ResourceKind::Agents => format!("/api/v1/namespaces/{}/agents/{}", namespace, name),
            ResourceKind::Jobs => format!("/api/v1/namespaces/{}/jobs/{}", namespace, name),
            ResourceKind::Templates => {
                format!("/api/v1/namespaces/{}/agenttemplates/{}", namespace, name)
            }
            ResourceKind::Sessions => {
                format!("/api/v1/namespaces/{}/agentsessions/{}", namespace, name)
            }
            ResourceKind::Projects => format!("/api/v1/namespaces/{}/projects/{}", namespace, name),
            ResourceKind::Teams => format!("/api/v1/namespaces/{}/teams/{}", namespace, name),
            ResourceKind::Registries => {
                format!("/api/v1/namespaces/{}/registries/{}", namespace, name)
            }
            ResourceKind::Cronjobs => {
                format!("/api/v1/namespaces/{}/cronjobs/{}", namespace, name)
            }
        }
    }

    pub fn get_json(&self, path: &str) -> Result<Value> {
        let url = format!("{}{}", self.base_url, path);
        let mut req = self.agent.get(&url);
        if let Some(tok) = &self.token {
            req = req.set("Authorization", &format!("Bearer {}", tok));
        }
        let resp = req.call().map_err(|e| match e {
            ureq::Error::Status(code, r) => {
                let body = r.into_string().unwrap_or_default();
                anyhow!("HTTP {} from {}: {}", code, path, body.trim())
            }
            ureq::Error::Transport(t) => anyhow!("request to {} failed: {}", url, t),
        })?;
        let val: Value = resp
            .into_json()
            .with_context(|| format!("invalid JSON from {}", path))?;
        Ok(val)
    }

    pub fn get_text(&self, path: &str) -> Result<String> {
        let url = format!("{}{}", self.base_url, path);
        let mut req = self.agent.get(&url);
        if let Some(tok) = &self.token {
            req = req.set("Authorization", &format!("Bearer {}", tok));
        }
        let resp = req.call().map_err(|e| match e {
            ureq::Error::Status(code, r) => {
                let body = r.into_string().unwrap_or_default();
                anyhow!("HTTP {} from {}: {}", code, path, body.trim())
            }
            ureq::Error::Transport(t) => anyhow!("request to {} failed: {}", url, t),
        })?;
        resp.into_string()
            .with_context(|| format!("invalid text from {}", path))
    }

    pub fn post_json(&self, path: &str, body: Option<&Value>) -> Result<Value> {
        let url = format!("{}{}", self.base_url, path);
        let mut req = self.agent.post(&url);
        if let Some(tok) = &self.token {
            req = req.set("Authorization", &format!("Bearer {}", tok));
        }
        let resp = match body {
            Some(b) => req.send_json(b),
            None => req.send_json(serde_json::json!({})),
        }
        .map_err(|e| match e {
            ureq::Error::Status(code, r) => {
                let body = r.into_string().unwrap_or_default();
                anyhow!("HTTP {} from {}: {}", code, path, body.trim())
            }
            ureq::Error::Transport(t) => anyhow!("request to {} failed: {}", url, t),
        })?;
        let text = resp.into_string().unwrap_or_default();
        if text.trim().is_empty() {
            return Ok(serde_json::json!({ "ok": true }));
        }
        serde_json::from_str(&text).with_context(|| format!("invalid JSON from {}", path))
    }

    pub fn delete_json(&self, path: &str) -> Result<Value> {
        let url = format!("{}{}", self.base_url, path);
        let mut req = self.agent.delete(&url);
        if let Some(tok) = &self.token {
            req = req.set("Authorization", &format!("Bearer {}", tok));
        }
        let resp = req.call().map_err(|e| match e {
            ureq::Error::Status(code, r) => {
                let body = r.into_string().unwrap_or_default();
                anyhow!("HTTP {} from {}: {}", code, path, body.trim())
            }
            ureq::Error::Transport(t) => anyhow!("request to {} failed: {}", url, t),
        })?;
        let text = resp.into_string().unwrap_or_default();
        if text.trim().is_empty() {
            return Ok(serde_json::json!({ "ok": true }));
        }
        serde_json::from_str(&text).with_context(|| format!("invalid JSON from {}", path))
    }
}

pub fn run_get(
    client: &ClusterClient,
    kind: ResourceKind,
    name: Option<&str>,
    namespace: &str,
    all_namespaces: bool,
    output: OutputFormat,
    watch: bool,
) -> Result<()> {
    let path = match name {
        Some(n) => ClusterClient::get_path(kind, namespace, n),
        None => ClusterClient::list_path(kind, namespace, all_namespaces)?,
    };

    let mut last_rendered = String::new();
    loop {
        let val = client.get_json(&path)?;
        let rendered = render_value(&val, output);
        if !watch || rendered != last_rendered {
            println!("{}", rendered);
            std::io::stdout().flush().ok();
            last_rendered = rendered;
        }
        if !watch {
            break;
        }
        thread::sleep(Duration::from_secs(2));
    }
    Ok(())
}

pub fn render_value(val: &Value, output: OutputFormat) -> String {
    match output {
        OutputFormat::Json => {
            serde_json::to_string_pretty(val).unwrap_or_else(|_| "{}".to_string())
        }
        OutputFormat::Yaml => to_yaml(val, 0),
        OutputFormat::Table => render_table(val, false),
        OutputFormat::Wide => render_table(val, true),
        OutputFormat::Name => render_names(val),
    }
}

fn render_names(val: &Value) -> String {
    let items: Vec<&Value> = if let Some(arr) = val.as_array() {
        arr.iter().collect()
    } else if let Some(arr) = val.get("items").and_then(Value::as_array) {
        arr.iter().collect()
    } else if val.is_object() {
        vec![val]
    } else {
        vec![]
    };
    items
        .into_iter()
        .filter_map(|item| {
            str_field(item, &["name"])
                .or_else(|| str_field(item, &["metadata", "name"]))
                .or_else(|| str_field(item, &["group"]))
        })
        .collect::<Vec<_>>()
        .join("\n")
}

fn render_table(val: &Value, wide: bool) -> String {
    let items: Vec<&Value> = if let Some(arr) = val.as_array() {
        arr.iter().collect()
    } else if let Some(arr) = val.get("items").and_then(Value::as_array) {
        arr.iter().collect()
    } else if val.is_object() {
        vec![val]
    } else {
        vec![]
    };

    if items.is_empty() {
        return "No resources found.".to_string();
    }

    let mut rows: Vec<Vec<String>> = Vec::with_capacity(items.len() + 1);
    if wide {
        rows.push(vec![
            "NAME".into(),
            "NAMESPACE".into(),
            "STATUS".into(),
            "CREATED".into(),
        ]);
    } else {
        rows.push(vec!["NAME".into(), "NAMESPACE".into(), "STATUS".into()]);
    }

    for item in items {
        let name = str_field(item, &["name"])
            .or_else(|| str_field(item, &["metadata", "name"]))
            .or_else(|| str_field(item, &["group"]))
            .unwrap_or("-");
        let ns = str_field(item, &["namespace"])
            .or_else(|| str_field(item, &["metadata", "namespace"]))
            .unwrap_or("-");
        let status = str_field(item, &["phase"])
            .or_else(|| str_field(item, &["status", "phase"]))
            .or_else(|| str_field(item, &["state"]))
            .unwrap_or("-");

        if wide {
            let created = str_field(item, &["createdAt"])
                .or_else(|| str_field(item, &["metadata", "creationTimestamp"]))
                .unwrap_or("-");
            rows.push(vec![
                name.to_string(),
                ns.to_string(),
                status.to_string(),
                created.to_string(),
            ]);
        } else {
            rows.push(vec![name.to_string(), ns.to_string(), status.to_string()]);
        }
    }

    let cols = rows[0].len();
    let mut widths = vec![0usize; cols];
    for row in &rows {
        for (i, cell) in row.iter().enumerate() {
            widths[i] = widths[i].max(cell.len());
        }
    }

    let mut out = String::new();
    for (r_idx, row) in rows.iter().enumerate() {
        if r_idx > 0 {
            out.push('\n');
        }
        for (i, cell) in row.iter().enumerate() {
            if i + 1 == cols {
                out.push_str(cell);
            } else {
                out.push_str(&format!("{:<width$}  ", cell, width = widths[i]));
            }
        }
    }
    out
}

fn str_field<'a>(val: &'a Value, path: &[&str]) -> Option<&'a str> {
    let mut cur = val;
    for key in path {
        cur = cur.get(*key)?;
    }
    cur.as_str()
}

fn to_yaml(val: &Value, indent: usize) -> String {
    let pad = "  ".repeat(indent);
    match val {
        Value::Null => "null".to_string(),
        Value::Bool(b) => b.to_string(),
        Value::Number(n) => n.to_string(),
        Value::String(s) => {
            if s.is_empty() || s.contains('\n') || s.contains(": ") || s.starts_with('#') {
                serde_json::to_string(s).unwrap_or_else(|_| format!("\"{}\"", s))
            } else {
                s.clone()
            }
        }
        Value::Array(arr) => {
            if arr.is_empty() {
                return "[]".to_string();
            }
            let mut out = String::new();
            for (i, item) in arr.iter().enumerate() {
                if i > 0 {
                    out.push('\n');
                }
                match item {
                    Value::Object(_) | Value::Array(_) => {
                        out.push_str(&format!("{}-\n{}", pad, to_yaml(item, indent + 1)));
                    }
                    _ => {
                        out.push_str(&format!("{}- {}", pad, to_yaml(item, indent + 1)));
                    }
                }
            }
            out
        }
        Value::Object(map) => {
            if map.is_empty() {
                return "{}".to_string();
            }
            let mut out = String::new();
            for (i, (k, v)) in map.iter().enumerate() {
                if i > 0 {
                    out.push('\n');
                }
                match v {
                    Value::Object(m) if !m.is_empty() => {
                        out.push_str(&format!("{}{}:\n{}", pad, k, to_yaml(v, indent + 1)));
                    }
                    Value::Array(a) if !a.is_empty() => {
                        out.push_str(&format!("{}{}:\n{}", pad, k, to_yaml(v, indent + 1)));
                    }
                    _ => {
                        out.push_str(&format!("{}{}: {}", pad, k, to_yaml(v, indent + 1)));
                    }
                }
            }
            out
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::{BufRead, BufReader};
    use std::net::TcpListener;

    fn spawn_canned_server(expected_path: &'static str, body: &'static str) -> String {
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = listener.local_addr().unwrap();
        thread::spawn(move || {
            if let Ok((mut stream, _)) = listener.accept() {
                let mut reader = BufReader::new(stream.try_clone().unwrap());
                let mut req_line = String::new();
                let _ = reader.read_line(&mut req_line);
                let mut auth_seen = false;
                loop {
                    let mut line = String::new();
                    let n = reader.read_line(&mut line).unwrap_or(0);
                    if n == 0 || line == "\r\n" {
                        break;
                    }
                    if line
                        .to_ascii_lowercase()
                        .starts_with("authorization: bearer tok-123")
                    {
                        auth_seen = true;
                    }
                }
                let status = if req_line.contains(expected_path) && auth_seen {
                    "200 OK"
                } else {
                    "404 Not Found"
                };
                let resp = format!(
                    "HTTP/1.1 {}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
                    status,
                    body.len(),
                    body
                );
                let _ = stream.write_all(resp.as_bytes());
            }
        });
        format!("http://{}", addr)
    }

    #[test]
    fn cluster_client_fetches_and_renders_formats() {
        let url = spawn_canned_server(
            "/api/v1/namespaces/default/agents/",
            r#"[{"name":"dev-agent","namespace":"default","phase":"Ready"}]"#,
        );
        let client = ClusterClient::new(url, Some("tok-123".to_string()), None).unwrap();
        let path = ClusterClient::list_path(ResourceKind::Agents, "default", false).unwrap();
        let val = client.get_json(&path).unwrap();

        let table = render_value(&val, OutputFormat::Table);
        assert!(table.contains("NAME"));
        assert!(table.contains("dev-agent"));

        let yaml = render_value(&val, OutputFormat::Yaml);
        assert!(yaml.contains("name: dev-agent"));

        let json = render_value(&val, OutputFormat::Json);
        assert!(json.contains("\"dev-agent\""));
    }

    // Build a client with caller-chosen timeouts so the tests never have to
    // wait the production 120s total timeout. Child modules can reach the
    // parent's private `build_agent` and struct fields.
    fn client_with_timeouts(base_url: &str, connect: Duration, total: Duration) -> ClusterClient {
        let agent = ClusterClient::build_agent(base_url, None, connect, total).unwrap();
        ClusterClient {
            base_url: base_url.trim_end_matches('/').to_string(),
            token: None,
            agent,
        }
    }

    #[test]
    fn cluster_client_respects_total_timeout_on_unresponsive_server() {
        // Accept the TCP connection but never send a response: without a total
        // timeout the request would block on the read forever.
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = listener.local_addr().unwrap();
        thread::spawn(move || {
            let _ = listener.accept();
            loop {
                thread::sleep(Duration::from_millis(50));
            }
        });
        let client = client_with_timeouts(
            &format!("http://{}", addr),
            Duration::from_secs(1),
            Duration::from_secs(1),
        );

        let start = std::time::Instant::now();
        let err = client
            .get_json("/api/v1/namespaces/default/agents/")
            .unwrap_err();
        let elapsed = start.elapsed();

        // The request must fail as a transport error, and must not hang.
        assert!(err.to_string().contains("request to"), "got: {err}");
        assert!(
            elapsed < Duration::from_secs(10),
            "request took {elapsed:?}, expected to be bounded by the total timeout"
        );
    }

    #[test]
    fn tls_config_rejects_missing_bundle() {
        let err = ClusterClient::build_tls_config("/nonexistent/ca-bundle.pem").unwrap_err();
        assert!(err.to_string().contains("CA bundle"), "got: {err}");
    }

    #[test]
    fn tls_config_rejects_malformed_pem() {
        let dir = std::env::temp_dir().join(format!("kubeadp-cli-tls-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let path = dir.join("bad.pem");
        std::fs::write(
            &path,
            "-----BEGIN CERTIFICATE-----\nnot-base64-data\n-----END CERTIFICATE-----\n",
        )
        .unwrap();
        let err = ClusterClient::build_tls_config(path.to_str().unwrap()).unwrap_err();
        assert!(err.to_string().contains("CA bundle"), "got: {err}");
        let _ = std::fs::remove_file(&path);
    }

    #[test]
    fn tls_config_accepts_empty_bundle_additive_to_defaults() {
        // An empty (but readable) bundle must not error: it contributes no
        // certificates but the webpki default roots are still loaded.
        let dir = std::env::temp_dir().join(format!("kubeadp-cli-tls-{}", std::process::id()));
        std::fs::create_dir_all(&dir).unwrap();
        let path = dir.join("empty.pem");
        std::fs::write(&path, "").unwrap();
        let _config = ClusterClient::build_tls_config(path.to_str().unwrap()).unwrap();
        let _ = std::fs::remove_file(&path);
    }

    #[test]
    fn load_roots_keeps_webpki_defaults_for_empty_bundle() {
        // An empty PEM document contributes no certificates, but the webpki
        // default roots are still present in the store.
        let roots = ClusterClient::load_roots("").unwrap();
        assert!(
            roots.len() >= 100,
            "expected the webpki default roots, got {}",
            roots.len()
        );
    }

    #[test]
    fn parses_and_paths_registries_and_cronjobs() {
        assert!(matches!(
            ResourceKind::parse("registry").unwrap(),
            ResourceKind::Registries
        ));
        assert!(matches!(
            ResourceKind::parse("registries").unwrap(),
            ResourceKind::Registries
        ));
        assert!(matches!(
            ResourceKind::parse("cronjob").unwrap(),
            ResourceKind::Cronjobs
        ));
        assert!(matches!(
            ResourceKind::parse("cronjobs").unwrap(),
            ResourceKind::Cronjobs
        ));
        assert!(ResourceKind::parse("unknown").is_err());

        let ns_list = ClusterClient::list_path(ResourceKind::Registries, "default", false).unwrap();
        assert_eq!(ns_list, "/api/v1/namespaces/default/registries/");
        let all_list = ClusterClient::list_path(ResourceKind::Registries, "default", true).unwrap();
        assert_eq!(all_list, "/api/v1/registries");
        assert_eq!(
            ClusterClient::get_path(ResourceKind::Registries, "default", "reg-1"),
            "/api/v1/namespaces/default/registries/reg-1"
        );

        let ns_list = ClusterClient::list_path(ResourceKind::Cronjobs, "default", false).unwrap();
        assert_eq!(ns_list, "/api/v1/namespaces/default/cronjobs/");
        let all_list = ClusterClient::list_path(ResourceKind::Cronjobs, "default", true).unwrap();
        assert_eq!(all_list, "/api/v1/cronjobs");
        assert_eq!(
            ClusterClient::get_path(ResourceKind::Cronjobs, "default", "cj-1"),
            "/api/v1/namespaces/default/cronjobs/cj-1"
        );
    }
}
