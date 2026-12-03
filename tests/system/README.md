# tests/system — second-generation test suite (KA-106, phase 1)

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
    stub.py          fault-injecting stub for --self-proof (answers empty/zero/204/501)
    matrix_check.py  matrix.yaml parser + hole check
    lint.py          rules 1 and 4 over journeys + matrix.yaml
  matrix_gen.py      regenerates matrix.yaml from the product; --check / --no-deferred
  matrix.yaml        capability x surface coverage table (generated)
  journeys/
    j1_job_files.py  journey J1, 12 cases (status/result/log/events/files/cat/
                     diff/diff-stat/export/commit/discard/review)
  mocks/
    agy claude opencode   mock engine binaries (real CLI + HTTP + output formats)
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
make system-test SYSTEM_TEST_ARGS="--only J1-02 --engines agy"

# helpers
make system-matrix     # regenerate matrix.yaml from CRDs/routes/CLI/UI + hole check
make system-lint       # rules 1 & 4
```

Options for `run.py`: `--only <substring>` (repeatable), `--self-proof`,
`--fake`, `--engines agy,claude,opencode`, `--namespace <ns>`,
`--skip-matrix`. Reports land in `tests/system/reports/`.

The mock engines reach the worker pod through the product's existing
mechanisms only — no test-only switches in product code: the Agent's
`spec.extraVolumes`/`spec.extraVolumeMounts` (or `AGENT_RUN_{AGY,CLAUDE,OPENCODE}_PATH`)
carry the mock binaries to `/tools/`.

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
report lists capability x engine pass/fail. Phase 1 ships J1 plus the
framework; the gate is not yet satisfiable end-to-end because the rows
below are deferred.

## What is NOT done (phase 1 scope)

- Journeys J2–J11 (to-dos/sessions, projects, capacity, failures, agents,
  orchestrator sessions, cronjobs, quota, access, load) — every
  non-J1 row in `matrix.yaml` is `status: deferred` with a `KA-106` note.
- The dashboard Playwright suite (in-cluster, against the real server).
- Real-cluster execution: only `--fake` and `--self-proof` were exercised
  in phase 1; the real kubectl/REST paths are unverified against a live
  cluster.
- Mock format verification: no recorded real-engine samples exist yet, so
  all mock output formats are marked **unverified**
  (`meta.mock_fidelity` in `matrix.yaml`; `mocks/samples/README.md`).
