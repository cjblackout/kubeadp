# Consolidation Map — `rest` Area

Scope: `ui/`, `tests/`, `e2e/`, `website/`, `docs/`, `agents/`, `ci/`, `.github/`, and root files (excluding `go.mod` and `Makefile`).
Base commit: `a220c3d21153` (`git rev-parse HEAD`).
Tracked files: **861** non-vendor files (**156,658** total lines; **65,217** prod, **67,290** test, **24,151** generated; exact breakdown in [`lines.txt`](lines.txt), verified partition in [`check-files.py`](check-files.py)).

> Note: A2A `list_agents` returned `deepseek`, `qwen`, and `saia` rather than `ka190-map-go`/`ka190-map-rust`; concept names below are aligned directly with the shared normative specifications (`SPEC.md` and `src/kubeadp-agent/SPEC.md`).

---

## 1. Module Inventory

### 1.1 Console (`ui/` — 387 files, 71,542 lines)

| Module | Files | Lines (prod / test / gen) | Purpose | Callers | Owns | State read / written |
|---|---:|---:|---|---|---|---|
| `ui/src/App.tsx` | 1 | 107 / 0 / 0 | Top-level React Router route table (41 routes including 2 redirects: `/service-accounts -> /agents`, `/a2a -> /messaging`). | `ui/src/index.tsx` | Console route map | URL pathname |
| `ui/src/auth.ts` | 1 | 384 / 0 / 0 | Auth token & OIDC session helpers, expiry tracking, logout/redirect handling. | `AuthGate`, `LoginPage`, `api/client.ts` | Browser auth state | `localStorage`: `kubeadp.token`, `kubeadp.token.exp`; cookies via `utils/cookies.ts` |
| `ui/src/api/client.ts` | 1 | 2,976 / 0 / 0 | Monolithic typed REST client (`api` and `a2aApi` objects, `API_BASE = '/api/v1'`, 161 exported methods/functions, inline DTO interfaces). | All pages, forms, hooks, `components/` | REST client contract & frontend DTO types | Network HTTP (`fetch`); auth headers/CSRF cookie |
| `ui/src/api/__tests__/` | 4 | 0 / 360 / 0 | Unit tests for `api/client.ts` (auth, errors, routes). | Vitest | Client contract tests | Mocked `fetch` |
| `ui/src/contexts/` | 3 | 174 / 0 / 0 | React context providers (`NamespaceContext`, theme/toast contexts). | `App.tsx`, `Layout.tsx`, pages | Selected namespace state | `localStorage`: `kubeadp:last-namespace` |
| `ui/src/hooks/` | 8 | 688 / 0 / 0 | Reusable hooks including `useFilterState.ts` (URL-persisted table filter/sort/order). | List pages, detail pages, forms | Filter/polling/form hooks | URL search params (`name`, `labels`, `sort`, `order`) |
| `ui/src/lib/` | 6 | 328 / 0 / 0 | Shared UI styling/constants (`menuStyles.ts`, formatting helpers). | `Select`, `MultiSelect`, `DropdownMenu`, etc. | Control visual tokens | None |
| `ui/src/forms/` | 19 | ~2,000 / ~209 / 0 | CRD-to-form field registry (`registry/*.ts`, 12 object registries, 958 mode-field entries), `coverage.ts`, `fieldRegistry.ts`, `spec.ts`, `specFields.tsx`, `COVERAGE.md`. | Forms & `forms/__tests__` | Form field completeness contract | CRD OpenAPI schemas (via server `/api/v1/schemas/{kind}` or static fixtures) |
| `ui/src/components/` (core + subdirs `pod/`, `messaging/`, `__tests__/`) | 212 | ~28,000 / ~8,152 / 0 | Shared layout (`Layout.tsx`, 626 lines), tables (`ResourceTable.tsx`, 578), forms (`FormShell.tsx`, 760; `AgentForm.tsx`, 477; `SessionForm.tsx`, 577; `JobOptionsForm.tsx`, 540; `pod/VolumesSection.tsx`, 770; `messaging/RuleForm.tsx`, 494), drawers (`SessionDrawer.tsx`, 615), logs (`LogScreen.tsx`, 520), tabs (`AgentWorkerTabs.tsx`, 765; `AccessTab.tsx`, 617; `QuotaPanel.tsx`, 646; `AgentSettings.tsx`, 651). | Pages and other components | UI controls, CRUD forms, visual panels | `localStorage`: `kubeadp:sidebar-collapsed-sections`; URL params (`namespace`, `agent`, `rerun`) |
| `ui/src/pages/` | 63 | ~11,000 / ~2,183 / 0 | Route page components (largest: `AgentDetailPage.tsx`, 1,208; `AgentMessagingPage.tsx`, 887; `JobDetailPage.tsx`, 675; `ProjectDetailPage.tsx`, 573; `CronJobDetailPage.tsx`, 555; `DashboardPage.tsx`, 504; `JobsPage.tsx`, 501). | `ui/src/App.tsx` | Page-level orchestration & views | URL params (`create`, `session`, `template`, `login_error`, `namespace`) |
| `ui/src/utils/` | 31 | ~2,300 / ~596 / 0 | Pure utilities: log parsing/filtering/streams (`logFilters.ts`, 294; `logStreams.ts`, 236; `parseLogLine.ts`, 200; `logState.ts`, 89; `logTypes.ts`, 50), `time.ts` (156), `cron.ts` (113), `jobStatus.ts` (98), `teamHealth.ts` (69), `templates.ts` (65), `terminal.ts` (36), `theme.ts` (33), `cookies.ts` (26), `roleRoutes.ts` (23). | Pages, components, hooks | Status labels, log parsing, theme, cookie helpers | `localStorage`: `kubeadp-theme`; `document.cookie` |
| `ui/src/mocks/` & `ui/src/test/` | 7 | 0 / 3,016 / 0 | MSW request handlers (`handlers.ts` >1,050 lines) and test helpers/fixtures. | Vitest, `tests/ui/serve-fixtures.js` | Mocked REST API for UI tests | In-memory mock fixtures |
| `ui/src/__tests__/` | 8 | 0 / 815 / 0 | Top-level UI integration unit tests. | Vitest | UI unit test coverage | Mocked API |
| `ui/embed.go` & `ui/embed_test.go` | 2 | 68 / 117 / 0 | Go `embed.FS` wrapper serving compiled UI bundle from the server binary. | `internal/server/` | Embedded frontend asset contract | Built `dist/` assets |
| `ui/` config & lockfile | 16 | ~800 / ~100 / 6,826 | `webpack.config.js`, `tailwind.config.js`, `vitest.config.ts`, `vitest.setup.ts`, `tsconfig*.json`, `package.json`, `pnpm-lock.yaml` (6,826 gen), `public/`. | Build/CI/test | Frontend build & test config | None |

