//! Cluster-plane REST client and output formatting (Phase C3).
//!
//! Talks to the operator server REST API (`internal/server`) using `ureq`.

use anyhow::{anyhow, Context, Result};
use clap::ValueEnum;
use rustls::pki_types::pem::PemObject;
use serde_json::Value;
use std::io::{BufRead, BufReader, IsTerminal, Read, Write};
use std::sync::Arc;
use std::thread;
use std::time::Duration;

/// Typed HTTP error carrying the status code so callers (such as `job wait`)
/// can distinguish transient errors (429/502/503/504) from permanent ones
/// (401/403/404).
#[derive(Debug)]
pub struct HttpStatusError {
    pub status: u16,
    pub path: String,
    pub body: String,
    pub request_id: Option<String>,
}

impl std::fmt::Display for HttpStatusError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(
            f,
            "HTTP {} from {}: {}",
            self.status,
            self.path,
            self.body.trim()
        )?;
        match &self.request_id {
            Some(id) => write!(f, " (requestId: {id})"),
            None => Ok(()),
        }
    }
}

impl std::error::Error for HttpStatusError {}

impl HttpStatusError {
    /// Returns true when the error is transient and safe to retry (429, 502,
    /// 503, 504).
    pub fn is_retryable(&self) -> bool {
        matches!(self.status, 429 | 502 | 503 | 504)
    }
}

/// Returns true when an error returned by `ClusterClient` is transient
/// (network/transport error, timeout, or HTTP 429/502/503/504).
pub fn is_retryable_error(err: &anyhow::Error) -> bool {
    if let Some(http_err) = err.downcast_ref::<HttpStatusError>() {
        return http_err.is_retryable();
    }
    // Any non-HTTP-status error from ClusterClient is a transport/IO error.
    true
}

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
            "cronjob" | "cronjobs" => Ok(Self::Cronjobs),
            _ => Err(anyhow!(
                "unknown resource '{}'; expected one of: agents, jobs, templates, sessions, projects, teams, cronjobs",
                s
            )),
        }
    }

    /// JSON field name wrapping the array in the operator server's list response.
    pub fn list_key(self) -> &'static str {
        match self {
            Self::Agents => "agents",
            Self::Jobs => "jobs",
            Self::Templates => "templates",
            Self::Sessions => "sessions",
            Self::Projects => "projects",
            Self::Teams => "teams",
            Self::Cronjobs => "cronJobs",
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
    ca_bundle: Option<String>,
    agent: ureq::Agent,
    stream_agent: ureq::Agent,
}

impl ClusterClient {
    /// Build a client for `base_url`. When the base URL is HTTPS and a
    /// `ca_bundle` path is given, the bundle is loaded and trusted for
    /// server verification; a missing or malformed bundle is a hard error.
    /// The agent carries a connect timeout and a total timeout on every
    /// request so a slow or unreachable operator can never hang the CLI.
    /// `stream_agent` shares the same TLS configuration with no total read
    /// timeout so SSE streams (`logs --follow`, `watch`) stay open until EOF,
    /// job completion, or a caller-side `--timeout`.
    pub fn new(
        base_url: impl Into<String>,
        token: Option<String>,
        ca_bundle: Option<&str>,
    ) -> Result<Self> {
        let base_url = base_url.into().trim_end_matches('/').to_string();
        let agent = Self::build_agent(&base_url, ca_bundle, CONNECT_TIMEOUT, Some(TOTAL_TIMEOUT))?;
        let stream_agent = Self::build_agent(&base_url, ca_bundle, CONNECT_TIMEOUT, None)?;
        Ok(Self {
            base_url,
            token,
            ca_bundle: ca_bundle.map(ToString::to_string),
            agent,
            stream_agent,
        })
    }

    pub fn base_url(&self) -> &str {
        &self.base_url
    }

    pub fn token(&self) -> Option<&str> {
        self.token.as_deref()
    }

    /// The TLS settings of this client for connections other than requests.
    pub fn tls_config(&self) -> Result<Arc<rustls::ClientConfig>> {
        match self.ca_bundle.as_deref() {
            Some(path) => Self::build_tls_config(path),
            None => Self::tls_config_with(Self::load_roots("")?),
        }
    }

