# J1 dashboard system suite (`tests/system/ui/`)

Playwright (node) suite that drives the kubeadp web dashboard **inside the
test cluster** against the real server, using a ServiceAccount token of the
test namespace. Every value the dashboard displays is compared with an
independent source of truth — the REST API, the Job/Agent CRs via kubectl,
the worker pod filesystem via `kubectl exec`, or the fixture manifest written
by the J1 journey. Console errors and failed/unexpected requests fail every
test. It runs on 4 projects: desktop/mobile × light/dark.

This suite **does not create its own fixtures**. It consumes the J1 job from
the journey layer; the binding contract is [CONTRACT.md](CONTRACT.md).

## Files

| path | purpose |
|---|---|
| `CONTRACT.md` | J1 fixture contract with the parallel core job |
| `matrix.yaml` | coverage table: capability × surface (dashboard/rest/crd/fs) → case id or `unsupported` + reason |
| `run.sh` | runner: lint → deps → self-proof or real run |
| `lint.sh` | static rules (syntax, banned pass-styles, no known-defect markers, stub anchors, matrix holes) |
| `lint-matrix.js` | `matrix.yaml` validator (no coverage hole) |
| `playwright.config.js` | 4 projects (desktop/mobile × light/dark), single worker, no retries |
| `stub/server.js` | fault target for `--self-proof`: same DOM anchors, well-formed but wrong values |
| `lib/` | env, raw-fetch REST client, fixture loader, kubectl wrapper, truth comparators, page base (token login, theme, console/network hygiene) |
| `pages/` | page objects reading every displayed value via stable anchors |
| `tests/` | `00` fixture restore, `01` create+list+delete, `02` overview, `03` diff/files/todo, `04` logs/yaml, `05` actions (export/review/commit/discard/retry/kill) |
| `manifests/` | ServiceAccount+Role+RoleBinding, in-cluster Job |

## How to run

```bash
cd tests/system/ui
npm ci
npx playwright install --with-deps chromium   # needs node >= 18

# 1) lint (always runs first inside run.sh too)
bash lint.sh

# 2) self-proof: proves the cases can fail (see below)
bash run.sh --self-proof

# 3) real run (local, against a reachable server)
export BASE_URL=http://localhost:30080        # what the browser opens
export KUBADP_SERVER_URL=http://localhost:30080  # what the REST client calls
export TOKEN="$(kubectl -n kubeadp-ui-test create token kubeadp-ui-runner)"
export FIXTURE_FILE=/path/to/j1.json          # written by the J1 journey
bash run.sh
# add J1_RESTORE_CMD='<restore command>' to run all 4 projects;
# without it, only desktop-light runs (the actions spec kills j1-job).

# 4) in-cluster (manifests/ui-runner-*.yaml, image built by the core job)
kubectl apply -f manifests/ui-runner-rbac.yaml
kubectl apply -f manifests/ui-runner-job.yaml
kubectl -n kubeadp-ui-test logs job/kubeadp-ui-j1
```

The suite runs read-mostly: it reads the fixture CRs/pod, creates + deletes
only `j1-ui-*` jobs, and its actions (export/review/commit/discard/retry/kill)
operate on the J1 job, whose teardown/restore is the journey's job
(CONTRACT.md §4/§8).

## Authentication & OIDC (`21-auth.spec.js`)

`21-auth.spec.js` tests bearer-token sign-in and the browser OIDC flow. When the
`KUBEADP_OIDC_*` variables are unset, the `auth configuration` case fails loudly
unless `KUBEADP_SKIP_OIDC=1` is set (recorded as a known gap).

Required environment variables for OIDC browser tests:

- `KUBEADP_OIDC_ISSUER` — public issuer URL (e.g. `https://idp.example.org/realms/kubeadp`)
- `KUBEADP_OIDC_DISCOVERY` — in-cluster realm base URL
- `KUBEADP_OIDC_CLIENT_ID` — public client ID (PKCE, no secret)
- `KUBEADP_OIDC_USER` / `KUBEADP_OIDC_PASSWORD` — test user credentials
- `KUBEADP_OIDC_ADMIN_GROUP` — raw group name (user must be a member; arrives prefixed `oidc:`)
- `KUBEADP_OIDC_DASHBOARD_URL` — registered redirect URI host (e.g. `https://dash.example.org`; callback is `<url>/auth/callback`). When set, `playwright.config.js` enables the `oidc` project targeting this URL; the browser/runner executing these specs must be allowed by the gateway.

## What `--self-proof` proves

`run.sh --self-proof` starts `stub/server.js` — a stand-in for the dashboard
that renders **every DOM anchor the suite reads** but with **well-formed yet
wrong** values: a seeded job (`j1-job`) whose phase, worker fields, result,
usage, cost, files, todo items, diff, log lines, and YAML all differ from the
fixture; an agent list that contains the suite's agent; a create form that
accepts and stores a new job; and actions (retry/kill) that move the job
phase but record nothing durable. It then runs the suite once
(desktop-light) and **passes only if every test fails on a result
comparison**: zero passed, zero skipped, ≥1 ran, and no case died in setup
(a timeout, a missing navigation, an agent lookup that 404s, ...). The
verdict (`test-results/selfproof.txt`) reports, per case, the exact
comparison that failed.

It proves the suite's assertions are *real*: each case navigates the stub
and compares displayed values against an independent source (the fixture
manifest, the stub REST API, and — in place of the absent cluster — the
synthetic CR/pod stand-ins in `lib/k8s.js`), so a server whose values are
wrong everywhere cannot satisfy them. If a case ever passed against the
stub, that case is asserting the wrong thing (a status code, an emptiness, a
source grep); if a case died in setup, it never reached a comparison.
Either way the run fails and names the case.

What it does **not** prove: nothing about the real server. It cannot
validate real kubectl paths (the CR/pod values are synthetic stand-ins),
fixture correctness, RBAC, the restore hook, or that the real dashboard
renders — all of that needs a real run against the release images.

## What is not done (honest gaps)

- The self-proof has been executed here with a locally installed headless
  Chromium (`@playwright/test` 1.56.0, pinned in `package.json` /
  `package-lock.json`): all 9 cases fail on labeled comparisons, exit 0.
  The full four-project matrix and the real-cluster path have not been run
  (no cluster reachable in this environment).
- The in-cluster Job image (`__SYSTEM_UI_IMAGE__`) is a placeholder the
  tests/system core job must fill; its build (npm ci + playwright
  chromium with deps) is specified in the manifest header.
- Actions that need a live worker turn (message/interrupt/compact/pause/
  resume/unrevert) or that would destroy the shared fixture (clean, fork)
  are marked `unsupported` in `matrix.yaml` with reasons, per the J1 scope.
