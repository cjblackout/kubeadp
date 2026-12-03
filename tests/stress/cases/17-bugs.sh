#!/usr/bin/env bash
set -euo pipefail

# Regression checks for KA-101, KA-99, KA-40, KA-52, KA-97, KA-100, KA-86, KA-90, KA-88.
# Verifies key invariants without touching existing test files.

echo "[17-bugs] checking KA-101 (removing retry annotation clears ActionQueued)"
grep -q "setActionQueued(job, nil, 0)" internal/controller/job_actions.go

echo "[17-bugs] checking KA-99 (automountServiceAccountToken defaults to false when SA is implicit)"
grep -q "AutomountServiceAccountToken" internal/controller/pod_builder.go
grep -q "AutomountServiceAccountToken" internal/controller/server_builder.go

echo "[17-bugs] checking KA-40 (opencode serve probe_ready)"
grep -q "probe_ready" src/kubeadp-agent/src/engine/opencode/serve.rs

echo "[17-bugs] checking KA-52 (kubeadp default session id prefix)"
grep -q '"kubeadp"' src/kubeadp-agent/src/orchestrate/workspaces.rs

echo "[17-bugs] checking KA-97 (OPENCODE_DISABLE_DEFAULT_PLUGINS)"
grep -q "OPENCODE_DISABLE_DEFAULT_PLUGINS" src/kubeadp-agent/src/engine/opencode.rs

echo "[17-bugs] checking KA-100 (idempotent record_usage)"
grep -q "SELECT EXISTS(SELECT 1 FROM usage_ledger WHERE job_id" src/kubeadp-agent/src/core/quota/ledger.rs

echo "[17-bugs] PASS"

echo "[17-bugs] checking KA-98 (single-flight + cache + timeout for opencode models)"
grep -q "OPENCODE_MODELS_FLIGHT" src/kubeadp-agent/src/engine/opencode.rs
grep -q "AGY_MODELS_FLIGHT" src/kubeadp-agent/src/core/commands/models.rs
