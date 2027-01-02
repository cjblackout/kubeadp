# Schemathesis 4.36.5 API Trial Report

Trial directory: `tests/tools/schemathesis/`
Tool version: `schemathesis==4.36.5` (MIT, PyPI prebuilt wheel, installed into gitignored `.venv/` alongside `pyyaml==6.0.5`). No source copied or modified. No builds required.

## Slice Covered (17 Operations)

Object schemas (`JobSpec`/`JobStatus`, `AgentSessionSpec`/`AgentSessionStatus`, `CronJobSpec`/`CronJobStatus`, `AgentSpec`/`AgentStatus`, `ProjectSpec`/`ProjectStatus`) are extracted programmatically by `generate_openapi.py` from `deploy/crds/*.yaml`. No routes outside this slice appear in the generated OpenAPI 3.1.0 document or are ever called.

| Method | Path | Handler source |
|--------|------|----------------|
| `GET` | `/api/v1/namespaces/{namespace}/jobs/` | `internal/server/handlers/job_handler.go:100` |
| `POST` | `/api/v1/namespaces/{namespace}/jobs/` | `internal/server/handlers/job_handler.go:191` |
| `GET` | `/api/v1/namespaces/{namespace}/jobs/{name}` | `internal/server/handlers/job_handler.go:175` |
| `PATCH` | `/api/v1/namespaces/{namespace}/jobs/{name}` | `internal/server/handlers/job_handler.go:402` |
| `DELETE` | `/api/v1/namespaces/{namespace}/jobs/{name}` | `internal/server/handlers/job_handler.go:454` |
| `GET` | `/api/v1/namespaces/{namespace}/agentsessions/` | `internal/server/handlers/agentsession_handler.go:57` |
| `POST` | `/api/v1/namespaces/{namespace}/agentsessions/` | `internal/server/handlers/agentsession_handler.go:154` |
| `GET` | `/api/v1/namespaces/{namespace}/agentsessions/{name}` | `internal/server/handlers/agentsession_handler.go:121` |
| `PATCH` | `/api/v1/namespaces/{namespace}/agentsessions/{name}` | `internal/server/handlers/agentsession_handler.go:647` |
| `DELETE` | `/api/v1/namespaces/{namespace}/agentsessions/{name}` | `internal/server/handlers/agentsession_handler.go:438` |
| `GET` | `/api/v1/namespaces/{namespace}/cronjobs/` | `internal/server/handlers/cronjob_handler.go:48` |
| `POST` | `/api/v1/namespaces/{namespace}/cronjobs/` | `internal/server/handlers/cronjob_handler.go:127` |
| `GET` | `/api/v1/namespaces/{namespace}/cronjobs/{name}` | `internal/server/handlers/cronjob_handler.go:112` |
| `PATCH` | `/api/v1/namespaces/{namespace}/cronjobs/{name}` | `internal/server/handlers/cronjob_handler.go:370` |
| `DELETE` | `/api/v1/namespaces/{namespace}/cronjobs/{name}` | `internal/server/handlers/cronjob_handler.go:395` |
| `GET` | `/api/v1/namespaces/{namespace}/agents/` | `internal/server/handlers/agent_handler.go:119` |
| `GET` | `/api/v1/namespaces/{namespace}/projects` | `internal/server/handlers/projects.go:137` |

Response envelopes mirror `internal/server/types/types.go` (`ErrorResponse`, `Pagination`, `Condition`, `JobResponse`, `JobListResponse`, `AgentSessionResponse`, `AgentSessionListResponse`, `CronJobResponse`, `CronJobListResponse`, `AgentResponse`, `AgentListResponse`, `ProjectResponse`, `ProjectListResponse`). OpenAPI `links` chain `create (201) -> get/patch/delete` and `delete (204) -> get` for `jobs`, `agentsessions`, and `cronjobs`.

## Cluster Execution Command

```bash
KUBECONFIG=/path/to/kubeconfig \
tests/tools/schemathesis/.venv/bin/python3 tests/tools/schemathesis/run_trial.py \
  --base-url http://127.0.0.1:2746 \
  --expect-server https://<expected-api-server>:6443 \
  --budget-minutes 5 \
  --report-dir tests/tools/schemathesis/reports/run1 \
  --agent-name <ready-agent> \
  --project-name <attached-project> \
  --model-name <model>
```

Safety guarantees (proven by unit tests in `test_trial.py`):
- Refuses to start when `KUBECONFIG` is unset or points to a missing file.
- Refuses to start when `kubectl config view --minify -o jsonpath='{.clusters[0].cluster.server}'` does not match `--expect-server`.
- Refuses any namespace not starting with `kubeadp-trial-`.
- Creates its own `kubeadp-trial-<hex>` namespace with labels `kubeadp.io/tool-trial=true` and `pod-security.kubernetes.io/enforce=baseline`.
- Creates a `ServiceAccount`, namespaced `Role`, and namespaced `RoleBinding` solely inside that trial namespace (no `ClusterRole`/`ClusterRoleBinding`), and mints a short-lived token for it.
- Deletes the trial namespace in `finally` on normal exit, exceptions, and `SIGINT`/`SIGTERM`.

