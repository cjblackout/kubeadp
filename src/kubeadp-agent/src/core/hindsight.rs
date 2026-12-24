use anyhow::{bail, Result};
use chrono::Utc;
use percent_encoding::{utf8_percent_encode, AsciiSet, NON_ALPHANUMERIC};
use std::fs::OpenOptions;
use std::io::Write;
use std::path::{Path, PathBuf};
use std::time::Duration;

use crate::core::config::Config;
use crate::core::job::JobStatus;
use crate::core::proxy::{resolved_proxy_env, ureq_proxy_for_url};

/// Default base URL of the Hindsight HTTP API when none is configured.
///
/// The worker talks to Hindsight over its REST API directly; when no
/// explicit `hindsight_url` is set this is the in-cluster Service DNS name.
pub const HINDSIGHT_DEFAULT_URL: &str = "http://hindsight-api.default.svc.cluster.local:8888";

/// Resolves the effective base URL for the Hindsight HTTP API: the configured
/// value wins, otherwise the in-cluster default is used.
pub fn resolve_hindsight_url(url: Option<&str>) -> String {
    url.map(str::trim)
        .filter(|u| !u.is_empty())
        .unwrap_or(HINDSIGHT_DEFAULT_URL)
        .to_string()
}

/// Characters kept verbatim in a URL path segment: the RFC 3986 unreserved
/// set. Everything else (`:`, `/`, space, ...) is percent-encoded, so a
/// document id such as `session:1` stays a single path segment.
const PATH_SEGMENT: &AsciiSet = &NON_ALPHANUMERIC
    .remove(b'-')
    .remove(b'.')
    .remove(b'_')
    .remove(b'~');

/// Percent-encodes a bank or document id for use inside a URL path.
fn url_path_segment(segment: &str) -> String {
    utf8_percent_encode(segment, PATH_SEGMENT).to_string()
}

/// A non-2xx response from the Hindsight API, carrying the HTTP status so the
/// caller can tell a permanent client error (set aside) from a transient one
/// (retry).
#[derive(Debug)]
pub struct HindsightApiError {
    /// The HTTP status code returned by the server.
    pub status: u16,
    /// The server-provided (or locally derived) error message.
    pub message: String,
}

impl std::fmt::Display for HindsightApiError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "HTTP {}: {}", self.status, self.message)
    }
}

impl std::error::Error for HindsightApiError {}

/// Blocking HTTP client for the Hindsight memory API.
///
/// The API is described by the OpenAPI document served at `{base}/openapi.json`
/// (the paths used here are `POST /v1/default/banks/{bank_id}/memories`,
/// `POST /v1/default/banks/{bank_id}/memories/recall` and
/// `DELETE /v1/default/banks/{bank_id}/documents/{document_id}`). A bank that
/// does not exist answers 404 on recall, which the caller treats as "no
/// memories", not as an error.
pub struct HindsightClient {
    base_url: String,
    api_key: Option<String>,
    agent: ureq::Agent,
}

impl HindsightClient {
    /// Builds a client for the given URL (falling back to the in-cluster
    /// default) with optional API key auth and the proxy settings implied by
    /// the configuration and job.
    pub fn new(
        url: Option<&str>,
        api_key: Option<&str>,
        config: Option<&Config>,
        job_proxy: Option<&str>,
    ) -> Self {
        Self::new_with_timeout(url, api_key, config, job_proxy, Duration::from_secs(30))
    }

    /// Builds a client with an explicit request timeout.
    pub fn new_with_timeout(
        url: Option<&str>,
        api_key: Option<&str>,
        config: Option<&Config>,
        job_proxy: Option<&str>,
        timeout: Duration,
    ) -> Self {
        let base_url = resolve_hindsight_url(url);
        let mut builder = ureq::AgentBuilder::new();
        if let Some(proxy) = ureq_proxy_for_url(proxy_url(config, job_proxy).as_deref(), &base_url)
        {
            builder = builder.proxy(proxy);
        }
        let agent = builder.timeout(timeout).build();
        Self {
            base_url,
            api_key: api_key.map(|s| s.to_string()),
            agent,
        }
    }

    fn memories_url(&self, bank: &str) -> String {
        format!(
            "{}/v1/default/banks/{}/memories",
            self.base_url.trim_end_matches('/'),
            url_path_segment(bank)
        )
    }

    fn recall_url(&self, bank: &str) -> String {
        format!("{}/recall", self.memories_url(bank))
    }

    fn document_url(&self, bank: &str, document_id: &str) -> String {
        format!(
            "{}/v1/default/banks/{}/documents/{}",
            self.base_url.trim_end_matches('/'),
            url_path_segment(bank),
            url_path_segment(document_id)
        )
    }

    fn apply_auth(&self, req: ureq::Request) -> ureq::Request {
        match &self.api_key {
            Some(key) => req.set("Authorization", &format!("Bearer {key}")),
            None => req,
        }
    }

