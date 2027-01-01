# tests/system — journey-based system suite

This suite replaces the old stress/dashboard suites. A case passes only if
it asserts a **result** against an **independent source of truth** (the
cluster CRD state, the worker pod filesystem, or what the scripted mock
model was told to do). It enforces this with a lint (rules 1 to 4) and
records which product surfaces each passing case actually exercised; the
release gate (`tests/system/coverage.py`) fails while any surface is open.

Python 3 standard library only. No pytest, no product builds, no network
beyond the target cluster itself.

The rules a test follows, and what enforces each, are in [RULES.md](RULES.md).
`job_prompt.py <group>` prints the instructions for writing tests of a group,
`accept.sh <ref>` is the only way a result is merged.

## Layout

```
tests/system/
  runner/
    run.py           entry point: discovery, case execution, two runtime
                     passes, --lanes orchestration, surfaces records, reports
    framework.py     CaseSpec, Context/assert_*/prove*, CaseResult (runtime,
                     pods_started), JSON + JUnit reports, the no-pod rule
    truth.py         cluster (kubectl) access, agent provisioning, pod
                     filesystem, scenario expectations; the ONE place the
                     gvisor pass puts runtimeClassName on the cluster
    rest.py          REST client (real + shared mixin for fake/stub)
    fake_product.py  offline fake: real worktrees + mock binaries, controller-shaped REST
    fake_j7..j10.py, fake_30/40/44/46/70/73/76.py
                     fake backends for the named surfaces (sessions, cronjobs,
                     provider quota, RBAC/share, ...) mounted by fake_product.py
    stub.py, stub_j7..j10.py
                     fault-injecting stubs for --self-proof (all answers broken)
    record.py        SurfaceRecorder: per-case surface usage (REST/worker
                     patterns, applied manifest spec fields, dimension pairs,
                     transitions, refused view, runtime pin)
    observe.py       transition observation (ctx.observe)
    prove_run.py     run-result proofs (ctx.prove_run)
    plan.py          the pair plan: draws still-open dimension pairs into the
                     sweep journeys, deterministic per KUBEADP_PLAN_SEED
    load.py          journey file loading
    gitea.py         gitea helpers for repository-backed cases
    ws.py            websocket client (share links, live events)
    ui_fixture.py    UI fixtures for the Playwright suite
    crd_validate.py  CRD schema validation of applied manifests
    lint.py          rules 1 to 4 over the journeys
    check.sh         lint + rules unit tests + self-proof for a case prefix
    test_refusal_open.py
                     unit tests: a refusal-only proof keeps its surface open
  coverage.py        release gate: compares surfaces/*.json records with the
                       full product surface universe (tests/coverage/surfaces.py);
                       exit 1 while any surface is open; --open lists the open
                       surfaces per area, most used first
  coverage_exceptions.yaml
  journeys/          ~200 journey files, j1..j59x, named <id>_<area>.py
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
    j19_settings.py  the pair-plan sweep (settings surface, one quarter)
    j20_jobs.py      Job lifecycle incl. podSpec.runtimeClassName rendering
    j66..j68         the pair-plan sweeps (kubectl / cli / mesh quarters)
    j74/j75          KubeadpConfig and AgentTemplate effects (shared cluster
                     state, declared shared=True, see lint rule 3)
    ...              (one file per id range; each file's docstring maps its
                       cases to the surfaces they prove)
  mocks/
    antigravity claude-code opencode   mock engine binaries (real CLI + HTTP + output formats)
    common.py scenarios.py
    samples/               recorded real-engine samples (see samples/README.md)
  ui/tests/        Playwright suite for the dashboard (separate runner)
  reports/         system-<mode>-<stamp>.{json,junit.xml} + surfaces/*.json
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

# both pod runtimes, one after the other (real mode):
python3 tests/system/runner/run.py --runtime both

# lanes: one lane per engine in parallel, then the shared-cluster cases alone
python3 tests/system/runner/run.py --lanes

# helpers
make system-lint       # rules 1 to 4
tests/system/runner/check.sh J20   # lint + rules + self-proof for a case prefix
```

Options for `run.py`: `--only <substring>` (repeatable, case-id is
uppercase), `--self-proof`, `--fake`, `--engines antigravity,claude-code,opencode`,
`--namespace <ns>`, `--workdir <dir>`, `--report-dir <dir>`, `--no-plan`,
`--keep`, `--runtime {default,gvisor,both}` and `--lanes` (real mode only).
Reports land in `tests/system/reports/`; passing case runs additionally
write one `surfaces/<case>.<engine>.json` record each.

### The runtime dimension (`--runtime`)