### 1.2 Test Suites (`tests/` — 363 files, 52,250 lines; `e2e/` — 5 files, 1,801 lines)

| Module | Files | Lines | Purpose | Callers | Owns | State read / written |
|---|---:|---:|---|---|---|---|
| `tests/stress/` | 69 | ~19,700 | Shell-based cluster stress suite: 47 case files (`cases/`, 16,973 lines), `run.sh` (554), `gen-cases.py` (795), `test-harness.sh` (370), `lifecycle.sh` (96), `lint-cases.sh` (41), `lib/` (1,128), `manifests/` (151), `dryrun-bin/` (71), and 3 mocks (`mock-hindsight`, 175; `mock-llm`, 87; `mock-oidc`, 77). | Manual / release gate | Live cluster stress verification | Live k8s cluster (`$STRESS_NS`), `/tmp/reqs.jsonl` in mock-llm |
| `tests/system/runner/` | 18 | 7,608 | Second-generation Python system-test runner framework. | `tests/system/journeys/` | System suite execution/assertion harness | Live k8s cluster & REST API |
| `tests/system/journeys/` | 15 | 4,449 | 15 journey files (`j1`–`j15`, 104 `run_*` functions) exercising jobs, actions, projects, capacity, failures, defects, sessions, cronjobs, quota, access, health, auth, teams, persistence/logs, hindsight usage. | `tests/system/runner/` | End-to-end journey specs | Live k8s cluster |
| `tests/system/ui/` | 52 | 7,630 | Playwright dashboard suite (23 `tests/*.spec.js` + 1 `specs/hindsight-bank.spec.js`, 28 `test()` cases, plus `pages/`, `lib/`, `stub/`, `run.sh`, `run-real.sh`, `lint-matrix.js`). | Manual / system suite (NOT run by `dashboard-suite.yml`) | Dashboard E2E specs | Browser / stub or live server |
| `tests/system/mocks/` | 6 | 1,668 | Python engine mocks (`opencode` 480, `claude-code` 332, `antigravity` 289, `common.py` 297, `scenarios.py` 253) + `samples/`. | `tests/system/journeys/` | Deterministic engine mock behavior | None (in-process/stdio) |
| `tests/system/matrix.yaml` & `matrix_gen.py` | 2 | 2,927 | Generated requirement-to-test matrix (2,084 gen + 843 generator). | CI / release checks | Traceability matrix | Repo files |
| `tests/ui/` | 182 | 5,038 text + 132 PNG baselines | Standalone Playwright fixture/visual/a11y/crawl suite (`src/sections/01–10`, `src/specs/`, `serve-fixtures.js`, `build-mcp.js`, `run-mcp.py`, `baselines/{desktop,mobile}-{light,dark}/`). | `.github/workflows/dashboard-suite.yml` (runs all 4 projects, no PNG diff), manual | Fixture dashboard tests & screenshot baselines | Browser, fixture server |
| `tests/coverage/` | 3 | 1,154 | `inventory.py` (562), `surfaces.py` (367), `surface-map.yaml` (225) for API/CRD surface coverage tracking. | Audit / manual | Surface inventory | Repo source files |
| `tests/lib/`, `tests/chart/`, `tests/docs/`, `tests/testdata/` | 9 | ~450 | Shared shell helpers (`surface.sh`, `cleanup.sh`, `crd.sh`, `wait.sh`, `all.sh`), `chart/test-reuse-values.sh` (98), `docs/check-examples.py` (100), `testdata/log_masking_cases.json` (33), `run-creds-policy.json` (57). | Suites & CI | Shared helpers & static test data | None |
| `e2e/` | 5 | 1,801 | Go Ginkgo E2E tests (`server_test.go` 839, `agenttemplate_test.go` 410, `suite_test.go` 382, `cronjob_test.go` 159, `kind-config.yaml` 11). | Kind cluster / manual | Legacy operator E2E specs | Kind cluster |