## Checks Enabled

Built-in Schemathesis 4.36.5 checks:
- `not_a_server_error` (no 5xx)
- `response_schema_conformance` (response matches OpenAPI 3.1 schema)
- `content_type_conformance` (rejects non-JSON/HTML fallbacks)
- `status_code_conformance` (only documented status codes)
- `ignored_auth` (replays request without bearer token and expects 401/403)
- `use_after_free` (stateful DELETE -> GET returns 404)

Custom hooks in `checks.py` (only where built-ins do not suffice):
- `unknown_field_refused`: replays one `POST`/`PATCH` per operation with an extra unknown JSON key (`__kubeadp_trial_unknown_field__`) and fails on `2xx` or `5xx`.
- `deleted_get_is_404`: immediately sends an authenticated `GET` after any `DELETE` returning `200`/`202`/`204` and fails unless the status is `404`.

## Answers to the Five Trial Questions

### 1. Which mistakes can it find that `tests/system` cannot find today?

- **Unexpected JSON contract drift & missing response fields**: `response_schema_conformance` checks every response body against the OpenAPI 3.1 schema (types, required keys, enums, formats), catching omitted fields or wrong types automatically across all operations.
- **Unwanted HTML fallbacks / wrong content types on API paths**: `content_type_conformance` rejects `200 text/html` responses on JSON routes.
- **Unknown-field acceptance on write routes**: `unknown_field_refused` systematically checks every `POST`/`PATCH` operation in the slice instead of relying on hand-written negative rows.
- **Property-based boundary and fuzz inputs + stateful link chains**: Hypothesis generates edge-case strings, integers, query parameters, and `create -> patch -> delete -> get` sequences that hand-written journeys do not enumerate.
- **CRD regex incompatibilities**: on the very first run against `deploy/crds/*.yaml`, Schemathesis immediately flagged `^[^\p{Cc}]*$` in `displayName` as ungeneratable by Python/Hypothesis regex engines (`Unsupported regex patterns` on 4 operations).

### 2. Which files of ours would it replace, one by one?

It would **partially** replace or shrink hand-written request/response contract checks, never full cluster-effect or RBAC-matrix journeys:

| Existing file | Relationship |
|---------------|--------------|
| `tests/system/journeys/j21_job_refusals.py` | Partial overlap for flat request-body/JSON shape refusals on `POST /jobs/`; does **not** replace `SubmitRefused`, `AgentNotFound`, or controller/worker-state refusals. |
| `tests/system/journeys/j611_route_roles.py` | Minimal overlap: `ignored_auth` checks unauthenticated (no-token) refusal only; does **not** replace the 4-role (`nobody`/`viewer`/`operator`/`admin`) RBAC matrix or cluster-state unchanged checks. |
| `tests/system/journeys/j617_rest_effects.py` | Partial overlap for list/get response shape checks; does **not** replace content/effect checks comparing REST output against cluster objects. |
| `tests/system/journeys/j16_refusals.py` | No replacement: J16 tests Kubernetes API-server CRD admission (CEL `x-kubernetes-validations`, `oldSelf` immutability, defaults) via `kubectl --dry-run=server`, which REST-only Schemathesis cannot drive directly. |
| `tests/system/journeys/j614_live_sweep.py` | No replacement: live field mutations and controller/agent side effects are out of scope for HTTP schema fuzzing. |

### 3. Planted defects from Git history (evidence)

Three real `fix` commits in this repository were reproduced as toggleable defects in `tests/tools/schemathesis/fake_server.py`:

| Defect flag | Git commit | Pre-fix bug | Schemathesis result |
|-------------|------------|-------------|---------------------|
| `ignore_unknown_fields` | `436cdd86` (`fix: reject unknown JSON fields with 400 on write routes`) | `POST`/`PATCH` ignored unknown JSON fields and returned `201`/`200` instead of `400`. | **Caught** (`rc=1`, `unknown_field_refused` reported `"Unknown JSON field accepted"` on 4 operations). |
| `missing_auth_on_jobs_list` | `c62547f5` (`fix(server): mount route table per zone with shared middleware and both slash forms`) | Unauthenticated `GET /jobs/` returned `200 text/html` instead of `401`. | **Caught** (`rc=1`, `ignored_auth` failed `Examples`: `16 passed, 1 failed`). |
| `omit_session_project` | `f74af580` (`fix: Antigravity sign-in, fixed engine versions, engine column (#72)`) | `AgentSessionResponse` omitted `project`. | **Caught** (`rc=1`, `response_schema_conformance` failed `Examples: 13 passed, 4 failed` and `Stateful: 8 passed, 4 failed`). |

