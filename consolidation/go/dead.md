# Dead / Legacy Code & Unproven Items — Go Area

Base commit: `a220c3d211533eed55eeb2a7e43768ad1ed9b5e9`.
Every item includes the exact search command/pattern and result.

## 1. Confirmed Dead / Legacy Remnants

| Item | Evidence (Exact Search & Result) | Notes |
|---|---|---|
| `internal/controller/agent_controller.go:2094` `const legacyPeerGroupLabel = "kubeopencode.io/peer-group"` (and cleanup logic around lines 2090-2175) | `git grep -n 'legacyPeerGroupLabel\|kubeopencode'` → only `agent_controller.go:2090,2094,2175` and `agent_secret_cleanup_test.go:88,124` (plus docs/UI wording lint). | Legacy migration cleanup for pre-2026.12.1 shared team Secret. Keep only if upgrading directly from pre-`kubeadp.io` releases is still supported; otherwise candidate for removal (~90 lines prod + tests). |
| `internal/kubeadp/coverage.go:89` `"POST /api/v1/jobsets/{jobset_id}/end"` | `git grep -i '\bjobset\b'` across Go → only 6 comment/test/doc hits (`agent_controller.go:473,2074`, `agent_secret_cleanup_test.go:90`, `job_lifecycle_test.go:372`, `server_builder.go:1413`, `internal/kubeadp/doc.go:14`). | Jobsets were removed in 2026.12.1. Stale comments and `NotExposed` entry can be deleted. |
| `api/v1alpha1/worker_types.go:57-96+` comments referencing `AGENT_RUN_*` (66 hits across 13 Go files) | Regex `\b(agent-run\|AGENT_RUN)\b` across Go files → 66 hits across 13 files. | Outdated binary/env naming in comments; binary is `kubeadp-agent`. |
| `internal/controller/agent_controller.go:1895` & `internal/controller/job_controller.go:1945` `getSystemConfig` wrappers | Both are 3-line pass-throughs to `resolveSystemConfig(ctx, r.Client)`. | Trivial wrapper duplication. |
| `internal/controller/suite_test.go:70` `context.TODO()` | Regex `\b(TODO\|FIXME\|HACK\|XXX)\b` across Go files → only 1 hit (`suite_test.go:70`). | Clean codebase on TODOs. |
| `api/v1alpha1/agent_types.go:613-617` & `agenttemplate_types.go:168` deprecated `Spec.Orchestrator` alias | `git grep -n '\.Spec\.Orchestrator\b'` → only 4 hits (`agent_controller.go:437`, `agent_deployment_annotations_test.go:172`, `orchestrator_engine_test.go:55`, `agent_handler.go:342`). | Kept for backwards compatibility with pre-`spec.sessions` objects of 2026.12.1. Put in `approval.md` (do not remove without user decision). |
| `api/v1alpha1/context_types.go:127` deprecated field (repo-sync replaces per-context sync) | `deprecated` scan across Go → 32 hits in 16 files. | Verify if any 2026.12.1 manifest still sets it; listed in `approval.md`. |
| `charts/kubeadp/crds/` vs `deploy/crds/` duplicate tree (25,225 lines) | `diff -rq charts/kubeadp/crds/ deploy/crds/` → empty (0 diffs); `crds_diff.txt` reports all 9 `IDENTICAL`. | One copy is redundant generated output. |

## 2. Go Dependencies (`go.mod`)

All 19 non-k8s direct dependencies checked with `git grep -l <mod> -- api/ cmd/ internal/ e2e/`:
- **0 completely unused direct dependencies.**
- Single-file / test-only direct dependencies worth noting:
  - `github.com/go-jose/go-jose/v4`: 1 file (`internal/server/oidc/oidc_test.go`) — test-only direct import.
  - `github.com/evanphx/json-patch/v5`: 1 file (`internal/server/handlers/spec_write.go`).
  - `golang.org/x/net`: 1 file (`internal/tracker/html.go`).
  - `golang.org/x/sync`: 1 file (`internal/server/handlers/roles_handler.go`).
  - `github.com/go-chi/httprate`: 2 files (`internal/server/server.go`, `server_test.go`).
  - `github.com/open-policy-agent/cert-controller`: 2 files (`cmd/kubeadp/controller.go`, `webhook_certs.go`).

## 3. Unproven (Need Full Call-Graph / Runtime Check)

- **`hack/opencode-stream-reader.sh`**: Referenced only in `docs/troubleshooting.md:294,297` and `website/docs/operations/troubleshooting.md:286,289` — not called by Go, Makefile, CI, or tests. Unproven whether external operators still run it manually.
- **`internal/server/handlers/a2a_audit_handler.go:66` (`PeerGroup` struct field)** and remaining 14 `peerGroup` hits: verify whether JSON wire format for existing A2A audit records still expects `peerGroup` (compat with 2026.12.1).
- **Deprecated `spec.orchestrator` ConfigMap fallback path** (`internal/controller/orchestrator.go`, `orchestrator_reconcile.go`, ~1,000 lines): used only for older daemons that do not advertise `sessions.apply`. Unproven whether any supported 2026.12.1 agent image still lacks `sessions.apply`.
- **`internal/controller/agent_controller.go:2090-2175` legacy `kubeadp-group-<team>` secret cleanup**: safe to delete only after confirming no cluster runs pre-per-Agent token secrets.
- **`go.mod` transitive/indirect deps**: not audited beyond direct imports (no `go mod tidy` run per analysis-only rule).
- **Individual unused unexported symbols inside the largest files** (`job_controller.go`, `agent_controller.go`, `server_builder.go`, `pod_builder.go`, `types.go`): full AST-level reachability was not run without a Go build/toolchain; `//nolint` count is 45 hits across 16 files (mostly `gosec`, `staticcheck`, `revive`).