### 1.3 Docs, Website, CI, Workflows, Agents, Root

| Module | Files | Lines | Purpose | Callers | Owns | State read / written |
|---|---:|---:|---|---|---|---|
| `website/` | 62 | 11,073 prod / 13,713 gen | Docusaurus documentation site (`docs/` 47 md, `blog/` 2 md, `docusaurus.config.ts`, `sidebars.ts`, `src/`, `static/`, `pnpm-lock.yaml`). | `.github/workflows/docs.yml` | Published documentation site | GitHub Pages |
| `docs/` | 18 | 2,577 text (+ PNGs) | Internal/engineering docs, ADRs (`adr-a2a-mesh-control-plane.md`, `adr-operator-daemon-contract.md`, `adr-team-cr-features.md`), ops docs (`releasing.md`, `troubleshooting.md`, `upgrading.md`, `deployment.md`, `go-upgrade-sop.md`), testing guides (`ui-testing.md`, `manual-testing.md`). | Developers | ADRs & internal SOPs | None |
| `.github/` | 8 | 1,052 | 6 workflows (`build.yaml` 351, `build-kubeadp-agent.yml` 212, `kubeadp-agent-tests.yml` 188, `dashboard-suite.yml` 93, `operator-tests.yml` 46, `docs.yml` 43), `dependabot.yml` (63), `GHCR_SETUP.md` (56). | GitHub Actions | CI/CD automation | GHCR, GitHub Releases, Pages |
| `agents/` | 3 | 449 | Example/echo agent image build (`README.md` 277, `Makefile` 143, `echo/Dockerfile` 29). | Manual | Echo agent example | None |
| `ci/` | 2 | 337 | `ci/envtest/ensure-envtest.sh` (192), `ci/lint/run-lint.sh` (145). | Workflows / local | Envtest bootstrap & lint runner | Tool cache on disk |
| `<root>` (13 files) | 13 | 1,864 | `AGENTS.md` (457), `CONTRIBUTING.md` (394), `SPEC.md` (363), `go.sum` (219), `README.md` (128), `.golangci.yml` (86), `.gitignore` (85), `Dockerfile` (60), `renovate.json` (39), `License` (21), `.pre-commit-config.yaml` (6), `OWNERS` (3), `.claudeignore` (2). | All contributors/tools | Top-level specs, build, lint & repo metadata | None |