Runs execute **inside the agent's server pod**, so the pod runtime of a run
is the runtime of the Agent that hosts it
(`internal/controller/server_builder.go`; precedence Agent > AgentTemplate
> KubeadpConfig, see
`website/docs/operator-guide/sandbox-and-pod-security.md`). `--runtime
gvisor` runs only the gvisor pass; `--runtime both` runs the default-runtime
pass first and then the gvisor pass. In a gvisor pass the harness puts
`runtimeClassName: gvisor` on every Agent it creates — in ONE place,
`truth.Cluster.apply` (so objects a case applies itself go through the same
function); a value the case set itself always wins. The default pass never
touches the field.

Guards, so a run can never claim gvisor it did not run:

- before the gvisor pass the runner checks `kubectl get runtimeclass
  gvisor` and **refuses to run** (exit 2) if the RuntimeClass is missing;
- in `both`, cases that start no pod (no accepted manifest of a
  pod-starting kind) run once, in the default pass; the runner prints
  which;
- the gvisor pass names its cases `<case>/gvisor` in reports and its
  surface records `<case>.<engine>.gvisor.json`, so both passes are
  separate rows, never mixed;
- the runtime is a dimension of the model: every dimension pair exists
  twice, `runtime=default` and `runtime=gvisor`, and the gate stays red
  until both passes have really run.

A case that asserts the rendered `runtimeClassName` **from a template or
KubeadpConfig agentDefaults** (where the case's value must win over the
pass) calls `ctx.pin_runtime()`; the harness then does not inject for that
case.

### Lanes (`--lanes`, real mode)

The cluster allows a few concurrent agents and little shared state, so a
full real run is split into lanes: one lane **per engine** runs its
journey files in parallel namespaces (`kubeadp-lane-<engine>`), each with
its own port-forward to the server; afterwards the files whose cases
change the whole cluster (declared `shared=True` on the `CaseSpec`,
enforced by lint rule 3) run **alone**, one engine after the other, in the
default namespace. A case that already passed in the same report
directory is not run again, so a lane run can resume where a cut-off run
stopped. The lane identity (serviceaccount `journeys` +
cluster-admin binding) is created if absent and removed again at the end.
`--lanes` passes `--runtime` through to its children.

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
column only.

**Refusal answers keep a surface open.** A route or CLI command that a
case only ever sees refused (a 4xx/5xx answer, or a `prove_cli` with a
non-zero exit code) is recorded in the record's `refused` bucket and does
not count as covered: proving that the product says *no* is not proving
that the route does its work. If the same case also gets a successful
answer for the route, it counts. `tests/system/runner/test_refusal_open.py`
pins this rule at the recorder and the gate level.

The dimension value pairs of a run are recorded from the objects the case
really created (the merged view of the run's job or session, its agent and
project, with the caller and caller-role of the moment), and state
transitions with `ctx.observe(...)`.

Only passing runs write a record, and a later run of the same case adds
to the earlier record instead of replacing it. The gate aggregates the
records and compares them with the universe extracted from the product by
`tests/coverage/surfaces.py`:

```
python3 tests/system/runner/run.py --fake --report-dir /tmp/r
python3 tests/system/coverage.py --record /tmp/r/surfaces   # exit 1 while open
python3 tests/system/coverage.py --record ... --open        # list open surfaces
```

`--open` prints the open surfaces per area, most used first (usage = the
number of records mentioning the surface), so the next work picks the
surfaces the product actually leans on.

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

## Lint rule 3: shared cluster changes

A case that applies a `KubeadpConfig`, `CustomResourceDefinition`,
`ClusterRole` or `ClusterRoleBinding`, or restarts the controller, changes
state the whole cluster shares and must not run in parallel with other
cases: it declares `shared=True` on its `CaseSpec` (lint R3-1 refuses the
case otherwise) and `--lanes` runs it in the alone phase.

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
capability x engine pass/fail. A real run for the gate uses `--runtime
both`: every dimension pair must be proven on **both** pod runtimes, and
the report lists the `default` and the `/gvisor` rows separately.

## What is NOT done

- Filling coverage: the journeys do not yet exercise every surface the
  extractor lists (CLI commands, most daemon routes, condition states,
  metrics, events, chart values, most CRD spec fields) — the gate prints
  the open set per area, most used first.
- The gvisor pass and the `--lanes` orchestration are new in this round
  and have not been verified on the cluster yet: `--runtime both` and
  `--lanes` must each complete one green real run before they count
  (the 128 `runtime=gvisor` dimension pairs are open by design until the
  gvisor pass records them).
- Real-cluster history: the suite has run on the real cluster, and those
  runs found real defects (a job fork failing on gVisor nodes, an export
  failing while the job ends, a job staying Pending while the memory
  server is slow, a failed job whose status says nothing about why) —
  these were filed from production and the cases that catch them live in
  the fault/defect journeys.
- The dashboard Playwright suite (in-cluster, against the real server).
- Mock format verification: no recorded real-engine samples exist yet, so
  all mock output formats are marked **unverified**
  (`mocks/samples/README.md`).