    /// Recalls memories for `query`. Returns the raw JSON body on success, or
    /// the canonical "no results" document when the bank does not exist (404).
    pub fn recall(&self, bank: &str, query: &str, tag: Option<&str>) -> Result<String> {
        let mut body = serde_json::json!({ "query": query });
        if let Some(t) = tag {
            body["tags"] = serde_json::json!([t]);
        }
        let mut req = self.agent.post(&self.recall_url(bank));
        req = self.apply_auth(req.set("Content-Type", "application/json"));
        match req.send_string(&body.to_string()) {
            Ok(resp) => Ok(resp.into_string()?),
            Err(ureq::Error::Status(404, _)) => Ok(r#"{"results":[]}"#.to_string()),
            Err(ureq::Error::Status(code, resp)) => {
                let body = resp.into_string().unwrap_or_default();
                bail!(
                    "Hindsight memory recall for bank '{}' failed with status {}: {}",
                    bank,
                    code,
                    body
                )
            }
            Err(ureq::Error::Transport(t)) => Err(anyhow::anyhow!(
                "Hindsight memory recall for bank '{}' failed: {}",
                bank,
                t
            )),
        }
    }

    /// Sends an async retain request with a single memory item.
    pub fn retain(
        &self,
        bank: &str,
        content: &str,
        context: &str,
        document_id: Option<&str>,
        tags: Vec<String>,
    ) -> Result<()> {
        let mut item = serde_json::json!({
            "content": content,
            "context": context,
        });
        if let Some(doc_id) = document_id {
            item["document_id"] = serde_json::json!(doc_id);
        }
        if !tags.is_empty() {
            item["tags"] = serde_json::json!(tags);
        }
        let body = serde_json::json!({
            "items": [item],
            "async": true,
        });
        let mut req = self.agent.post(&self.memories_url(bank));
        req = self.apply_auth(req.set("Content-Type", "application/json"));
        match req.send_string(&body.to_string()) {
            Ok(_) => Ok(()),
            Err(ureq::Error::Status(404, _)) => Err(anyhow::anyhow!(HindsightApiError {
                status: 404,
                message: format!(
                    "Hindsight memory bank '{}' does not exist (retain refused)",
                    bank
                ),
            })),
            Err(ureq::Error::Status(code, resp)) => {
                let body = resp.into_string().unwrap_or_default();
                Err(anyhow::anyhow!(HindsightApiError {
                    status: code,
                    message: format!(
                        "Hindsight memory retain for bank '{}' failed: {}",
                        bank, body
                    ),
                }))
            }
            Err(ureq::Error::Transport(t)) => Err(anyhow::anyhow!(
                "Hindsight memory retain for bank '{}' failed: {}",
                bank,
                t
            )),
        }
    }

    /// Deletes a single document. A 404 (document already gone) is success.
    pub fn delete_document(&self, bank: &str, document_id: &str) -> Result<()> {
        let req = self.apply_auth(self.agent.delete(&self.document_url(bank, document_id)));
        match req.call() {
            Ok(_) => Ok(()),
            Err(ureq::Error::Status(404, _)) => Ok(()),
            Err(ureq::Error::Status(code, resp)) => {
                let body = resp.into_string().unwrap_or_default();
                bail!(
                    "Hindsight delete document '{}' in bank '{}' failed with status {}: {}",
                    document_id,
                    bank,
                    code,
                    body
                )
            }
            Err(ureq::Error::Transport(t)) => Err(anyhow::anyhow!(
                "Hindsight delete document '{}' in bank '{}' failed: {}",
                document_id,
                bank,
                t
            )),
        }
    }
}

/// Picks a proxy URL for the HTTP client from the job override or the
/// configuration, matching the precedence the CLI subprocess used to honour.
fn proxy_url(config: Option<&Config>, job_proxy: Option<&str>) -> Option<String> {
    let vars = resolved_proxy_env(config, job_proxy)?;
    vars.iter()
        .find(|(k, _)| k == "HTTPS_PROXY")
        .or_else(|| vars.iter().find(|(k, _)| k == "HTTP_PROXY"))
        .map(|(_, v)| v.clone())
        .filter(|v| !v.is_empty())
}

/// A single recalled memory item with an optional backend ID for deduplication.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct RecallItem {
    pub id: Option<String>,
    pub text: String,
}

/// Parses the JSON output from `hindsight memory recall` into individual items with optional IDs.
pub fn parse_recall_items(json_str: &str) -> Vec<RecallItem> {
    let Ok(val) = serde_json::from_str::<serde_json::Value>(json_str) else {
        return Vec::new();
    };
    let mut items = Vec::new();
    extract_recall_items_from_value(&val, &mut items);
    items
}

fn extract_recall_items_from_value(val: &serde_json::Value, out: &mut Vec<RecallItem>) {
    match val {
        serde_json::Value::String(s) => {
            let trimmed = s.trim();
            if !trimmed.is_empty() {
                out.push(RecallItem {
                    id: None,
                    text: trimmed.to_string(),
                });
            }
        }
        serde_json::Value::Array(arr) => {
            for item in arr {
                extract_recall_items_from_value(item, out);
            }
        }
        serde_json::Value::Object(map) => {
            let id = ["id", "memory_id", "document_id"]
                .iter()
                .find_map(|k| map.get(*k).and_then(|v| v.as_str()).map(|s| s.to_string()));
            for field in &["text", "content", "memory", "snippet", "finding"] {
                if let Some(serde_json::Value::String(s)) = map.get(*field) {
                    let trimmed = s.trim();
                    if !trimmed.is_empty() {
                        out.push(RecallItem {
                            id,
                            text: trimmed.to_string(),
                        });
                        return;
                    }
                }
            }
            for container in &["results", "memories", "items", "data", "documents"] {
                if let Some(child) = map.get(*container) {
                    extract_recall_items_from_value(child, out);
                }
            }
        }
        _ => {}
    }
}

/// Parses the JSON output from `hindsight memory recall` defensively.
///
/// Traverses arrays of memories/results/items or objects containing text/content fields.
/// Returns `Some(plain_text)` if any non-empty memories were extracted, or `None` otherwise.
pub fn parse_recall_response(json_str: &str) -> Option<String> {
    let val: serde_json::Value = serde_json::from_str(json_str).ok()?;
    let mut extracted = Vec::new();
    extract_text_from_value(&val, &mut extracted);
    if extracted.is_empty() {
        None
    } else {
        Some(extracted.join("\n\n"))
    }
}

