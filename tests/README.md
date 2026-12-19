# kubeadp Test Suites

This directory contains the end-to-end, stress, system journey, and Playwright UI test suites that gate kubeadp releases, together with shared helper libraries and a single surface coverage registry.

## Architecture & Responsibility Split

| Suite | Entry Point | Language | Responsibility |
|---|---|---|---|
| **Stress** (`tests/stress/`) | `bash tests/stress/run.sh` | Bash | Fast, production-safe cluster checks in an isolated `kubeadp-stress` namespace: CRD schema/CEL/immutability validation (positive & negative), REST route authz across SA role levels (`none`, `no-perm`, `viewer`, `web-user`, `admin`), engine parity, quota, A2A, security headers, and resilience. Time-boxed to 25 minutes. Outputs `report.json` and JUnit XML. |
| **System Journeys** (`tests/system/`) | `python3 tests/system/runner/run.py` | Python | Multi-step stateful end-to-end user journeys (`j1`..`j15`) covering job files, actions, projects, capacity, failure recovery, sessions, cronjobs, quota, access, health, auth, teams, persistence/logs, and hindsight usage. Gated by `tests/system/matrix.yaml` + `matrix_gen.py --check`. |
| **Dashboard UI** (`tests/ui/` & `tests/system/ui/`) | `cd tests/ui && npx playwright test` / `bash tests/system/ui/run-real.sh` | JavaScript (Playwright) | Full browser verification of every React route in `ui/src/App.tsx` and sidebar entry in `ui/src/components/Layout.tsx` across desktop/mobile and light/dark themes: forms, tabs, error states, console/network budgets, axe a11y, wording lint, and screenshot baselines. |
| **Surface Registry & Gate** (`tests/coverage/`) | `python3 -I tests/coverage/inventory.py [--gate]` | Python | Single source of truth (`surfaces.py`) extracting every REST route (`internal/server/authz.go`), CRD rule (`charts/kubeadp/crds/*.yaml`), UI route (`ui/src/App.tsx`), and sidebar entry (`ui/src/components/Layout.tsx`). `--gate` fails if any surface has no covering test. |

## Shared Libraries

Each language has one shared helper library to avoid duplicated polling, cleanup, and assertion logic:

- **Bash (`tests/lib/`)** — automatically sourced by `tests/stress/run.sh`:
  - `tests/lib/cleanup.sh`: `cleanup_init`, `cleanup_register <cmd>`, `cleanup_k8s <resource> <name> [ns]`, `cleanup_run` (LIFO cleanup via `trap cleanup_run RETURN`).
  - `tests/lib/wait.sh`: `wait_until <timeout_s> <interval_s> <desc> <cmd...>` (deadline-bounded polling instead of fixed sleeps).
  - `tests/lib/crd.sh`: `crd_expect_reject <desc> <ns_args> <extra_args> <manifest>` (asserts API server rejects invalid CRD manifests).
  - `tests/stress/lib/`: stress-specific helpers (`common.sh`, `k8s.sh`, `rest.sh`, `assert.sh`, `report.sh`).
- **Python (`tests/system/lib/`)**:
  - `tests/system/lib/wait.py`: `poll_until(predicate, timeout=..., interval=..., desc=...)`.
  - `tests/system/lib/cleanup.py`: `CleanupStack` context manager for LIFO resource cleanup.
- **JavaScript (`tests/ui/src/lib/`)**:
  - `tests/ui/src/lib/waits.js`: `gotoAndWaitReady(page, url, opts)` and `assertNoHorizontalOverflow(page, h, label)`.

## Directory Layout