---

## 2. Cross-Cutting Concepts and Multiple Owners

| Concept | Defined / Decided In (`rest` area) | Cross-Area Owners (per `SPEC.md` / `src/kubeadp-agent/SPEC.md`) | Notes |
|---|---|---|---|
| **Job status / phase & labels** | `ui/src/utils/jobStatus.ts`, `ui/src/api/client.ts` (DTOs), `ui/src/mocks/handlers.ts` | Go: `api/v1alpha1/job_types.go`, `internal/controller/job_state.go`; Rust: `src/kubeadp-agent/src/core/job.rs` | UI re-encodes status strings & display labels separately from Go/Rust enums. |
| **Job start options** | `ui/src/components/JobOptionsForm.tsx` (540), `ui/src/components/JobSpecForm.tsx`, `ui/src/forms/registry/job.ts`, `ui/src/api/client.ts` | Go: `api/v1alpha1/job_types.go`, `internal/controller/job_direct_submit.go`; Rust: `core/job.rs`, `core/args.rs` | Mirrored across CRD, form registry, form UI, API client, and mocks. |
| **Engine names (`opencode`, `antigravity`, `claude-code`) & capability labels** | `ui/src/api/client.ts`, `ui/src/components/AgentWorkerTabs.tsx`, `tests/system/mocks/{opencode,antigravity,claude-code}`, `SPEC.md` §1.3–2.1 | Go: `api/v1alpha1/`, `internal/controller/`; Rust: `src/kubeadp-agent/src/engine/` | Three separate engine mocks in `tests/system/mocks/` plus hardcoded strings in UI & docs. |
| **REST API contract (149 routes)** | `ui/src/api/client.ts` (161 methods), `ui/src/mocks/handlers.ts` (MSW mirror), `tests/coverage/surface-map.yaml` | Go: `internal/server/authz.go` (`RouteAuthzTable`) | 33 server routes have no UI client caller; 9+ client methods have zero prod callers (see `dead.md`). |
| **CRD form schema / completeness** | `ui/src/forms/registry/*.ts` (12 files, 958 entries), `ui/src/forms/coverage.ts`, `ui/src/forms/COVERAGE.md`, plus actual form components (`*Form.tsx`) | Go: `charts/kubeadp/crds`, `internal/server/` (`/api/v1/schemas/{kind}`) | Field lists maintained in both form components AND hand-written `registry/*.ts` files. |
| **Auth / OIDC / session cookie** | `ui/src/auth.ts`, `ui/src/utils/cookies.ts`, `ui/src/pages/LoginPage.tsx`, `tests/stress/mock-oidc/` | Go: `internal/server/oidc`, `internal/server/authz.go` | Token storage in `localStorage` (`kubeadp.token`, `kubeadp.token.exp`) plus cookie CSRF handling. |
| **Log parsing & filtering** | `ui/src/utils/logFilters.ts` (294), `logStreams.ts` (236), `parseLogLine.ts` (200), `logState.ts` (89), `logTypes.ts` (50), `ui/src/components/LogScreen.tsx` (520) | Go: `internal/server/` log endpoints; Rust: structured log output | 5 separate utility modules + 520-line screen component. |
| **Operations documentation (releasing, upgrading, troubleshooting)** | `docs/{releasing,upgrading,troubleshooting}.md` AND `website/docs/operations/{releasing,upgrading,upgrading-2026.12.2,troubleshooting}.md` | None | Dual maintenance in `docs/` and `website/docs/operations/` (see `duplicates.md`). |
| **System / UI testing** | `tests/stress/` (16,973 case lines), `tests/system/journeys/` + `runner/` + `ui/` (22,600+ lines), `tests/ui/` (5,038 lines + 132 PNGs), `e2e/` (1,801 lines) | Go unit/integration tests, Rust crate tests | Four overlapping test harnesses with separate runners and mocks. |