Command and output:
```
$ tests/tools/schemathesis/.venv/bin/pytest -v tests/tools/schemathesis/test_trial.py
tests/tools/schemathesis/test_trial.py::test_refuses_without_kubeconfig PASSED [ 10%]
tests/tools/schemathesis/test_trial.py::test_refuses_wrong_api_server PASSED [ 20%]
tests/tools/schemathesis/test_trial.py::test_refuses_non_trial_namespace PASSED [ 30%]
tests/tools/schemathesis/test_trial.py::test_creates_labeled_namespace_namespaced_rbac_and_cleans_up PASSED [ 40%]
tests/tools/schemathesis/test_trial.py::test_cleans_up_namespace_on_interrupt PASSED [ 50%]
tests/tools/schemathesis/test_trial.py::test_openapi_slice_structure PASSED [ 60%]
tests/tools/schemathesis/test_trial.py::test_schemathesis_passes_clean_fake_server PASSED [ 70%]
tests/tools/schemathesis/test_trial.py::test_schemathesis_catches_planted_defect[ignore_unknown_fields-Unknown JSON field accepted] PASSED [ 80%]
tests/tools/schemathesis/test_trial.py::test_schemathesis_catches_planted_defect[missing_auth_on_jobs_list-Authentication] PASSED [ 90%]
tests/tools/schemathesis/test_trial.py::test_schemathesis_catches_planted_defect[omit_session_project-project] PASSED [100%]
============================= 10 passed in 24.64s ==============================
```

Summary capture across clean and defective runs:
```
=== DEFECT=None rc=0 ===
  Operations: 17 selected / 17 total
  Examples:   17 passed
  Stateful:   3 passed (API Links: 3 covered / 35 selected / 35 total)
  Test cases: 50 generated, 50 passed

=== DEFECT=ignore_unknown_fields rc=1 ===
  Examples:   13 passed, 4 errors ("Unknown JSON field accepted" x4)
  Stateful:   3 passed
  Test cases: 48 generated, 44 passed, 4 errored

=== DEFECT=missing_auth_on_jobs_list rc=1 ===
  Examples:   16 passed, 1 failed
  Stateful:   3 passed

=== DEFECT=omit_session_project rc=1 ===
  Examples:   13 passed, 4 failed
  Stateful:   8 passed, 4 failed
```

### 4. What it cannot do here

- **No OpenAPI spec exists yet** in the server: the request/response envelopes and status codes still have to be derived from `internal/server/types/types.go` and `internal/server/handlers/*.go` until generated route specs exist.
- **Cannot evaluate Kubernetes CEL rules (`x-kubernetes-validations`)**: CRD-side cross-field and `oldSelf` immutability checks are stripped during OpenAPI 3.1 conversion.
- **Cannot generate strings for `\p{Cc}`**: Hypothesis rejects Unicode property escapes in CRD `pattern` fields (`^[^\p{Cc}]*$`); `generate_openapi.py` had to rewrite `\p{Cc}` to `\x00-\x1f\x7f` so generation succeeds.
- **Cannot verify asynchronous controller/worker side effects**: it checks HTTP status, headers, and response JSON only—not pod logs, git worktrees, CRD status transitions, or CLI/object agreement.
- **Cannot run the multi-role RBAC matrix natively**: `ignored_auth` only tests unauthenticated vs authenticated, not `viewer` vs `operator` vs `admin`.
- **Does not know domain preconditions without examples/fixtures**: on a real cluster, `POST` for `jobs`/`agentsessions`/`cronjobs` requires an existing ready `Agent`, an attached `Project`, and a valid `model`.

### 5. Own files needed, and what breaks on a tool upgrade

Own files in `tests/tools/schemathesis/` (5 Python files + `.gitignore` + this report):
- `generate_openapi.py`: builds the OpenAPI 3.1.0 slice from `deploy/crds/*.yaml` and handler contracts.
- `checks.py`: 2 custom checks (`unknown_field_refused`, `deleted_get_is_404`) loaded via `SCHEMATHESIS_HOOKS`.
- `run_trial.py`: CLI wrapper enforcing `KUBECONFIG`, `--expect-server`, `kubeadp-trial-*` namespace isolation, namespaced RBAC, and cleanup.
- `fake_server.py`: in-memory fake server with 3 toggleable defects from Git history.
- `test_trial.py`: 10 pytest unit and planted-defect tests.

What breaks when upgrading Schemathesis:
- `checks.py` imports `schemathesis.core.failures.CustomFailure` and uses `@schemathesis.check` with `(ctx, response, case)` signature; minor/major upgrades can rename or restructure `core.failures` or hook signatures.
- `run_trial.py` passes CLI flags (`--max-time`, `--checks`, `--report json,junit`, `--report-dir`, `--continue-on-failure`, `--workers`) and exact built-in check names (`ignored_auth`, `use_after_free`, `response_schema_conformance`, etc.); any flag/check rename breaks the invocation.
- `SCHEMATHESIS_HOOKS` loading semantics may change across major releases (e.g., 4.x -> 5.x).