    fn build_agent(
        base_url: &str,
        ca_bundle: Option<&str>,
        connect_timeout: Duration,
        total_timeout: Option<Duration>,
    ) -> Result<ureq::Agent> {
        let mut builder = ureq::AgentBuilder::new().timeout_connect(connect_timeout);
        if let Some(t) = total_timeout {
            builder = builder.timeout(t);
        }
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
        Self::tls_config_with(roots)
    }

    fn tls_config_with(roots: rustls::RootCertStore) -> Result<Arc<rustls::ClientConfig>> {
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
            ureq::Error::Status(code, r) => format_status_error(code, path, r),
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
            ureq::Error::Status(code, r) => format_status_error(code, path, r),
            ureq::Error::Transport(t) => anyhow!("request to {} failed: {}", url, t),
        })?;
        resp.into_string()
            .with_context(|| format!("invalid text from {}", path))
    }

    /// Perform a streaming GET request with no total read timeout. Returns a
    /// buffered reader over the response body so SSE callers can consume lines
    /// incrementally.
    pub fn stream_get(&self, path: &str) -> Result<Box<dyn Read + Send + Sync + 'static>> {
        self.stream_get_with_read_timeout(path, None)
    }

    /// Perform a streaming GET request with an optional per-read timeout so
    /// callers enforcing a `--timeout` deadline wake up even when the server
    /// sends no data.
    pub fn stream_get_with_read_timeout(
        &self,
        path: &str,
        read_timeout: Option<Duration>,
    ) -> Result<Box<dyn Read + Send + Sync + 'static>> {
        let url = format!("{}{}", self.base_url, path);
        let req = match read_timeout {
            Some(rt) => {
                let mut builder = ureq::AgentBuilder::new()
                    .timeout_connect(CONNECT_TIMEOUT)
                    .timeout_read(rt);
                if self.base_url.starts_with("https://") {
                    if let Some(ca) = self.ca_bundle.as_deref() {
                        builder = builder.tls_config(Self::build_tls_config(ca)?);
                    }
                }
                builder.build().get(&url)
            }
            None => self.stream_agent.get(&url),
        };
        let mut req = req.set("Accept", "text/event-stream");
        if let Some(tok) = &self.token {
            req = req.set("Authorization", &format!("Bearer {}", tok));
        }
        let resp = req.call().map_err(|e| match e {
            ureq::Error::Status(code, r) => format_status_error(code, path, r),
            ureq::Error::Transport(t) => anyhow!("request to {} failed: {}", url, t),
        })?;
        Ok(resp.into_reader())
    }

    /// Perform a GET request and return the raw response bytes (used by
    /// `job export`).
    pub fn get_bytes(&self, path: &str) -> Result<Vec<u8>> {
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
        let mut buf = Vec::new();
        resp.into_reader()
            .read_to_end(&mut buf)
            .with_context(|| format!("failed to read response body from {}", path))?;
        Ok(buf)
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
            ureq::Error::Status(code, r) => format_status_error(code, path, r),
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
            ureq::Error::Status(code, r) => format_status_error(code, path, r),
            ureq::Error::Transport(t) => anyhow!("request to {} failed: {}", url, t),
        })?;
        let text = resp.into_string().unwrap_or_default();
        if text.trim().is_empty() {
            return Ok(serde_json::json!({ "ok": true }));
        }
        serde_json::from_str(&text).with_context(|| format!("invalid JSON from {}", path))
    }
}

fn format_status_error(code: u16, path: &str, r: ureq::Response) -> anyhow::Error {
    let request_id = r
        .header(crate::logging::REQUEST_ID_HEADER)
        .map(str::trim)
        .filter(|s| !s.is_empty())
        .map(str::to_string);
    let body = r.into_string().unwrap_or_default();
    anyhow::Error::new(HttpStatusError {
        status: code,
        path: path.to_string(),
        body,
        request_id,
    })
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
        let rendered = match name {
            Some(_) => render_item_value(&val, output, Some(kind))?,
            None => render_list_value(&val, kind.list_key(), output, Some(kind))?,
        };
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

/// Extract list entries from an operator server response. Accepts either a
/// top-level JSON array or an object whose `expected_key` field is an array
/// (or `null`, treated as empty for Go nil slices). Any other shape is an error.
pub fn extract_list_items<'a>(val: &'a Value, expected_key: &str) -> Result<Vec<&'a Value>> {
    if let Some(arr) = val.as_array() {
        return Ok(arr.iter().collect());
    }
    if let Some(map) = val.as_object() {
        if let Some(field) = map.get(expected_key) {
            if let Some(arr) = field.as_array() {
                return Ok(arr.iter().collect());
            }
            if field.is_null() {
                return Ok(vec![]);
            }
            return Err(anyhow!(
                "unexpected response shape: field '{}' is not an array",
                expected_key
            ));
        }
        let keys: Vec<&str> = map.keys().map(String::as_str).collect();
        return Err(anyhow!(
            "unexpected response shape: expected JSON array or object with field '{}', got keys {:?}",
            expected_key,
            keys
        ));
    }
    Err(anyhow!(
        "unexpected response shape: expected JSON array or object with field '{}'",
        expected_key
    ))
}

