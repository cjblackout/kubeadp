# tests/system — journey-based system suite

This suite replaces the old stress/dashboard suites. A case passes only if
it asserts a **result** against an **independent source of truth** (the
cluster CRD state, the worker pod filesystem, or what the scripted mock
model was told to do). It enforces this with a lint (rules 1 and 4) and
records which product surfaces each passing case actually exercised; the
release gate (`tests/system/coverage.py`) fails while any surface is open.

Python 3 standard library only. No pytest, no product builds, no network
beyond the target cluster itself.

## Layout

```
tests/system/
  runner/
    run.py           entry point: discovery, case execution, surfaces records, reports
    framework.py     CaseSpec, Context/assert_*/covers, CaseResult, JSON + JUnit reports
    truth.py         cluster (kubectl) access, pod filesystem, scenario expectations
    rest.py          REST client (real + shared mixin for fake/stub)
    fake_product.py  offline fake: real worktrees + mock binaries, controller-shaped REST
    fake_j7..j10.py  fake backends for the J7-J10 surfaces (sessions, cronjobs,
                      provider quota, RBAC/share) mounted by fake_product.py
    stub.py          fault-injecting stub for --self-proof (answers empty/zero/204/501)
    stub_j7..j10.py  stub backends for the same surfaces (all answers broken)
    record.py        SurfaceRecorder: per-case surface usage (REST/worker patterns,
                      applied manifest spec fields, ctx.covers(...) marks)
    lint.py          rules 1 and 4 over journeys
  coverage.py        release gate: compares surfaces/*.json records with the
                      full product surface universe (tests/coverage/surfaces.py);
                      exit 1 while any surface is open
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
  reports/             system-<mode>-<stamp>.{json,junit.xml} + surfaces/*.json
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
make system-lint       # rules 1 & 4
```

Options for `run.py`: `--only <substring>` (repeatable), `--self-proof`,
`--fake`, `--engines antigravity,claude-code,opencode`, `--namespace <ns>`.
Reports land in `tests/system/reports/`; passing case runs additionally
write one `surfaces/<case>.<engine>.json` record each.

## Surface recording and coverage gate

While a case runs, the recorder observes every REST call and worker call
(normalized to the route patterns of `internal/server/authz.go`,
`internal/server/server.go` public routes and
`src/kubeadp-agent/docs/routes.json`), every `spec` field of every applied
manifest, and every `kubeadp.io/` annotation/label/finalizer on those
objects. A route counts only when the case proves the CONTENT of its
answer or the effect of the call with `ctx.prove(kind, surface, actual,
expected)` (and `prove_in` / `prove_pattern` / `prove_condition` for the
other surface kinds); calls without such a proof show in the `applied`
column only. The dimension value pairs of a run are recorded from the
objects the case really created (the merged view of the run's job or
session, its agent and project, with the caller and caller-role of the
moment), and state transitions with `ctx.observe(...)`.

Only passing runs write a record, and a later run of the same case adds
to the earlier record instead of replacing it. The gate aggregates the
records and compares them with the universe extracted from the product by
`tests/coverage/surfaces.py`:

```
python3 tests/system/runner/run.py --fake --report-dir /tmp/r
python3 tests/system/coverage.py --record /tmp/r/surfaces   # exit 1 while open
python3 tests/system/coverage.py --record ... --open        # list open surfaces
```

Known-open surfaces that cannot be reached by any test carry a reason per
entry in `tests/system/coverage_exceptions.yaml` and name the
real-cluster case that proves them, if there is one; a surface that is
merely hard offline stays open. There is no `deferred` status anymore: a
surface is either covered by a passing case, excepted under that rule, or
the gate is red.

The dimension value pairs converge over runs: each run draws the
still-open setting pairs into the sweep journeys (the pair plan,
deterministic per `KUBEADP_PLAN_SEED`). On a fresh checkout the first run
draws from the full settable pair space and the second run draws from the
first run's records, so the procedure — run the offline suite twice —
makes the pair figure reproducible from a fresh checkout.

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
- zero case runs executed (a discovery failure cannot self-certify).

So a green `--self-proof` proves each shipped case has teeth: it compares
against a real expected value, not against "did the request succeed".

## Release gate

A release passes the gate when, against the release images:
`--self-proof` passes, `tests/system/coverage.py` exits 0 (every product
surface covered by a passing case run or excepted with a reason in
`coverage_exceptions.yaml`), both suites are green, and the report lists
capability x engine pass/fail.

## What is NOT done

- Filling coverage: the journeys do not yet exercise every surface the
  extractor lists (CLI commands, most daemon routes, condition states,
  metrics, events, chart values, most CRD spec fields) — the gate prints
  the open set per kind.
- The dashboard Playwright suite (in-cluster, against the real server).
- Real-cluster execution: only `--fake` and `--self-proof` have been
  exercised so far; the real kubectl/REST paths are unverified against a
  live cluster.
- Mock format verification: no recorded real-engine samples exist yet, so
  all mock output formats are marked **unverified**
  (`mocks/samples/README.md`).
