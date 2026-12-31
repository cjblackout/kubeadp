// Copyright Contributors to the kubeadp project

//! Test-only mock of the Hindsight HTTP API.
//!
//! A tiny, dependency-free HTTP/1.1 server bound to a loopback port. It
//! records every request it receives (method, path, headers, body) and
//! answers each according to an ordered rule list (method + path prefix),
//! defaulting to `200 OK {}`. Tests use it to assert that the client sends
//! schema-correct requests and to simulate 404 / 429 / 5xx responses.

#![cfg(test)]

use std::io::{BufRead, BufReader, Read, Write};
use std::net::{TcpListener, TcpStream};
use std::sync::{Arc, Mutex};

/// A request as received by the mock server.
#[derive(Debug, Clone)]
pub struct RecordedRequest {
    pub method: String,
    pub path: String,
    pub headers: Vec<(String, String)>,
    pub body: String,
}

/// A canned response the mock server returns for a matching rule.
#[derive(Debug, Clone)]
pub struct MockResponse {
    pub status: u16,
    pub body: String,
}

impl MockResponse {
    pub fn ok() -> Self {
        Self {
            status: 200,
            body: "{}".to_string(),
        }
    }
    pub fn with(status: u16, body: &str) -> Self {
        Self {
            status,
            body: body.to_string(),
        }
    }
}

type Rule = ((String, String), MockResponse);

/// A running mock of the Hindsight HTTP API.
#[derive(Debug, Clone, Default)]
pub struct HindsightMock {
    listener: Option<Arc<TcpListener>>,
    recorded: Arc<Mutex<Vec<RecordedRequest>>>,
    rules: Arc<Mutex<Vec<Rule>>>,
}

impl HindsightMock {
    /// Binds a loopback listener and serves in a background thread. Returns
    /// the mock and the base URL to point a client at.
    pub fn start() -> (Self, String) {
        let listener = Arc::new(TcpListener::bind("127.0.0.1:0").unwrap());
        let url = format!("http://{}", listener.local_addr().unwrap());
        let mock = Self {
            listener: Some(listener.clone()),
            recorded: Arc::new(Mutex::new(Vec::new())),
            rules: Arc::new(Mutex::new(Vec::new())),
        };
        let recorded = Arc::clone(&mock.recorded);
        let rules = Arc::clone(&mock.rules);
        std::thread::spawn(move || {
            for stream in listener.incoming() {
                let Ok(stream) = stream else {
                    continue;
                };
                let recorded = Arc::clone(&recorded);
                let rules = Arc::clone(&rules);
                std::thread::spawn(move || {
                    let _ = serve(stream, &recorded, &rules);
                });
            }
        });
        (mock, url)
    }

    /// Adds a response rule. Later rules take precedence over earlier ones.
    pub fn add_rule(&self, method: &str, path_prefix: &str, response: MockResponse) {
        self.rules
            .lock()
            .unwrap()
            .push(((method.to_string(), path_prefix.to_string()), response));
    }

    /// Returns a clone of every request received so far.
    pub fn recorded(&self) -> Vec<RecordedRequest> {
        self.recorded.lock().unwrap().clone()
    }

    /// Clears all recorded requests (rules are kept).
    pub fn clear(&self) {
        self.recorded.lock().unwrap().clear();
    }
}

impl Drop for HindsightMock {
    fn drop(&mut self) {
        // Closing the listener socket stops the accept loop; the per-request
        // handler threads terminate on their own once connections close.
        self.listener.take();
    }
}

fn serve(
    stream: TcpStream,
    recorded: &Arc<Mutex<Vec<RecordedRequest>>>,
    rules: &Arc<Mutex<Vec<Rule>>>,
) -> std::io::Result<()> {
    let mut reader = BufReader::new(stream.try_clone()?);
    let mut request_line = String::new();
    reader.read_line(&mut request_line)?;
    let parts: Vec<&str> = request_line.split_whitespace().collect();
    if parts.len() < 2 {
        return Ok(());
    }
    let method = parts[0].to_string();
    let path = parts[1].to_string();

    let mut headers = Vec::new();
    let mut content_length = 0usize;
    loop {
        let mut line = String::new();
        if reader.read_line(&mut line)? == 0 {
            break;
        }
        let line = line.trim_end();
        if line.is_empty() {
            break;
        }
        if let Some((k, v)) = line.split_once(':') {
            headers.push((k.trim().to_string(), v.trim().to_string()));
            if k.eq_ignore_ascii_case("content-length") {
                content_length = v.trim().parse().unwrap_or(0);
            }
        }
    }

    let mut body = vec![0u8; content_length];
    if content_length > 0 {
        reader.read_exact(&mut body)?;
    }
    let body = String::from_utf8_lossy(&body).to_string();

    recorded.lock().unwrap().push(RecordedRequest {
        method: method.clone(),
        path: path.clone(),
        headers,
        body,
    });

    let response = {
        let guard = rules.lock().unwrap();
        guard
            .iter()
            .rev()
            .find(|((m, p), _)| m == &method && path.starts_with(p))
            .map(|(_, r)| r.clone())
            .unwrap_or_else(MockResponse::ok)
    };

    let mut out = stream;
    let head = format!(
        "HTTP/1.1 {} {}\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n",
        response.status,
        status_reason(response.status),
        response.body.len()
    );
    // write_all, not write!: a single `write!` can make a partial write for
    // larger bodies (e.g. a ~100KB recalled memory), which would truncate the
    // response and make the client fail with an unexpected-EOF transport error.
    out.write_all(head.as_bytes())?;
    out.write_all(response.body.as_bytes())?;
    out.flush()
}

fn status_reason(code: u16) -> &'static str {
    match code {
        200 => "OK",
        201 => "Created",
        202 => "Accepted",
        204 => "No Content",
        404 => "Not Found",
        408 => "Request Timeout",
        429 => "Too Many Requests",
        500 => "Internal Server Error",
        _ => "OK",
    }
}