/// Render a list response using the server's envelope key `expected_key`.
/// `kind` selects the status-cell derivation for table output (jobs and
/// agents have kind-specific labels); `None` keeps the generic lookup.
pub fn render_list_value(
    val: &Value,
    expected_key: &str,
    output: OutputFormat,
    kind: Option<ResourceKind>,
) -> Result<String> {
    let items = extract_list_items(val, expected_key)?;
    match output {
        OutputFormat::Json => {
            Ok(serde_json::to_string_pretty(val).unwrap_or_else(|_| "{}".to_string()))
        }
        OutputFormat::Yaml => Ok(to_yaml(val, 0)),
        OutputFormat::Table => Ok(render_items_table(&items, false, kind)),
        OutputFormat::Wide => Ok(render_items_table(&items, true, kind)),
        OutputFormat::Name => Ok(render_items_names(&items)),
    }
}

/// Render a single resource response. `kind` selects the status-cell
/// derivation for table output; `None` keeps the generic lookup.
pub fn render_item_value(
    val: &Value,
    output: OutputFormat,
    kind: Option<ResourceKind>,
) -> Result<String> {
    if !val.is_object() {
        return Err(anyhow!(
            "unexpected response shape: expected JSON object for single resource"
        ));
    }
    match output {
        OutputFormat::Json => {
            Ok(serde_json::to_string_pretty(val).unwrap_or_else(|_| "{}".to_string()))
        }
        OutputFormat::Yaml => Ok(to_yaml(val, 0)),
        OutputFormat::Table => Ok(render_items_table(&[val], false, kind)),
        OutputFormat::Wide => Ok(render_items_table(&[val], true, kind)),
        OutputFormat::Name => Ok(render_items_names(&[val])),
    }
}

fn render_items_names(items: &[&Value]) -> String {
    items
        .iter()
        .filter_map(|item| {
            str_field(item, &["name"])
                .or_else(|| str_field(item, &["metadata", "name"]))
                .or_else(|| str_field(item, &["group"]))
        })
        .collect::<Vec<_>>()
        .join("\n")
}