fn extract_text_from_value(val: &serde_json::Value, out: &mut Vec<String>) {
    match val {
        serde_json::Value::String(s) => {
            let trimmed = s.trim();
            if !trimmed.is_empty() {
                out.push(trimmed.to_string());
            }
        }
        serde_json::Value::Array(arr) => {
            for item in arr {
                extract_text_from_value(item, out);
            }
        }
        serde_json::Value::Object(map) => {
            // Check known priority text fields on an individual memory/item
            for field in &["text", "content", "memory", "snippet", "finding"] {
                if let Some(serde_json::Value::String(s)) = map.get(*field) {
                    let trimmed = s.trim();
                    if !trimmed.is_empty() {
                        out.push(trimmed.to_string());
                        return;
                    }
                }
            }
            // Check container fields holding collections of memories
            for container in &["results", "memories", "items", "data", "documents"] {
                if let Some(child) = map.get(*container) {
                    extract_text_from_value(child, out);
                }
            }
        }
        _ => {}
    }
}

/// Prepends recalled memory context to the original prompt inside a `<recalled-context>` block.
///
/// If the prompt already starts with a `<recalled-context>` opening tag (a
/// well-formed block left behind by an earlier attempt, or a truncated one
/// whose closing tag is missing and `strip_recalled_context` deliberately
/// refuses to strip), it is returned unchanged: there is no documented marker
/// that would make everything after the opening tag safely treatable as one
/// block, so wrapping it would nest a new block inside the old one on every
/// retry. (Well-formed leading blocks never reach this path in practice:
/// `extract_prompt_text` strips them first.)
pub fn prepend_recalled_context(recalled: &str, original_prompt: &str) -> String {
    if original_prompt
        .trim_start()
        .starts_with("<recalled-context>")
    {
        return original_prompt.to_string();
    }
    format!(
        "<recalled-context>\n{}\n</recalled-context>\n\n{}",
        recalled.trim(),
        original_prompt
    )
}

/// Resolves whether per-turn Hindsight sync (queued retain + per-turn recall) is enabled.
/// Off by default unless Hindsight is enabled; per-session/per-job overrides per-agent.
pub fn resolve_turn_sync_enabled(
    hindsight_enabled: bool,
    agent_turn_sync: Option<bool>,
    session_or_job_turn_sync: Option<bool>,
) -> bool {
    if !hindsight_enabled {
        return false;
    }
    session_or_job_turn_sync
        .or(agent_turn_sync)
        .unwrap_or(false)
}

/// Pure gating logic: auto-retain triggers when hindsight is enabled, auto-retain is on,
/// and the job status is terminal. Saves are made for done and failed jobs (a failed job
/// also records its reason); killed, self-terminated, or incomplete jobs save nothing.
pub fn should_retain(hindsight_enabled: bool, auto_retain: bool, status: &JobStatus) -> bool {
    hindsight_enabled && auto_retain && matches!(status, JobStatus::Done | JobStatus::Failed)
}

/// Truncates `text` to at most `max` characters on a char (not byte) boundary.
pub fn truncate_chars(text: &str, max: usize) -> String {
    if text.chars().count() <= max {
        text.to_string()
    } else {
        text.chars().take(max).collect()
    }
}

/// The text of the last follow-up of a job, or `None` when its last attempt ran
/// the task itself.
pub fn job_follow_up(meta: &crate::core::job::JobMetadata) -> Option<String> {
    let user_text = |prompt: &str| {
        let prompt = crate::core::antigravity_conversations::strip_ref_line(prompt, &meta.job_id);
        extract_prompt_text(prompt, true).trim().to_string()
    };
    let last = user_text(meta.retry_prompt.as_deref()?);
    let task = user_text(&meta.resolved_prompt);
    // A follow-up in a fresh conversation is sent behind the task.
    let follow_up = match last.strip_prefix(task.as_str()) {
        Some(rest) if rest.is_empty() || rest.starts_with("\n\n") => rest.trim(),
        _ => last.as_str(),
    };
    (!follow_up.is_empty()).then(|| follow_up.to_string())
}

/// Builds the single retained document for one finished job. `document_id` is the job id, so
/// a retry replaces the previous document instead of appending. Content carries the task text
/// (recalled blocks removed, binding-rules tail dropped past 2000 chars), the last follow-up
/// (up to 2000 chars, see [`job_follow_up`]), the final response
/// (up to 8000 chars), the result status, the branch and the changed files. Context names the
/// project, repository, agent and engine; tags carry the project and agent plus the literal
/// `job` tag (and `failed` with its reason for a failed job).
#[allow(clippy::too_many_arguments)]
pub fn build_job_retain_document(
    job_id: &str,
    project: &str,
    task_text: &str,
    follow_up: Option<&str>,
    final_response: &str,
    status: &JobStatus,
    branch: &str,
    changed_files: &[String],
    repository: &str,
    agent: &str,
    engine: &str,
) -> (String, String, Vec<String>) {
    let task = truncate_chars(task_text.trim(), 2000);
    let response = truncate_chars(final_response.trim(), 8000);

    let mut lines: Vec<String> = Vec::new();
    if !task.is_empty() {
        lines.push(format!("Task:\n{}", task));
    }
    if let Some(text) = follow_up {
        lines.push(format!("Follow-up:\n{}", truncate_chars(text.trim(), 2000)));
    }
    if !response.is_empty() {
        lines.push(format!("Result:\n{}", response));
    }
    lines.push(format!("Status: {}", status));
    if !branch.is_empty() {
        lines.push(format!("Branch: {}", branch));
    }
    if !changed_files.is_empty() {
        lines.push(format!("Changed files: {}", changed_files.join(", ")));
    }
    if *status == JobStatus::Failed {
        lines.push(format!("Reason: job {} failed", job_id));
    }
    let content = lines.join("\n\n");

    let context = format!(
        "project: {}\nrepository: {}\nagent: {}\nengine: {}",
        project, repository, agent, engine
    );

    let mut tags = Vec::new();
    if !project.is_empty() {
        tags.push(project.to_string());
    }
    if !agent.is_empty() {
        tags.push(agent.to_string());
    }
    tags.push("job".to_string());
    if *status == JobStatus::Failed {
        tags.push("failed".to_string());
    }

    (content, context, tags)
}

