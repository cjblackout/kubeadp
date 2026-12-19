# tests/system — second-generation test suite (KA-106)

This suite replaces the old stress/dashboard suites. A case passes only if
it asserts a **result** against an **independent source of truth** (the
cluster CRD state, the worker pod filesystem, or what the scripted mock
model was told to do). It enforces this with a lint (rules 1 and 4) and a
coverage matrix that fails on any hole.

Python 3 standard library only. No pytest, no product builds, no network
beyond the target cluster itself.

## Layout

```
tests/system/
  runner/
    run.py           entry point: discovery, matrix gate, case execution, reports
    framework.py     CaseSpec, Context/assert_*, CaseResult, JSON + JUnit reports
    truth.py         cluster (kubectl) access, pod filesystem, scenario expectations
    rest.py          REST client (real + shared mixin for fake/stub)
    fake_product.py  offline fake: real worktrees + mock binaries, controller-shaped REST
    fake_j7..j10.py  fake backends for the J7-J10 surfaces (sessions, cronjobs,
                      provider quota, RBAC/share) mounted by fake_product.py
    stub.py          fault-injecting stub for --self-proof (answers empty/zero/204/501)
    stub_j7..j10.py  stub backends for the same surfaces (all answers broken)
    matrix_check.py  matrix.yaml parser + hole check
    lint.py          rules 1 and 4 over journeys + matrix.yaml
  matrix_gen.py      regenerates matrix.yaml from the product; --check / --no-deferred
  matrix.yaml        capability x surface coverage table (generated)
  journeys/
    j1_job_files.py  J1, 12 cases (status/result/log/events/files/cat/diff/
                      diff-stat/export/commit/discard/review)
    j2_actions.py    J2, 12 cases (to-dos/messages/compact/fork/revert/interrupt/
                      pause/stop/kill/retry/session)
    j3_projects.py   J3, 5 cases (worker project listing, Agent->Project attach)
    j4_capacity.py   J4, 5 cases (maxConcurrentJobs queueing, cancel, timeout)
    j5_failures.py   J5, 7 cases (model error, quota 429, stall, lost, restart)
    j6_defects.py    J6, 15 cases (worker surfaces via the agent-worker proxy)
    j7_sessions.py   J7, 9 cases (orchestrator AgentSession lifecycle)
    j8_cronjobs.py   J8, 9 cases (CronJob schedule/concurrency/history/trigger)
    j9_quota.py      J9, 6 cases (provider quota strict/warn/audit + ledger)
    j10_access.py    J10, 8 cases (viewer/operator/admin RBAC + share links)
    j11_health.py    J11, 4 cases (CPU limit, concurrency, no restarts, latency)
    j12_auth.py      J12, 4 cases (bearer tokens, 401 routes, per-role RBAC, OIDC)
  mocks/
    antigravity claude-code opencode   mock engine binaries (real CLI + HTTP + output formats)
    common.py scenarios.py
    samples/               recorded real-engine samples (see samples/README.md)
  reports/             system-<mode>-<stamp>.{json,junit.xml}
```

## Running

```
# negative control (no cluster needed): every case must FAIL against the stub
make system-selfproof          # = python3 tests/system/runner/run.py --self-proof

# offline development (no cluster needed): fake cluster + fake REST, real worktrees
python3 tests/system/runner/run.py --fake

# real cluster (kubectl context + API):
KUBEADP_API_BASE=https://... KUBEADP_API_TOKEN=*** python3 tests/system/runner/run.py
make system-test SYSTEM_TEST_ARGS="--only J1-02 --engines antigravity"

# helpers
make system-matrix     # regenerate matrix.yaml from CRDs/routes/CLI/UI + hole check
make system-lint       # rules 1 & 4
```

Options for `run.py`: `--only <substring>` (repeatable), `--self-proof`,
`--fake`, `--engines antigravity,claude-code,opencode`, `--namespace <ns>`,
`--skip-matrix`. Reports land in `tests/system/reports/`.

The mock engines reach the worker pod through the product's existing
mechanisms only — no test-only switches in product code: the Agent's
`spec.extraVolumes`/`spec.extraVolumeMounts` (or `AGENT_RUN_{ANTIGRAVITY,CLAUDE,OPENCODE}_PATH`)
carry the mock binaries to `/tools/`.

## Authentication (J12)

`j12_auth.py` tests both ServiceAccount bearer tokens and external OIDC ID tokens.
For OIDC tests in real mode, set:

- `KUBEADP_OIDC_ISSUER` — public issuer URL (e.g. `https://idp.example.org/realms/kubeadp`)
- `KUBEADP_OIDC_DISCOVERY` — in-cluster base URL of the same realm reachable from test pods
- `KUBEADP_OIDC_CLIENT_ID` — public client ID (PKCE enabled, no client secret; **Direct access grants** enabled for API-level password grant)
- `KUBEADP_OIDC_USER` / `KUBEADP_OIDC_PASSWORD` — test user credentials
- `KUBEADP_OIDC_ADMIN_GROUP` — raw group name (arrives prefixed with `oidc:`)
- `KUBEADP_SKIP_OIDC=1` — optional, skips OIDC checks when no provider is configured

## What `--self-proof` proves

The stub target is a fault-injected product: a Job that "completed" with an
empty `jobId`, empty worker status, no files; REST answers of `200 {}`,
`[]`, `''`, `204`, `501`; a pod filesystem with no files. Every case must
**fail** against it. The run fails if:

- any case run *passes* against the stub — that case does not detect a
  broken product and is worthless;
- zero case runs executed (a discovery failure cannot self-certify);
- the coverage matrix has a hole.

So a green `--self-proof` proves each shipped case has teeth: it compares
against a real expected value, not against "did the request succeed".

## Release gate

A release passes the gate when, against the release images:
`--self-proof` passes, the matrix has no hole
(`matrix_gen.py --check --no-deferred`), both suites are green, and the
report lists capability x engine pass/fail. All eleven journeys (J1-J11)
are implemented and green offline (`--fake` + `--self-proof`); the gate
is not yet satisfiable end-to-end because the deferred rows below remain
`status: deferred` with a `KA-106` note.

## What is NOT done

- The remaining deferred surfaces: a subset of controller/worker routes,
  CRD spec fields, and CLI commands that no journey asserts yet —
  `status: deferred` with a `KA-106` note in `matrix.yaml`.
- The dashboard Playwright suite (in-cluster, against the real server).
- Real-cluster execution: only `--fake` and `--self-proof` have been
  exercised so far; the real kubectl/REST paths are unverified against a
  live cluster.
- Mock format verification: no recorded real-engine samples exist yet, so
  all mock output formats are marked **unverified**
  (`meta.mock_fidelity` in `matrix.yaml`; `mocks/samples/README.md`).
