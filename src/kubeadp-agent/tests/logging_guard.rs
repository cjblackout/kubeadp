// Copyright Contributors to the kubeadp project

//! Guard tests for daemon logging rules.
//!
//! Keeps these rules enforceable in source:
//! - No `eprintln!` in daemon runtime modules (outside `#[cfg(test)]`).
//! - No discarded `let _ = save_supervisor_state(...)` in `src/orchestrate`.
//! - `src/orchestrate/logging.rs` never derives log levels from message wording.
//! - `tracing::error!` calls in `src/server/` carry `error =` and `action =`.

use std::fs;
use std::path::{Path, PathBuf};

fn crate_src() -> PathBuf {
    PathBuf::from(env!("CARGO_MANIFEST_DIR")).join("src")
}

/// Returns the non-test prefix of a Rust source file (everything before the
/// first line that starts a `#[cfg(test)]` module).
fn non_test_source(content: &str) -> &str {
    for (idx, _) in content.match_indices("#[cfg(test)]") {
        let after = &content[idx..];
        if after.contains("mod tests") {
            return &content[..idx];
        }
    }
    content
}

fn collect_rs_files(dir: &Path, out: &mut Vec<PathBuf>) {
    if let Ok(entries) = fs::read_dir(dir) {
        for entry in entries.flatten() {
            let path = entry.path();
            if path.is_dir() {
                collect_rs_files(&path, out);
            } else if path.extension().and_then(|e| e.to_str()) == Some("rs") {
                out.push(path);
            }
        }
    }
}

#[test]
fn guard_no_eprintln_in_daemon_modules() {
    let src = crate_src();
    let mut targets = Vec::new();
    for dir in ["server", "worker", "mcp_a2a"] {
        collect_rs_files(&src.join(dir), &mut targets);
    }
    for rel in [
        "liveness.rs",
        "core/commands/kill.rs",
        "core/commands/review.rs",
        "core/commands/gc.rs",
        "orchestrate/session.rs",
        "orchestrate/http_server.rs",
        "orchestrate/config.rs",
        "orchestrate/workspaces.rs",
        "orchestrate/readiness.rs",
        "engine/opencode.rs",
    ] {
        targets.push(src.join(rel));
    }

    let mut violations = Vec::new();
    for path in targets {
        let content = fs::read_to_string(&path).expect("read source file");
        for (line_no, line) in non_test_source(&content).lines().enumerate() {
            let trimmed = line.trim_start();
            if trimmed.starts_with("//") {
                continue;
            }
            if trimmed.contains("eprintln!(") {
                violations.push(format!("{}:{}", path.display(), line_no + 1));
            }
        }
    }
    assert!(
        violations.is_empty(),
        "found eprintln! in daemon runtime code (use tracing macros instead):\n{}",
        violations.join("\n")
    );
}

#[test]
fn guard_no_discarded_save_supervisor_state() {
    let src = crate_src().join("orchestrate");
    let mut files = Vec::new();
    collect_rs_files(&src, &mut files);
    let mut violations = Vec::new();
    for path in files {
        let content = fs::read_to_string(&path).expect("read source file");
        for (line_no, line) in non_test_source(&content).lines().enumerate() {
            let trimmed = line.trim_start();
            if trimmed.starts_with("//") {
                continue;
            }
            if trimmed.contains("let _ = save_supervisor_state(") {
                violations.push(format!("{}:{}", path.display(), line_no + 1));
            }
        }
    }
    assert!(
        violations.is_empty(),
        "found discarded save_supervisor_state results:\n{}",
        violations.join("\n")
    );
}

#[test]
fn guard_no_uncommented_discarded_state_writes() {
    let src = crate_src();
    let mut files = Vec::new();
    collect_rs_files(&src, &mut files);
    let write_fns = [
        "save_supervisor_state",
        "save_shared_state",
        "upsert_snapshot",
        "write_access_token",
        "save_retain_queue",
        "enqueue_turn",
        "drain_queued",
        "write_token",
        "store_token",
        "save_state",
    ];
    let mut violations = Vec::new();
    for path in files {
        let rel = path
            .strip_prefix(PathBuf::from(env!("CARGO_MANIFEST_DIR")))
            .unwrap()
            .to_string_lossy()
            .replace('\\', "/");
        if rel.starts_with("src/cli/") || rel.starts_with("src/sandbox/") {
            continue;
        }
        let content = fs::read_to_string(&path).expect("read source file");
        let body = non_test_source(&content);
        let lines: Vec<&str> = body.lines().collect();
        for (idx, line) in lines.iter().enumerate() {
            let trimmed = line.trim_start();
            if trimmed.starts_with("//") || !trimmed.contains("let _ =") {
                continue;
            }
            if write_fns.iter().any(|name| trimmed.contains(name)) {
                let prev = idx
                    .checked_sub(1)
                    .map(|p| lines[p].trim_start())
                    .unwrap_or("");
                let has_comment = prev.starts_with("//") || trimmed.contains("//");
                if !has_comment {
                    violations.push(format!("{rel}:{} {trimmed}", idx + 1));
                }
            }
        }
    }
    assert!(
        violations.is_empty(),
        "found uncommented `let _ =` before state/credential/memory-queue write (log the error or explain why it does not matter):\n{}",
        violations.join("\n")
    );
}

#[test]
fn guard_no_wording_based_log_level() {
    let path = crate_src().join("orchestrate/logging.rs");
    let content = fs::read_to_string(&path).expect("read orchestrate/logging.rs");
    let body = non_test_source(&content);
    for forbidden in [
        "to_ascii_lowercase",
        "contains(\"failed to",
        "contains(\"fatal",
        "starts_with(\"error",
    ] {
        assert!(
            !body.contains(forbidden),
            "orchestrate/logging.rs must not derive log level from wording (found {forbidden})"
        );
    }
}

#[test]
fn guard_all_warn_and_error_have_cause_and_action() {
    let src = crate_src();
    let mut files = Vec::new();
    collect_rs_files(&src, &mut files);
    // Files owned by parallel work or CLI-only output.
    let allowlist = [
        "src/cli/",
        "src/sandbox/",
        "src/engine/claude_code.rs",
        "src/engine/antigravity.rs",
        "src/engine/emulate.rs",
        "src/core/commands/retry.rs",
        "src/logging.rs",
        "src/orchestrate/logging.rs",
    ];
    let mut violations = Vec::new();
    for path in files {
        let rel = path
            .strip_prefix(PathBuf::from(env!("CARGO_MANIFEST_DIR")))
            .unwrap()
            .to_string_lossy()
            .replace('\\', "/");
        if allowlist.iter().any(|prefix| rel.starts_with(prefix)) {
            continue;
        }
        let content = fs::read_to_string(&path).expect("read source file");
        let body = non_test_source(&content);
        let lines: Vec<&str> = body.lines().collect();
        for (idx, line) in lines.iter().enumerate() {
            if line.trim_start().starts_with("//") {
                continue;
            }
            if line.contains("tracing::warn!(") || line.contains("tracing::error!(") {
                let end = (idx + 14).min(lines.len());
                let block = lines[idx..end].join("\n");
                let has_error = block.contains("error =");
                let has_action = block.contains("action =");
                if !has_error || !has_action {
                    violations.push(format!(
                        "{}:{} missing error={} action={}",
                        rel,
                        idx + 1,
                        has_error,
                        has_action
                    ));
                }
            }
        }
    }
    assert!(
        violations.is_empty(),
        "tracing::warn!/tracing::error! outside allowlist must include error= and action=:\n{}",
        violations.join("\n")
    );
}