/// Builds a short finding summary for auto-retain with the first ~200 characters of captured output.
pub fn build_retain_finding(job_id: &str, project: &str, captured_output: &str) -> String {
    let clean = captured_output.trim();
    let excerpt: String = if clean.chars().count() > 200 {
        clean.chars().take(200).collect()
    } else {
        clean.to_string()
    };
    format!(
        "kubeadp-agent job {} on project {} completed: {}",
        job_id, project, excerpt
    )
}

/// Builds the context payload for auto-retain with job ID, project, and tail excerpt of log.
pub fn build_retain_context(job_id: &str, project: &str, log_tail: &str) -> String {
    let clean = log_tail.trim();
    let count = clean.chars().count();
    let excerpt: String = if count > 2000 {
        clean.chars().skip(count - 2000).collect()
    } else {
        clean.to_string()
    };
    format!(
        "job_id: {}, project: {}, log_tail:\n{}",
        job_id, project, excerpt
    )
}

/// Strips any leading `<recalled-context>...</recalled-context>` block from a prompt.
///
/// Prevents nested/duplicate recalled-context blocks when a job is retried with auto-recall.
pub fn strip_recalled_context(prompt: &str) -> String {
    let trimmed = prompt.trim_start();
    if let Some(rest) = trimmed.strip_prefix("<recalled-context>") {
        if let Some(end_pos) = rest.find("</recalled-context>") {
            let after = &rest[end_pos + "</recalled-context>".len()..];
            return after.trim_start().to_string();
        }
    }
    prompt.to_string()
}

/// Resolves prompt text: if `already_resolved` is false and `prompt` starts
/// with `@`, reads file content; otherwise returns the string directly.
/// Also strips any existing `<recalled-context>` blocks so subsequent recalls
/// do not nest indefinitely.
///
/// Callers passing a prompt that is already resolved (e.g. the stored
/// `resolved_prompt`, or the content already read from an `@<file>` prompt)
/// MUST pass `already_resolved = true`: a resolved file content that itself
/// starts with `@` (a legitimate instruction line) must never be re-resolved
/// into the contents of another file.
pub fn extract_prompt_text(prompt: &str, already_resolved: bool) -> String {
    let raw = if !already_resolved {
        if let Some(path_str) = prompt.strip_prefix('@') {
            std::fs::read_to_string(path_str).unwrap_or_else(|_| prompt.to_string())
        } else {
            prompt.to_string()
        }
    } else {
        prompt.to_string()
    };
    strip_recalled_context(&raw)
}

/// Appends an informational or warning entry to the job's log file for auditability.
pub fn append_to_log_file(log_path: &Path, message: &str) {
    if let Ok(mut file) = OpenOptions::new().create(true).append(true).open(log_path) {
        let timestamp = Utc::now().to_rfc3339();
        let _ = writeln!(file, "[{}] {}", timestamp, message);
    }
}

/// Maximum length (in Unicode characters) of an explicit `--hindsight-query`
/// value. The Hindsight API rejects recall queries longer than ~500 tokens, so
/// a full job prompt routinely fails; callers that want a reliable recall
/// supply a short explicit query instead.
pub const HINDSIGHT_QUERY_MAX_CHARS: usize = 2000;

/// Validates and normalizes an explicit `--hindsight-query` value: it is
/// trimmed and must be non-empty and at most [`HINDSIGHT_QUERY_MAX_CHARS`]
/// Unicode characters long. `None` passes through unchanged.
pub fn validate_hindsight_query(query: &Option<String>) -> Result<Option<String>> {
    let Some(raw) = query else {
        return Ok(None);
    };
    let trimmed = raw.trim();
    if trimmed.is_empty() {
        return Err(crate::core::error::AgentRunError::invalid(
            "hindsight_query_empty",
            "--hindsight-query cannot be empty after trimming",
        )
        .into());
    }
    let len = trimmed.chars().count();
    if len > HINDSIGHT_QUERY_MAX_CHARS {
        return Err(crate::core::error::AgentRunError::invalid(
            "hindsight_query_too_long",
            format!(
                "--hindsight-query is {len} characters, longer than the {HINDSIGHT_QUERY_MAX_CHARS} character limit"
            ),
        )
        .into());
    }
    Ok(Some(trimmed.to_string()))
}

/// Executes a Hindsight memory recall over the HTTP API and returns the raw
/// JSON body (parsed by [`parse_recall_items`] / [`parse_recall_response`]).
///
/// A bank that does not exist answers 404, which is treated as "no memories"
/// (the canonical empty results document) rather than an error.
#[allow(clippy::too_many_arguments)]
pub fn execute_recall(
    bank: &str,
    query: &str,
    tag: Option<&str>,
    url: Option<&str>,
    api_key: Option<&str>,
    config: Option<&Config>,
    job_proxy: Option<&str>,
) -> Result<String> {
    let client = HindsightClient::new(url, api_key, config, job_proxy);
    client.recall(bank, query, tag)
}

/// Executes a Hindsight memory recall over the HTTP API with an explicit timeout.
#[allow(clippy::too_many_arguments)]
pub fn execute_recall_with_timeout(
    bank: &str,
    query: &str,
    tag: Option<&str>,
    url: Option<&str>,
    api_key: Option<&str>,
    config: Option<&Config>,
    job_proxy: Option<&str>,
    timeout: Duration,
) -> Result<String> {
    let client = HindsightClient::new_with_timeout(url, api_key, config, job_proxy, timeout);
    client.recall(bank, query, tag)
}