```
tests/
├── README.md                  # This guide
├── lib/                       # Shared Bash helpers (cleanup, wait, crd)
├── coverage/
│   ├── surfaces.py            # Single surface extractor (REST, CRDs, UI)
│   └── inventory.py           # Markdown coverage report & --gate
├── stress/
│   ├── run.sh                 # Stress runner (--only, --list, --dry-run, --json, --junit)
│   ├── lib/                   # Stress runner libs (k8s, rest, assert, report)
│   └── cases/                 # Numbered case files (01-crds.sh .. 25-rest-routes-coverage.sh)
├── system/
│   ├── lib/                   # Shared Python helpers (wait, cleanup)
│   ├── runner/                # Journey runner (run.py --only / --skip-matrix)
│   ├── journeys/              # Multi-step journeys (j1_..j15_)
│   ├── matrix.yaml            # System surface coverage matrix
│   ├── matrix_gen.py          # Matrix generator & --check gate
│   └── ui/                    # System UI harness (run-real.sh, lint.sh)
└── ui/
    ├── build-mcp.js           # Builds/checks MCP sections from src/sections/
    └── src/
        ├── lib/               # Shared JS helpers (waits, overflow)
        ├── harness.js         # Playwright step/auth/error-budget harness
        ├── sections/          # Numbered UI test sections (01-..18-)
        └── specs/             # Standalone Playwright specs
```

## How to Add a Case

### 1. Stress Case (`tests/stress/cases/`)
- Add a function named `case_<area>_<nn>_<slug>()` in the matching numbered file (or a new `<nn>-<area>.sh` file).
- Put a single-line `# Description` comment immediately above the function (used by `run.sh --list`).
- Register cleanup with `cleanup_init; trap cleanup_run RETURN; cleanup_k8s ...` or `cleanup_register ...`.
- Use `crd_expect_reject` for negative CRD checks (`--dry-run=server` for cluster-scoped `KubeadpConfig`) and `wait_until` instead of fixed `sleep`.
- Verify with `bash -n tests/stress/cases/<file>.sh` and `bash tests/stress/run.sh --list`.

### 2. System Journey (`tests/system/journeys/`)
- Add steps to the relevant `j<n>_*.py` journey using `tests.system.lib.poll_until` and `CleanupStack`.
- Register any new surfaces in `tests/system/matrix.yaml` and verify with `python3 -I tests/system/matrix_gen.py --check`.

### 3. UI Section (`tests/ui/src/sections/`)
- Add steps via `await h.step('ui_<slug>', async () => { ... })` using `gotoAndWaitReady` and `assertNoHorizontalOverflow` from `../lib`.
- Use `h.allowExpectedError({ status, urlPattern })` only for intentionally simulated errors.
- Verify with `node --check`, `node tests/ui/build-mcp.js --check`, and `bash tests/system/ui/lint.sh`.

## Running Against a Cluster

```bash
# Stress suite (isolated kubeadp-stress namespace, auto-cleaned)
bash tests/stress/run.sh --report-dir /tmp/stress-report

# System journeys
python3 tests/system/runner/run.py --only j1

# Dashboard Playwright suite
cd tests/ui && npx playwright test
# Or against a live cluster via the real harness:
bash tests/system/ui/run-real.sh
```

## Case-ID Scheme & Lint

All three suites follow a uniform case-ID convention enforced by `python3 -I tests/coverage/inventory.py --lint` (and included in `--gate`):

- **Stress cases (`tests/stress/cases/*.sh`)**: `case_<area>_<nn>_<slug>` (lowercase alphanumeric + underscores, globally unique).
- **UI steps (`tests/ui/src/sections/*.js`)**: `ui_<slug>` (lowercase alphanumeric + underscores, globally unique).
- **System journeys (`tests/system/journeys/`)**: `j<n>_<slug>.py` (unique journey number `j<n>`).

## Offline Verification (No Cluster Required)

```bash
python3 -m py_compile tests/coverage/surfaces.py tests/coverage/inventory.py tests/system/lib/*.py
bash -n tests/lib/*.sh tests/stress/run.sh tests/stress/cases/*.sh
node --check tests/ui/src/lib/*.js tests/ui/src/sections/*.js
bash tests/system/ui/lint.sh
python3 -I tests/system/matrix_gen.py --check
node tests/ui/build-mcp.js --check
python3 -I tests/coverage/inventory.py --lint
python3 -I tests/coverage/inventory.py --gate
```
