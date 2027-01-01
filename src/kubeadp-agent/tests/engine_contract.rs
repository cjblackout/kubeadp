// Copyright Contributors to the kubeadp project

//! Behavioural contract for the engine log-reading surface.
//!
//! For every engine and its canonical real log fixture
//! (`tests/fixtures/logs/<engine>.ndjson`) the answers of the public adapter
//! functions that the engine layers and the `core/job.rs` scrapers currently
//! compute are recorded as JSON in `tests/contracts/`. The goldens are the
//! present behaviour: this test must keep passing unchanged while the engine
//! consolidation rewrites the implementation, so any change of answer fails
//! loud instead of silently drifting.

use kubeadp_agent::core::config::Config;
use kubeadp_agent::engine::{
    antigravity::AntigravityEngine, claude_code::ClaudeCodeEngine, opencode::OpenCodeEngine, Engine,
};
use serde_json::Value;
use std::path::PathBuf;
use std::sync::Arc;

fn load_golden(engine: &str) -> Value {
    let path = format!(
        "{}/tests/contracts/contract-{engine}.json",
        env!("CARGO_MANIFEST_DIR")
    );
    let text =
        std::fs::read_to_string(&path).unwrap_or_else(|e| panic!("missing golden {path}: {e}"));
    serde_json::from_str(&text).unwrap_or_else(|e| panic!("bad golden {path}: {e}"))
}

fn fixture_path(engine: &str) -> String {
    // The canonical fixture for the antigravity engine is named `agy.ndjson`.
    let file = if engine == "antigravity" {
        String::from("agy.ndjson")
    } else {
        format!("{engine}.ndjson")
    };
    format!("{}/tests/fixtures/logs/{file}", env!("CARGO_MANIFEST_DIR"))
}

fn opencode() -> OpenCodeEngine {
    OpenCodeEngine::new(Arc::new(Config::default()))
}
fn antigravity() -> AntigravityEngine {
    AntigravityEngine::new(Arc::new(Config::default()))
}
fn claude() -> ClaudeCodeEngine {
    ClaudeCodeEngine::new(PathBuf::from("claude"), None)
}

fn check_engine(engine: &str, log: &str) {
    let golden = load_golden(engine);
    let job_id = golden["job_id"].as_str().unwrap();
    let text = std::fs::read_to_string(fixture_path(engine))
        .unwrap_or_else(|e| panic!("missing fixture: {e}"));
    let owned: Vec<String> = text.lines().map(|l| l.to_string()).collect();
    let lines: Vec<&str> = owned.iter().map(String::as_str).collect();

    // parse_stream answer
    let stream = match engine {
        "opencode" => opencode().parse_stream(&lines, job_id),
        "antigravity" => antigravity().parse_stream(&lines, job_id),
        "claude" => claude().parse_stream(&lines, job_id),
        other => panic!("unknown engine {other}"),
    };
    assert_eq!(
        serde_json::to_value(&stream).expect("stream serializes"),
        golden["stream"],
        "[{engine}] parse_stream diverged from recorded contract"
    );

    // extract_todos answer (a fold over the same log text)
    let todos = match engine {
        "opencode" => opencode().extract_todos(log),
        "antigravity" => antigravity().extract_todos(log),
        "claude" => claude().extract_todos(log),
        other => panic!("unknown engine {other}"),
    };
    assert_eq!(
        serde_json::to_value(&todos).expect("todos serialize"),
        golden["todos"],
        "[{engine}] extract_todos diverged from recorded contract"
    );

    // extract_usage answer
    let usage = match engine {
        "opencode" => opencode().extract_usage(log),
        "antigravity" => antigravity().extract_usage(log),
        "claude" => claude().extract_usage(log),
        other => panic!("unknown engine {other}"),
    };
    assert_eq!(
        serde_json::to_value(&usage).expect("usage serialize"),
        golden["usage"],
        "[{engine}] extract_usage diverged from recorded contract"
    );
}

#[test]
fn contract_opencode() {
    let text = std::fs::read_to_string(fixture_path("opencode")).expect("opencode fixture missing");
    check_engine("opencode", &text);
}

#[test]
fn contract_antigravity() {
    let text =
        std::fs::read_to_string(fixture_path("antigravity")).expect("antigravity fixture missing");
    check_engine("antigravity", &text);
}

#[test]
fn contract_claude() {
    let text = std::fs::read_to_string(fixture_path("claude")).expect("claude fixture missing");
    check_engine("claude", &text);
}
