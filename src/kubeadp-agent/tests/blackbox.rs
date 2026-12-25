//! Black-box integration suites.
//!
//! Runs the two bash suites that exercise the real binaries end to end:
//! `tests/cli/run-tests.sh` (the worker daemon + worker helper) and
//! `tests/orchestrate/run-tests.sh` (the orchestrator). The binaries are the
//! ones cargo built for this crate, so the suites run for every `cargo test`
//! on the crate (including the hydra gate) without rebuilding anything.
//!
//! A suite reports its own per-case PASS/FAIL lines and exits non-zero on any
//! failure; a non-zero exit surfaces here as a failed test, so the offending
//! case is visible in the usual `cargo test` output.

use std::path::PathBuf;
use std::process::Command;

/// Absolute path to the crate's own `kubeadp-agent` binary (from
/// `CARGO_BIN_EXE_<name>` at compile time). `kubeadp-cli` is built alongside
/// it in the same target directory (see `BIN_DIR` in `run_suite`).
const AGENT_BIN: &str = env!("CARGO_BIN_EXE_kubeadp-agent");

/// The `tests/` directory of the crate.
fn tests_dir() -> PathBuf {
    PathBuf::from(env!("CARGO_MANIFEST_DIR")).join("tests")
}

/// Run one bash suite to completion, streaming its output through, and panic
/// (failing the test, and therefore the gate) if it exits non-zero.
fn run_suite(name: &str, script: &str) {
    let bin_dir = PathBuf::from(AGENT_BIN)
        .parent()
        .expect("agent binary path has a parent")
        .to_path_buf();

    let manifest_dir = env!("CARGO_MANIFEST_DIR");
    let script_path = tests_dir().join(script);

    println!("┌─ blackbox [{name}] ({})", script_path.display());
    let status = Command::new("bash")
        .arg(&script_path)
        .env("BIN_DIR", &bin_dir)
        .env("CLI_BIN", "kubeadp-cli")
        .env("CARGO_MANIFEST_DIR", manifest_dir)
        .current_dir(manifest_dir)
        .status()
        .expect("failed to spawn the suite");
    println!("└─ blackbox [{name}] exit {status}");
    assert!(
        status.success(),
        "black-box suite {name} failed ({status}) - see output above"
    );
}

#[test]
fn blackbox_cli_suite() {
    run_suite("cli", "cli/run-tests.sh");
}

#[test]
fn blackbox_orchestrate_suite() {
    run_suite("orchestrate", "orchestrate/run-tests.sh");
}

/// The helper the suites talk to the worker with, against a fake server.
#[test]
fn worker_helper_unit_tests() {
    let status = Command::new("python3")
        .args(["-m", "unittest", "-v", "test_worker_cli"])
        .current_dir(tests_dir().join("cli"))
        .status()
        .expect("failed to start python3");
    assert!(
        status.success(),
        "worker helper unit tests failed ({status})"
    );
}
