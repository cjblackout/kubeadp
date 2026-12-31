# Development

This document covers source repository layout, compilation workflows, test suite execution, and documentation maintenance rules for kubeadp-cli.

## Repository Layout

The system is a single Rust package under `src/kubeadp-agent/`, producing two binaries:

- `kubeadp-cli` (src/kubeadp-agent/src/bin/kubeadp-cli.rs, requires the `cli` cargo feature): Pure HTTP client shim.
- `kubeadp-agent` (src/kubeadp-agent/src/bin/kubeadp-agent.rs, requires the `server` cargo feature): API server daemon, dispatching by `KUBEADP_ROLE` or subcommand (`orchestrator`, `worker`, `sandbox-exec`, `sandbox-probe`, `relay-inner`, `relay-connect`, `mcp-a2a`, `a2a-hook`, `repo-sync`).

Library modules under `src/`:
- `core/`: Common execution library: Git worktree logic, process runners, SQLite persistence, activity monitoring, Hindsight client code, and (behind the `server` cargo feature) the axum-based HTTP server module with its router and SSE handlers.
- `cli/`: Client shim implementation, argument definitions, and HTTP client.
- `server/`: API server router, sessions, events, auth, and engine run registry.
- `engine/`: Engine abstraction (`antigravity`, `claude`, `opencode`) and the emulation layer.
- `orchestrate/`: Supervised long-running sessions.
- `sandbox/`: Sandbox execution and probing.
- `state/`: Shared state and store.
- `worker/`: Worker process entry, server initialization, config resolution, and zombie reaping.

Deployment and infrastructure definitions:
- `docker/kubeadp-agent/`: Container build definition.
- The worker manifest in your deployment repository: Kubernetes Deployment, Service, PVCs, and a NetworkPolicy.

## Source Build

Build both binaries locally:

```bash
# Debug builds
cargo build --manifest-path src/kubeadp-agent/Cargo.toml
cargo build --release --manifest-path src/kubeadp-agent/Cargo.toml
```

## Test Suites

### Complete Verification Suite
Run all crate unit tests followed by the black-box end-to-end suite:

```bash
bash src/kubeadp-agent/tests/cli/run-all.sh
```

### Unit Tests Only
Run standard Cargo test harnesses:

```bash
cargo test --manifest-path src/kubeadp-agent/Cargo.toml
```

### Black-Box Integration Tests
The suite in `src/kubeadp-agent/tests/cli/run-tests.sh` spins up an ephemeral `kubeadp-agent` instance on `127.0.0.1:18002` backed by a fake `antigravity` implementation (`fake-antigravity.sh`). It verifies full lifecycle behavior without requiring external network access or real credentials.

```bash
# Run black-box suite
bash src/kubeadp-agent/tests/cli/run-tests.sh

# Run specific tests with retained test artifacts
ONLY="T02 T07" KEEP=1 bash src/kubeadp-agent/tests/cli/run-tests.sh
```

Supported test environment variables:
- `BIN_DIR`: Directory containing prebuilt `kubeadp-cli` and `kubeadp-agent` binaries (skips cargo compilation).
- `PORT`: Port for the private mock API server (default 18002).
- `KEEP=1`: Retains temporary workspace, database, and log files upon test exit.
- `ONLY`: Space-separated list of test IDs to run (e.g. `ONLY="T01 T03"`).

## Documentation Synchronization Contract

Any pull request or commit modifying command-line options, flag arguments, defaults, HTTP API routes, request/response bodies, or error codes must atomically update:
1. The CLI `--help` strings in `src/kubeadp-agent/src/cli/cli.rs` and `src/kubeadp-agent/src/core/args.rs`.
2. The router and handlers in `src/kubeadp-agent/src/server/`.
3. The reference documentation in `docs/cli-reference.md` and `docs/api-reference.md`.