/// Executes a Hindsight memory retain over the HTTP API as an async request,
/// optionally pinning the document ID so a resend replaces the same document.
#[allow(clippy::too_many_arguments)]
pub fn execute_retain_with_doc_id(
    bank: &str,
    content: &str,
    context: &str,
    document_id: Option<&str>,
    tags: Vec<String>,
    url: Option<&str>,
    api_key: Option<&str>,
    config: Option<&Config>,
    job_proxy: Option<&str>,
) -> Result<()> {
    let client = HindsightClient::new(url, api_key, config, job_proxy);
    client.retain(bank, content, context, document_id, tags)
}

/// Executes a Hindsight document delete over the HTTP API.
#[allow(clippy::too_many_arguments)]
pub fn execute_delete_document(
    bank: &str,
    document_id: &str,
    url: Option<&str>,
    api_key: Option<&str>,
    config: Option<&Config>,
    job_proxy: Option<&str>,
) -> Result<()> {
    let client = HindsightClient::new(url, api_key, config, job_proxy);
    client.delete_document(bank, document_id)
}

/// Characters allowed in a Hindsight bank name.
fn is_allowed_bank_char(c: char) -> bool {
    c.is_ascii_alphanumeric() || matches!(c, '.' | '_' | '-')
}

/// Returns `true` when `name` is a usable Hindsight bank name.
///
/// A valid bank name is non-empty, at most 64 chars, uses only
/// `[A-Za-z0-9._-]`, does not start with `-` or `.`, and contains no `/`
/// or `..` sequence. Such names are safe to pass as a single argv element
/// to the `hindsight` CLI and to persist in job metadata.
pub fn is_valid_bank_name(name: &str) -> bool {
    !name.is_empty()
        && name.chars().count() <= 64
        && !name.starts_with('-')
        && !name.starts_with('.')
        && !name.contains('/')
        && !name.contains("..")
        && name.chars().all(is_allowed_bank_char)
}

/// Repairs an arbitrary string so it is a valid Hindsight bank name.
///
/// Each character outside `[A-Za-z0-9._-]` is replaced with `-`, leading
/// `-` and `.` characters are trimmed, consecutive runs of `-` and `.` are
/// collapsed, and the result is truncated to 64 chars. Names that
/// normalise to the empty string fall back to `"bank"`. The result always
/// satisfies [`is_valid_bank_name`].
pub fn normalize_bank_name(name: &str) -> String {
    let replaced: String = name
        .chars()
        .map(|c| if is_allowed_bank_char(c) { c } else { '-' })
        .collect();
    let trimmed = replaced.trim_start_matches(['-', '.']);
    let mut collapsed = String::with_capacity(trimmed.len());
    for c in trimmed.chars() {
        if matches!(c, '-' | '.') && collapsed.ends_with(c) {
            continue;
        }
        collapsed.push(c);
    }
    let cut: String = collapsed.chars().take(64).collect();
    if cut.is_empty() {
        "bank".to_string()
    } else {
        cut
    }
}

/// Path where the operator mounts the hot-reloaded project-to-bank map
/// (directory mount without SubPath, so kubelet updates it without restarting the Pod).
pub const PROJECT_BANKS_PATH: &str = "/etc/kubeadp-agent/project-banks/project-banks.json";

/// The project-to-bank map in use: `KUBEADP_PROJECT_BANKS_FILE` for a worker
/// that runs without the operator, else [`PROJECT_BANKS_PATH`].
pub fn project_banks_path() -> PathBuf {
    std::env::var_os("KUBEADP_PROJECT_BANKS_FILE")
        .filter(|path| !path.is_empty())
        .map(PathBuf::from)
        .unwrap_or_else(|| PathBuf::from(PROJECT_BANKS_PATH))
}

/// Looks up the effective Hindsight memory bank for `project` from the
/// operator-provided project-banks file on disk (read fresh on every call so
/// bank updates take effect without restarting the worker). Returns `None` if
/// the file is absent, unreadable, or does not list `project`. Never guesses.
pub fn lookup_project_bank(project: &str) -> Option<String> {
    lookup_project_bank_in(&project_banks_path(), project)
}

/// Looks up the effective Hindsight memory bank for `project` in `path`.
pub fn lookup_project_bank_in(path: &Path, project: &str) -> Option<String> {
    if project.trim().is_empty() {
        return None;
    }
    let raw = std::fs::read_to_string(path).ok()?;
    let map: std::collections::BTreeMap<String, String> = serde_json::from_str(&raw).ok()?;
    map.get(project.trim())
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty() && is_valid_bank_name(s))
}

/// Resolves the Hindsight bank for a job.
///
/// Precedence:
/// 1. `explicit`: internal bank value passed by the operator HTTP API.
///    Validated and rejected when invalid (never silently rewritten).
/// 2. Lookup of `project` in the operator-provided project-banks map on disk.
///
/// Never guesses the project name and never falls back to a global worker default.
/// `Ok(None)` means no bank is known for this project; the caller must skip
/// memory recall/retain and log a notice once.
pub fn resolve_bank(explicit: Option<&str>, project: &str) -> Result<Option<String>> {
    resolve_bank_in(explicit, project, &project_banks_path())
}