fn render_items_table(items: &[&Value], wide: bool, kind: Option<ResourceKind>) -> String {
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
        let display = str_field(item, &["displayName"]).unwrap_or_default();
        let shown = if display.is_empty() || display == name {
            name.to_string()
        } else {
            format!("{} ({})", display, name)
        };
        let ns = str_field(item, &["namespace"])
            .or_else(|| str_field(item, &["metadata", "namespace"]))
            .unwrap_or("-");
        let status = resource_status_label(kind, item);

        if wide {
            let created = str_field(item, &["createdAt"])
                .or_else(|| str_field(item, &["metadata", "creationTimestamp"]))
                .unwrap_or("-");
            rows.push(vec![
                shown.clone(),
                ns.to_string(),
                status.to_string(),
                created.to_string(),
            ]);
        } else {
            rows.push(vec![shown.clone(), ns.to_string(), status.to_string()]);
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

/// The STATUS cell for a resource of the given kind: jobs mirror the
/// console's job-state label (a `Completed` phase is refined by the worker
/// status, so a failed or stopped job is shown as such), agents report their
/// server readiness; other kinds keep the generic phase/state/outcome lookup.
fn resource_status_label(kind: Option<ResourceKind>, item: &Value) -> String {
    match kind {
        Some(ResourceKind::Jobs) => job_state_label(item),
        Some(ResourceKind::Agents) => {
            agent_state_label(item).unwrap_or_else(|| generic_status_label(item))
        }
        _ => generic_status_label(item),
    }
}

fn generic_status_label(item: &Value) -> String {
    str_field(item, &["phase"])
        .or_else(|| str_field(item, &["status", "phase"]))
        .or_else(|| str_field(item, &["state"]))
        .or_else(|| str_field(item, &["outcome"]))
        .unwrap_or("-")
        .to_string()
}

/// The job-state label for a Job, mirroring the console
/// (ui/src/utils/jobStatus.ts): the worker status refines the CR phase, so a
/// job that ended failed/stopped is not shown as a bare `Completed`.
fn job_state_label(item: &Value) -> String {
    let worker_status = str_field(item, &["worker", "status"])
        .map(|s| s.to_ascii_lowercase())
        .unwrap_or_default();
    match worker_status.as_str() {
        "killed" => return "Killed".to_string(),
        "lost" => return "Lost".to_string(),
        "paused" => return "Paused".to_string(),
        _ => {}
    }
    if worker_status == "running"
        && item
            .pointer("/worker/live/compacting")
            .and_then(Value::as_bool)
            == Some(true)
    {
        return "Compacting".to_string();
    }
    let phase = str_field(item, &["phase"]).unwrap_or("");
    if phase == "Completed" && !worker_status.is_empty() {
        return match worker_status.as_str() {
            "done" => "Completed",
            "failed" => "Failed",
            "incomplete" => "Incomplete",
            "self-terminated" => "Self-Terminated",
            "quota-exhausted" => "Quota Exhausted",
            _ => "Completed",
        }
        .to_string();
    }
    if phase.is_empty() {
        "Pending".to_string()
    } else {
        phase.to_string()
    }
}

/// The agent's server readiness from the `serverStatus` fields the server
/// reports per agent (None when the item carries no serverStatus).
fn agent_state_label(item: &Value) -> Option<String> {
    let server = item.get("serverStatus")?;
    let flag = |key: &str| server.get(key).and_then(Value::as_bool) == Some(true);
    let label = if flag("suspended") {
        "Suspended"
    } else if flag("deleting") {
        "Deleting"
    } else if flag("ready") {
        "Ready"
    } else {
        "Not ready"
    };
    Some(label.to_string())
}

/// The message of the terminal condition that says why a job did not
/// complete (`Succeeded` is `False` or `Stopped` is `True`), if any.
pub fn job_terminal_cause(val: &Value) -> Option<String> {
    let conditions = val.get("conditions")?.as_array()?;
    for condition in conditions {
        let unhealthy = matches!(
            (
                condition.get("type").and_then(Value::as_str),
                condition.get("status").and_then(Value::as_str),
            ),
            (Some("Succeeded"), Some("False")) | (Some("Stopped"), Some("True"))
        );
        if unhealthy {
            return condition
                .get("message")
                .and_then(Value::as_str)
                .map(str::to_string);
        }
    }
    None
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

/// Ask for interactive confirmation before a destructive action. Returns `Ok`
/// immediately when `yes` is set or when stdin/stderr is not a terminal.
pub fn confirm_deletion(yes: bool, question: &str) -> Result<()> {
    if yes {
        return Ok(());
    }
    if !(std::io::stdin().is_terminal() && std::io::stderr().is_terminal()) {
        return Ok(());
    }
    confirm_deletion_io(
        question,
        &mut std::io::stderr().lock(),
        &mut std::io::stdin().lock(),
    )
}

pub(crate) fn confirm_deletion_io(
    question: &str,
    out: &mut dyn Write,
    in_: &mut dyn Read,
) -> Result<()> {
    writeln!(out, "{question} [y/N]")?;
    out.flush()?;
    let mut reader = BufReader::new(in_);
    let mut line = String::new();
    reader.read_line(&mut line)?;
    let answer = line.trim().to_ascii_lowercase();
    if answer == "y" || answer == "yes" {
        Ok(())
    } else {
        Err(anyhow!("deletion cancelled"))
    }
}

/// Percent-encode a string for use in URL path or query parameters.
pub fn urlencode(input: &str) -> String {
    let mut out = String::with_capacity(input.len());
    for byte in input.bytes() {
        match byte {
            b'A'..=b'Z' | b'a'..=b'z' | b'0'..=b'9' | b'-' | b'_' | b'.' | b'~' => {
                out.push(byte as char);
            }
            _ => {
                out.push_str(&format!("%{byte:02X}"));
            }
        }
    }
    out
}

/// Parse a human-readable duration string (e.g. "30m", "2h", "90s", or bare
/// integer seconds) into seconds.
pub fn parse_duration_secs(s: &str) -> Option<u64> {
    let s = s.trim();
    if s.is_empty() {
        return None;
    }
    if let Ok(n) = s.parse::<u64>() {
        return Some(n);
    }
    if let Ok(dur) = crate::core::commands::gc::parse_duration_string(s) {
        if let Ok(secs) = dur.num_seconds().try_into() {
            return Some(secs);
        }
    }
    if !s.is_char_boundary(s.len() - 1) {
        return None;
    }
    let (digits, suffix) = s.split_at(s.len() - 1);
    let n: u64 = digits.parse().ok()?;
    match suffix {
        "s" => Some(n),
        "m" => n.checked_mul(60),
        "h" => n.checked_mul(3600),
        "d" => n.checked_mul(86400),
        _ => None,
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
            r#"{"agents":[{"name":"dev-agent","namespace":"default","contextsCount":0,"credentialsCount":0,"skillsCount":0,"pluginsCount":0,"createdAt":"2026-12-01T00:00:00Z"}],"total":1}"#,
        );
        let client = ClusterClient::new(url, Some("tok-123".to_string()), None).unwrap();
        let path = ClusterClient::list_path(ResourceKind::Agents, "default", false).unwrap();
        let val = client.get_json(&path).unwrap();

        let table = render_list_value(
            &val,
            ResourceKind::Agents.list_key(),
            OutputFormat::Table,
            None,
        )
        .unwrap();
        assert!(table.contains("NAME"));
        assert!(table.contains("dev-agent"));

        let yaml = render_list_value(
            &val,
            ResourceKind::Agents.list_key(),
            OutputFormat::Yaml,
            None,
        )
        .unwrap();
        assert!(yaml.contains("name: dev-agent"));

        let json = render_list_value(
            &val,
            ResourceKind::Agents.list_key(),
            OutputFormat::Json,
            None,
        )
        .unwrap();
        assert!(json.contains("\"dev-agent\""));
    }

    #[test]
    fn render_list_value_reads_real_server_envelopes_and_rejects_unknown_shapes() {
        let cases = [
            (
                ResourceKind::Agents.list_key(),
                r#"{"agents":[{"name":"worker-1","namespace":"default","contextsCount":0,"credentialsCount":0,"skillsCount":0,"pluginsCount":0,"createdAt":"2026-12-01T00:00:00Z"}],"total":1}"#,
                "worker-1",
            ),
            (
                ResourceKind::Jobs.list_key(),
                r#"{"jobs":[{"name":"job-1","namespace":"default","phase":"Running","createdAt":"2026-12-01T00:00:00Z"}],"total":1}"#,
                "job-1",
            ),
            (
                ResourceKind::Sessions.list_key(),
                r#"{"sessions":[{"name":"sess-1","displayName":"sess-1","namespace":"default","agentName":"orch","phase":"Running","paused":false,"controlled":true,"createdAt":"2026-12-01T00:00:00Z"}],"total":1}"#,
                "sess-1",
            ),
            (
                ResourceKind::Templates.list_key(),
                r#"{"templates":[{"name":"tpl-1","namespace":"default","contextsCount":0,"credentialsCount":0,"skillsCount":0,"pluginsCount":0,"createdAt":"2026-12-01T00:00:00Z","agentCount":2}],"total":1}"#,
                "tpl-1",
            ),
            (
                ResourceKind::Projects.list_key(),
                r#"{"projects":[{"name":"proj-1","namespace":"default","agents":[]}]}"#,
                "proj-1",
            ),
            (
                ResourceKind::Teams.list_key(),
                r#"{"teams":[{"group":"core","valid":true,"members":[],"jobs":{"running":0,"queued":0}}],"total":1}"#,
                "core",
            ),
            (
                ResourceKind::Cronjobs.list_key(),
                r#"{"cronJobs":[{"name":"cj-1","namespace":"default","schedule":"0 * * * *","suspend":false,"createdAt":"2026-12-01T00:00:00Z"}],"total":1}"#,
                "cj-1",
            ),
            (
                "entries",
                r#"{"entries":[{"name":"agent-a","namespace":"default","state":"ready"}],"total":1}"#,
                "agent-a",
            ),
        ];

        for (key, body, expected_name) in cases {
            let val: Value = serde_json::from_str(body).unwrap();
            let table = render_list_value(&val, key, OutputFormat::Table, None).unwrap();
            assert!(
                table.contains(expected_name),
                "expected '{}' in table for key '{}', got:\n{}",
                expected_name,
                key,
                table
            );
            let names = render_list_value(&val, key, OutputFormat::Name, None).unwrap();
            assert_eq!(names, expected_name, "key={key}");
        }

        // Empty list prints No resources found.
        let empty: Value = serde_json::from_str(r#"{"agents":[],"total":0}"#).unwrap();
        assert_eq!(
            render_list_value(&empty, "agents", OutputFormat::Table, None).unwrap(),
            "No resources found."
        );
        // Unknown envelope key fails loudly even for --json.
        let wrong: Value = serde_json::from_str(r#"{"items":[]}"#).unwrap();
        assert!(render_list_value(&wrong, "agents", OutputFormat::Table, None).is_err());
        assert!(render_list_value(&wrong, "agents", OutputFormat::Json, None).is_err());
        // Single-resource renderer rejects non-object.
        let not_obj: Value = serde_json::from_str(r#"[]"#).unwrap();
        assert!(render_item_value(&not_obj, OutputFormat::Table, None).is_err());
    }

    // Build a client with caller-chosen timeouts so the tests never have to
    // wait the production 120s total timeout. Child modules can reach the
    // parent's private `build_agent` and struct fields.
    fn client_with_timeouts(base_url: &str, connect: Duration, total: Duration) -> ClusterClient {
        let agent = ClusterClient::build_agent(base_url, None, connect, Some(total)).unwrap();
        let stream_agent = ClusterClient::build_agent(base_url, None, connect, None).unwrap();
        ClusterClient {
            base_url: base_url.trim_end_matches('/').to_string(),
            token: None,
            ca_bundle: None,
            agent,
            stream_agent,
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
    fn parses_and_paths_cronjobs() {
        assert!(matches!(
            ResourceKind::parse("cronjob").unwrap(),
            ResourceKind::Cronjobs
        ));
        assert!(matches!(
            ResourceKind::parse("cronjobs").unwrap(),
            ResourceKind::Cronjobs
        ));
        assert!(ResourceKind::parse("unknown").is_err());

        let ns_list = ClusterClient::list_path(ResourceKind::Cronjobs, "default", false).unwrap();
        assert_eq!(ns_list, "/api/v1/namespaces/default/cronjobs/");
        let all_list = ClusterClient::list_path(ResourceKind::Cronjobs, "default", true).unwrap();
        assert_eq!(all_list, "/api/v1/cronjobs");
        assert_eq!(
            ClusterClient::get_path(ResourceKind::Cronjobs, "default", "cj-1"),
            "/api/v1/namespaces/default/cronjobs/cj-1"
        );
    }

    #[test]
    fn job_state_label_refines_the_completed_phase_by_worker_status() {
        // A Completed phase is refined by the worker status: the states the
        // console shows are the states the CLI shows.
        let cases = [
            (
                r#"{"phase":"Completed","worker":{"status":"done"}}"#,
                "Completed",
            ),
            (
                r#"{"phase":"Completed","worker":{"status":"failed"}}"#,
                "Failed",
            ),
            (
                r#"{"phase":"Completed","worker":{"status":"incomplete"}}"#,
                "Incomplete",
            ),
            (
                r#"{"phase":"Completed","worker":{"status":"self-terminated"}}"#,
                "Self-Terminated",
            ),
            (
                r#"{"phase":"Completed","worker":{"status":"quota-exhausted"}}"#,
                "Quota Exhausted",
            ),
            (
                r#"{"phase":"Completed","worker":{"status":"killed"}}"#,
                "Killed",
            ),
            (
                r#"{"phase":"Completed","worker":{"status":"lost"}}"#,
                "Lost",
            ),
            (
                r#"{"phase":"Completed","worker":{"status":"paused"}}"#,
                "Paused",
            ),
            (
                r#"{"phase":"Running","worker":{"status":"running","live":{"compacting":true}}}"#,
                "Compacting",
            ),
            (
                r#"{"phase":"Running","worker":{"status":"running"}}"#,
                "Running",
            ),
            (r#"{"phase":"Pending"}"#, "Pending"),
            (r#"{}"#, "Pending"),
        ];
        for (body, want) in cases {
            let item: Value = serde_json::from_str(body).unwrap();
            assert_eq!(job_state_label(&item), want, "for body {body}");
        }
    }

    #[test]
    fn get_jobs_table_shows_the_state_the_console_shows() {
        let val: Value = serde_json::from_str(
            r#"{"jobs":[
                {"name":"ok-job","namespace":"default","phase":"Completed","worker":{"status":"done"}},
                {"name":"bad-job","namespace":"default","phase":"Completed","worker":{"status":"failed"}},
                {"name":"stopped-job","namespace":"default","phase":"Completed","worker":{"status":"killed"}},
                {"name":"live-job","namespace":"default","phase":"Running","worker":{"status":"running"}}
            ],"total":4}"#,
        )
        .unwrap();
        let table =
            render_list_value(&val, "jobs", OutputFormat::Table, Some(ResourceKind::Jobs)).unwrap();
        let row = |name: &str| {
            table
                .lines()
                .find(|l| l.starts_with(name))
                .unwrap_or_else(|| panic!("row for {name} missing in:\n{table}"))
        };
        assert!(row("ok-job").contains("Completed"), "table:\n{table}");
        assert!(
            row("bad-job").contains("Failed"),
            "a failed job must not read as Completed:\n{table}"
        );
        assert!(
            row("stopped-job").contains("Killed"),
            "a stopped job must not read as Completed:\n{table}"
        );
        assert!(row("live-job").contains("Running"), "table:\n{table}");
    }

    #[test]
    fn get_agents_table_shows_server_readiness() {
        let val: Value = serde_json::from_str(
            r#"{"agents":[
                {"name":"ready-agent","namespace":"default","serverStatus":{"ready":true}},
                {"name":"cold-agent","namespace":"default","serverStatus":{"ready":false}},
                {"name":"suspended-agent","namespace":"default","serverStatus":{"ready":true,"suspended":true}},
                {"name":"gone-agent","namespace":"default","serverStatus":{"ready":false,"deleting":true}}
            ],"total":4}"#,
        )
        .unwrap();
        let table = render_list_value(
            &val,
            "agents",
            OutputFormat::Table,
            Some(ResourceKind::Agents),
        )
        .unwrap();
        let row = |name: &str| {
            table
                .lines()
                .find(|l| l.starts_with(name))
                .unwrap_or_else(|| panic!("row for {name} missing in:\n{table}"))
        };
        assert!(row("ready-agent").contains("Ready"), "table:\n{table}");
        assert!(row("cold-agent").contains("Not ready"), "table:\n{table}");
        assert!(
            row("suspended-agent").contains("Suspended"),
            "table:\n{table}"
        );
        assert!(row("gone-agent").contains("Deleting"), "table:\n{table}");
    }

    #[test]
    fn job_terminal_cause_reads_the_unhealthy_condition_message() {
        let failed: Value = serde_json::from_str(
            r#"{"name":"j","phase":"Completed","conditions":[
                {"type":"Ready","status":"True","message":"ok"},
                {"type":"Succeeded","status":"False","reason":"Failed","message":"Job finished with status failed: Model unavailable: x/y"}
            ]}"#,
        )
        .unwrap();
        assert_eq!(
            job_terminal_cause(&failed).as_deref(),
            Some("Job finished with status failed: Model unavailable: x/y")
        );

        let stopped: Value = serde_json::from_str(
            r#"{"name":"j","phase":"Completed","conditions":[
                {"type":"Succeeded","status":"True","message":"ok"},
                {"type":"Stopped","status":"True","reason":"Killed","message":"Job stopped with status killed: stopped by user"}
            ]}"#,
        )
        .unwrap();
        assert_eq!(
            job_terminal_cause(&stopped).as_deref(),
            Some("Job stopped with status killed: stopped by user")
        );

        let done: Value = serde_json::from_str(
            r#"{"name":"j","conditions":[{"type":"Succeeded","status":"True","message":"ok"}]}"#,
        )
        .unwrap();
        assert_eq!(job_terminal_cause(&done), None);

        let no_conditions: Value = serde_json::from_str(r#"{"name":"j"}"#).unwrap();
        assert_eq!(job_terminal_cause(&no_conditions), None);
    }
}