/// Testable variant of [`resolve_bank`] reading project banks from `banks_path`.
pub fn resolve_bank_in(
    explicit: Option<&str>,
    project: &str,
    banks_path: &Path,
) -> Result<Option<String>> {
    if let Some(bank) = explicit {
        if is_valid_bank_name(bank) {
            return Ok(Some(bank.to_string()));
        }
        return Err(crate::core::error::AgentRunError::invalid(
            "invalid_hindsight_bank",
            format!(
                "Invalid hindsight bank '{bank}': a Hindsight bank may only contain \
                 [A-Za-z0-9._-], be at most 64 chars, and must not start with '-' or '.', \
                 contain '/' or '..'."
            ),
        )
        .into());
    }
    Ok(lookup_project_bank_in(banks_path, project))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn error_code(err: &anyhow::Error) -> Option<&'static str> {
        err.chain()
            .find_map(|e| e.downcast_ref::<crate::core::error::AgentRunError>())
            .map(|t| t.code)
    }

    #[test]
    fn test_validate_hindsight_query_absent_passes_through() {
        assert_eq!(validate_hindsight_query(&None).unwrap(), None);
    }

    #[test]
    fn test_validate_hindsight_query_trims() {
        assert_eq!(
            validate_hindsight_query(&Some("  my query  ".to_string())).unwrap(),
            Some("my query".to_string())
        );
    }

    #[test]
    fn test_validate_hindsight_query_rejects_empty_after_trim() {
        for raw in ["", "   ", "\t\n"] {
            let err = validate_hindsight_query(&Some(raw.to_string())).unwrap_err();
            assert_eq!(
                err.to_string(),
                "--hindsight-query cannot be empty after trimming"
            );
            assert_eq!(error_code(&err), Some("hindsight_query_empty"));
        }
    }

    #[test]
    fn test_validate_hindsight_query_accepts_limit_and_rejects_over() {
        // Unicode (not byte) length decides: 2000 two-byte chars fit, 2001 do not.
        assert_eq!(
            validate_hindsight_query(&Some("é".repeat(HINDSIGHT_QUERY_MAX_CHARS))).unwrap(),
            Some("é".repeat(HINDSIGHT_QUERY_MAX_CHARS))
        );
        let over = "é".repeat(HINDSIGHT_QUERY_MAX_CHARS + 1);
        let err = validate_hindsight_query(&Some(over.clone())).unwrap_err();
        assert_eq!(
            err.to_string(),
            format!(
                "--hindsight-query is {} characters, longer than the {} character limit",
                HINDSIGHT_QUERY_MAX_CHARS + 1,
                HINDSIGHT_QUERY_MAX_CHARS
            )
        );
        assert_eq!(error_code(&err), Some("hindsight_query_too_long"));
    }

    #[test]
    fn test_parse_recall_response_official_results_format() {
        let json = r#"{
            "results": [
                {
                    "text": "auth-proxy reloaded successfully",
                    "type": "experience"
                },
                {
                    "text": "Dry-run v4 executed successfully",
                    "type": "experience"
                }
            ]
        }"#;

        let parsed = parse_recall_response(json);
        assert!(parsed.is_some());
        let text = parsed.unwrap();
        assert!(text.contains("auth-proxy reloaded successfully"));
        assert!(text.contains("Dry-run v4 executed successfully"));
    }

    #[test]
    fn test_parse_recall_response_memories_and_content_fields() {
        let json = r#"{
            "memories": [
                { "content": "Learned that postgres port is 5432" },
                { "memory": "Redis caches sessions" }
            ]
        }"#;

        let parsed = parse_recall_response(json);
        assert!(parsed.is_some());
        let text = parsed.unwrap();
        assert!(text.contains("Learned that postgres port is 5432"));
        assert!(text.contains("Redis caches sessions"));
    }

    #[test]
    fn test_parse_recall_response_array_of_strings() {
        let json = r#"["Fact 1 about repo", "Fact 2 about repo"]"#;
        let parsed = parse_recall_response(json);
        assert!(parsed.is_some());
        let text = parsed.unwrap();
        assert_eq!(text, "Fact 1 about repo\n\nFact 2 about repo");
    }

    #[test]
    fn test_parse_recall_response_empty_or_invalid() {
        assert_eq!(parse_recall_response(r#"{"results": []}"#), None);
        assert_eq!(parse_recall_response(r#"[]"#), None);
        assert_eq!(parse_recall_response(r#"{}"#), None);
        assert_eq!(parse_recall_response("not valid json"), None);
    }

    #[test]
    fn test_prepend_recalled_context() {
        let recalled = "Remember to run cargo test before submitting.";
        let original = "Refactor payment service";
        let combined = prepend_recalled_context(recalled, original);

        let expected = "<recalled-context>\nRemember to run cargo test before submitting.\n</recalled-context>\n\nRefactor payment service";
        assert_eq!(combined, expected);
    }

    #[test]
    fn test_prepend_recalled_context_does_not_nest_when_block_already_leads() {
        let recalled = "Some fresh memory";
        let with_block = "<recalled-context>\nOld info\n</recalled-context>\n\nOriginal prompt";
        // A well-formed leading block is never wrapped again (it would nest on retries).
        assert_eq!(prepend_recalled_context(recalled, with_block), with_block);

        // A truncated block (opening tag, no closing tag) has no documented
        // marker, so it must not be wrapped either -- nesting is what made the
        // dedupe guarantee break.
        let truncated = "<recalled-context>\nOld info cut off mid-stream\nOriginal prompt";
        assert_eq!(prepend_recalled_context(recalled, truncated), truncated);

        // A plain prompt is still wrapped.
        assert_ne!(
            prepend_recalled_context(recalled, "Plain prompt"),
            "Plain prompt"
        );
        assert!(
            prepend_recalled_context(recalled, "Plain prompt").starts_with("<recalled-context>\n")
        );
    }

    #[test]
    fn test_strip_recalled_context() {
        let nested = "<recalled-context>\nOld info\n</recalled-context>\n\nOriginal prompt";
        assert_eq!(strip_recalled_context(nested), "Original prompt");

        let plain = "Original prompt without context";
        assert_eq!(
            strip_recalled_context(plain),
            "Original prompt without context"
        );

        let extracted = extract_prompt_text(nested, true);
        assert_eq!(extracted, "Original prompt");

        // An unclosing tag is not a documented marker for "everything is the
        // block": the input is left unchanged rather than silently eating the
        // user's prompt.
        let truncated = "<recalled-context>\nOld info only";
        assert_eq!(strip_recalled_context(truncated), truncated);
    }

    #[test]
    fn test_extract_prompt_text_resolves_at_file_exactly_once() {
        let tmp = tempfile::tempdir().unwrap();
        let inner = tmp.path().join("inner.txt");
        let outer = tmp.path().join("outer.txt");
        std::fs::write(&inner, "INSTRUCTIONS FROM INNER FILE").unwrap();
        // The outer file's content itself starts with `@` (an instruction
        // line): after the first resolution it must pass through untouched.
        std::fs::write(&outer, format!("@{}", inner.display())).unwrap();

        let first_pass = extract_prompt_text(&format!("@{}", outer.display()), false);
        assert_eq!(first_pass, format!("@{}", inner.display()));

        // The resolved content, treated as already resolved, is verbatim.
        assert_eq!(extract_prompt_text(&first_pass, true), first_pass);
    }

    #[test]
    fn test_extract_prompt_text_already_resolved_passes_verbatim() {
        // No @ handling at all for already-resolved prompts.
        let tmp = tempfile::tempdir().unwrap();
        let f = tmp.path().join("x.txt");
        std::fs::write(&f, "FILE CONTENT").unwrap();
        let resolved = format!("@{}", f.display());
        assert_eq!(extract_prompt_text(&resolved, true), resolved);
        // Plain text is unchanged.
        assert_eq!(extract_prompt_text("plain prompt", true), "plain prompt");
    }

    #[test]
    fn test_should_retain_gating_logic() {
        // Done and Failed retain; other statuses do not.
        assert!(should_retain(true, true, &JobStatus::Done));
        assert!(should_retain(true, true, &JobStatus::Failed));

        // SelfTerminated must NOT retain
        assert!(!should_retain(true, true, &JobStatus::SelfTerminated));

        // Killed must NOT retain
        assert!(!should_retain(true, true, &JobStatus::Killed));

        // Running must NOT retain
        assert!(!should_retain(true, true, &JobStatus::Running));

        // Disabled hindsight must NOT retain
        assert!(!should_retain(false, true, &JobStatus::Done));

        // Auto-retain false must NOT retain
        assert!(!should_retain(true, false, &JobStatus::Done));
    }

    #[test]
    fn test_build_job_retain_document_contains_real_texts() {
        let changed = vec!["a.txt".to_string(), "src/b.rs".to_string()];
        let (content, context, tags) = build_job_retain_document(
            "job1",
            "proj",
            "Do the thing.",
            None,
            "Here is the answer.",
            &JobStatus::Done,
            "main",
            &changed,
            "repo-a",
            "agent-x",
            "opencode",
        );
        assert!(content.contains("Task:\nDo the thing."));
        assert!(content.contains("Result:\nHere is the answer."));
        assert!(content.contains("Status: done"));
        assert!(content.contains("Branch: main"));
        assert!(content.contains("Changed files: a.txt, src/b.rs"));
        assert!(!content.contains("Reason:"));
        assert_eq!(
            tags,
            vec!["proj".to_string(), "agent-x".to_string(), "job".to_string()]
        );
        assert!(context.contains("project: proj"));
        assert!(context.contains("repository: repo-a"));
        assert!(context.contains("agent: agent-x"));
        assert!(context.contains("engine: opencode"));
    }

    #[test]
    fn test_build_job_retain_document_failed_adds_reason_and_tag() {
        let (content, _ctx, tags) = build_job_retain_document(
            "job9",
            "proj",
            "task",
            None,
            "resp",
            &JobStatus::Failed,
            "main",
            &[],
            "",
            "",
            "claude-code",
        );
        assert!(content.contains("Reason: job job9 failed"));
        assert!(tags.contains(&"failed".to_string()));
        assert!(tags.contains(&"job".to_string()));
        assert!(tags.contains(&"proj".to_string()));
    }

    #[test]
    fn test_build_job_retain_document_truncates_task_and_response() {
        let (content, _ctx, _tags) = build_job_retain_document(
            "j",
            "p",
            &"a".repeat(2500),
            None,
            &"b".repeat(9000),
            &JobStatus::Done,
            "",
            &[],
            "",
            "",
            "",
        );
        // The task text is truncated to 2000 characters and the response to 8000.
        assert!(content.contains(&"a".repeat(2000)));
        assert!(!content.contains(&"a".repeat(2001)));
        assert!(content.contains(&"b".repeat(8000)));
        assert!(!content.contains(&"b".repeat(8001)));
    }

    #[test]
    fn test_build_retain_finding_truncation() {
        let short_output = "Finished successfully with 0 errors.";
        let finding = build_retain_finding("job123", "project-a", short_output);
        assert_eq!(
            finding,
            "kubeadp-agent job job123 on project project-a completed: Finished successfully with 0 errors."
        );

        let long_output = "a".repeat(300);
        let finding_long = build_retain_finding("job456", "project-a", &long_output);
        assert!(finding_long.contains(&"a".repeat(200)));
        assert!(!finding_long.contains(&"a".repeat(201)));
    }

    #[test]
    fn test_is_valid_bank_name_accepts_ordinary_names() {
        assert!(is_valid_bank_name("project-a"));
        assert!(is_valid_bank_name("my-repo"));
        assert!(is_valid_bank_name("a.b_c-9"));
        assert!(is_valid_bank_name(&"a".repeat(64)));
    }

    #[test]
    fn test_is_valid_bank_name_rejects_invalid_names() {
        assert!(!is_valid_bank_name(""));
        assert!(!is_valid_bank_name("a/b"));
        assert!(!is_valid_bank_name("a..b"));
        assert!(!is_valid_bank_name("-abc"));
        assert!(!is_valid_bank_name(".abc"));
        assert!(!is_valid_bank_name("café"));
        assert!(!is_valid_bank_name("my project"));
        assert!(!is_valid_bank_name(&"a".repeat(65)));
    }

    #[test]
    fn test_normalize_bank_name_keeps_valid_names_unchanged() {
        assert_eq!(normalize_bank_name("project-a"), "project-a");
        assert_eq!(normalize_bank_name("my-repo"), "my-repo");
        assert_eq!(normalize_bank_name("a.b_c-9"), "a.b_c-9");
    }

    #[test]
    fn test_normalize_bank_name_repairs_invalid_names() {
        assert_eq!(normalize_bank_name("my app"), "my-app");
        assert_eq!(normalize_bank_name("a/b"), "a-b");
        // Consecutive dots collapse to a single dot.
        assert_eq!(normalize_bank_name("bad..name"), "bad.name");
        assert_eq!(normalize_bank_name(".hidden"), "hidden");
        assert_eq!(normalize_bank_name("-lead"), "lead");
        assert_eq!(normalize_bank_name("a--b"), "a-b");
        // Non-ASCII characters become '-'.
        assert_eq!(normalize_bank_name("café"), "caf-");
        // Trailing invalid chars become a single '-' (only LEADING -/. are
        // trimmed); the result is still a valid bank name.
        assert_eq!(normalize_bank_name("  spaced  "), "spaced-");
        // All-invalid input falls back to a usable name.
        assert_eq!(normalize_bank_name("---"), "bank");
        assert_eq!(normalize_bank_name(""), "bank");
        // Truncated to 64 chars.
        assert_eq!(normalize_bank_name(&"a".repeat(100)), "a".repeat(64));
    }

    #[test]
    fn test_normalize_bank_name_result_is_always_valid() {
        let long = "w".repeat(200);
        for name in [
            "",
            "a/b",
            "a..b",
            "-x",
            ".x",
            "café",
            "   ",
            long.as_str(),
            "-.a..b//c--d",
        ] {
            let normalized = normalize_bank_name(name);
            assert!(
                is_valid_bank_name(&normalized),
                "normalised {name:?} -> {normalized:?} is not a valid bank name"
            );
        }
    }

    #[test]
    fn test_resolve_bank_explicit_valid_passes_unchanged() {
        assert_eq!(
            resolve_bank(Some("project-a"), "my app").unwrap(),
            Some("project-a".to_string())
        );
        // Explicit beats project and fallback.
        assert_eq!(
            resolve_bank(Some("bank-x"), "my project").unwrap(),
            Some("bank-x".to_string())
        );
    }

    #[test]
    fn test_resolve_bank_explicit_invalid_is_rejected() {
        let too_long = "b".repeat(65);
        for bad in [
            "bad/name",
            "a..b",
            "-x",
            ".x",
            "café",
            "my project",
            too_long.as_str(),
        ] {
            let err = resolve_bank(Some(bad), "my-project").unwrap_err();
            let msg = err.to_string();
            assert!(
                msg.contains("Invalid hindsight bank"),
                "error should describe invalid bank for {bad:?}: {msg}"
            );
            assert!(
                msg.contains(bad),
                "error should quote the offending value {bad:?}: {msg}"
            );
        }
    }

    #[test]
    fn test_resolve_bank_reads_project_banks_file_and_never_guesses() {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("project-banks.json");

        // Missing file -> None (never guesses project name).
        assert_eq!(resolve_bank_in(None, "proj-a", &path).unwrap(), None);

        // Write map with explicit bank differing from project name.
        std::fs::write(
            &path,
            r#"{"proj-a": "custom-bank", "repo-1": "custom-bank"}"#,
        )
        .unwrap();
        assert_eq!(
            resolve_bank_in(None, "proj-a", &path).unwrap(),
            Some("custom-bank".to_string())
        );
        assert_eq!(
            resolve_bank_in(None, "repo-1", &path).unwrap(),
            Some("custom-bank".to_string())
        );
        // Unknown project -> None (never guesses project name).
        assert_eq!(resolve_bank_in(None, "proj-unknown", &path).unwrap(), None);

        // Updating the file takes effect immediately without restart.
        std::fs::write(&path, r#"{"proj-a": "new-bank"}"#).unwrap();
        assert_eq!(
            resolve_bank_in(None, "proj-a", &path).unwrap(),
            Some("new-bank".to_string())
        );

        // Internal explicit bank from operator HTTP API wins and is validated.
        assert_eq!(
            resolve_bank_in(Some("op-bank"), "proj-unknown", &path).unwrap(),
            Some("op-bank".to_string())
        );
        assert!(resolve_bank_in(Some("bad/bank"), "proj-a", &path).is_err());
    }

    #[test]
    fn test_resolve_bank_nothing_configured_yields_none() {
        let dir = tempfile::tempdir().unwrap();
        let path = dir.path().join("missing.json");
        assert_eq!(
            resolve_bank_in(None, "", &path).unwrap(),
            None,
            "hindsight disabled with no bank configured must stay Ok(None)"
        );
    }

    #[test]
    fn test_client_sends_bearer_auth_header() {
        use crate::core::hindsight_mock::{HindsightMock, MockResponse};

        let (mock, url) = HindsightMock::start();
        mock.add_rule(
            "POST",
            "/v1/default/banks/bank-a/memories",
            MockResponse::with(202, r#"{"operation_id":"op-1"}"#),
        );
        let client = HindsightClient::new(Some(&url), Some("secret-key"), None, None);
        client
            .retain("bank-a", "content", "ctx", Some("job-1"), vec![])
            .unwrap();

        let reqs = mock.recorded();
        assert_eq!(reqs.len(), 1);
        let auth = reqs[0]
            .headers
            .iter()
            .find(|(k, _)| k.eq_ignore_ascii_case("authorization"))
            .map(|(_, v)| v.clone());
        assert_eq!(auth.as_deref(), Some("Bearer secret-key"));
    }
}
