# Duplicates — `rest` Area

Code, tests, mocks, and documentation doing the same thing in more than one place (base commit `a220c3d21153`).

## 1. Documentation Duplicated Between `docs/` and `website/docs/`

Exact evidence from `consolidation/rest/contracts/doc-topics.json` (45 topics appear in >1 markdown file) and line counts:

| Topic | Place A | Place B | What is the same / differs | Est. lines removable |
|---|---|---|---:|---:|
| Releasing | `docs/releasing.md` (230 lines) | `website/docs/operations/releasing.md` (236 lines) | Both document release process & versioning. One should be canonical and the other a link/redirect. | ~220 |
| Upgrading | `docs/upgrading.md` (177 lines) | `website/docs/operations/upgrading.md` (369 lines) + `upgrading-2026.12.2.md` (518 lines) | Overlapping upgrade instructions across 3 files. | ~170 |
| Troubleshooting | `docs/troubleshooting.md` (337 lines) | `website/docs/operations/troubleshooting.md` (382 lines) | Both cover common failure modes & debugging steps. | ~300 |
| Share link | `website/docs/features/share-link.md` (156 lines) | `website/docs/use-cases/agent-share-link.md` (145 lines) | Same feature documented in both `features/` and `use-cases/`. | ~100 |
| Plugins | `website/docs/features/plugins.md` (165 lines) | `website/docs/use-cases/agent-plugins.md` (263 lines) | Overlapping plugin installation & config docs. | ~120 |
| General config / CLI / install | `docs/deployment.md` (217 lines), `docs/agent-images.md` (110 lines) | `website/docs/getting-started.md` (181), `website/docs/setting-up-agent.md` (588), `website/docs/features/agent-configuration.md` (425) | Repeated install/config snippets across 5+ pages (see `doc-topics.json`). | ~250 |

## 2. Parallel Test Suites & Mocks

| Area | Locations | What is duplicated | Est. lines removable |
|---|---|---|---|
| **Two Playwright dashboard suites** | `tests/system/ui/` (52 files, 7,630 lines, 28 `test()` cases) vs `tests/ui/` (182 files, 5,038 text lines + 132 PNG baselines, 8 `test()` cases + 10 sections) | Both drive Playwright against the dashboard UI with their own `playwright.config.js`, `package.json`, `run*.sh`, fixture/stub serving, and overlapping messaging checks (see `test-cases.json` exact overlaps: `23-agent-messaging.spec.js` duplicates `AgentMessagingPage.test.tsx` on 3 named cases). | ~2,500–4,000 |
| **Three end-to-end cluster suites** | `tests/stress/` (69 files, ~19,700 lines, bash) vs `tests/system/journeys/` + `runner/` (33 files, 12,057 lines, Python) vs `e2e/` (5 files, 1,801 lines, Go Ginkgo) | All three test operator/server/agent lifecycles (jobs, cronjobs, templates, auth, teams) in separate languages with separate harnesses. | ~5,000–8,000 (long-term merge into one harness) |
| **Mock LLM / Hindsight / OIDC & Engine mocks** | `tests/stress/mock-{hindsight,llm,oidc}/` (339 lines) vs `tests/system/mocks/{opencode,claude-code,antigravity,common.py,scenarios.py}` (1,668 lines) vs `ui/src/mocks/handlers.ts` (>1,050 lines) | Separate mock implementations for backend/engine behaviour. `tests/stress/run.sh:133` and `tests/stress/test-harness.sh:273` even duplicate `cleanup()`. | ~400–600 |
| **Repeated Vitest boilerplate across Create/List pages** | `ui/src/pages/__tests__/*.test.tsx` (per `test-cases.json`: identical test titles across 4–5 page test files: `renders page title`, `renders cancel and submit buttons`, `renders form fields`, `shows error state when api fails`, `renders page title and description`) | Table-driven shared test helpers would eliminate copy-pasted setup/assertions across 10+ page test files without dropping a single case. | ~600–1,000 |

## 3. UI Code Duplication Patterns

| Pattern | Locations | What is the same / differs | Est. lines removable |
|---|---|---|---|
| **Monolithic `ui/src/api/client.ts` query-string builders** | `ui/src/api/client.ts:1658-1675`, `1872-1887`, `1959-1972`, `2020-2048`, `2077-2092`, `2137-2139` | Identical `URLSearchParams` assembly for `name`, `labelSelector`, `state`, `limit`, `offset`, `sortOrder` copy-pasted across ~7 list endpoints. A single `buildListQuery(params)` helper replaces all of them. | ~150 |
| **Separate Create/Edit pages per resource** | `ui/src/pages/{Agent,AgentTemplate,CronJob,Project,Role,Session,Team}{Create,Edit}Page.tsx` (14 thin page files) | Most Create/Edit pages only parse URL params and wrap `<ResourceForm mode="create|edit" />`. A single parameterized wrapper or route config handles all of them. | ~500 |
| **Duplicated `ui/src/forms/registry/*.ts` field lists** | `ui/src/forms/registry/*.ts` (12 files, 958 entries) vs `*Form.tsx` components | Registry files restate every CRD field path by hand alongside the actual form components and OpenAPI schema endpoint (`/api/v1/schemas/{kind}`). | ~800 |
| **Fragmented log utilities** | `ui/src/utils/log{Filters,Streams,State,Types}.ts` + `parseLogLine.ts` (869 lines across 5 files) | Five tightly coupled modules with small types/helpers that belong in 1–2 cohesive modules. | ~200 |
| **Legacy naming remnants** | `git grep -E "peerGroup|jobset|agent-run|AGENT_RUN"` finds **100 lines** in `rest` (`peerGroup`: 15, `jobset`: 40, `agent-run|AGENT_RUN`: 46) plus **302 lines** matching `KA-[0-9]+`/suppressions/TODOs across `ui/src/`, `tests/`, `e2e/` (e.g., `tests/system/matrix.yaml:5-304`, `tests/system/journeys/j4_capacity.py:7,237,293`, `tests/system/journeys/j6_defects.py:3,10,14,513`). | Old terminology and task-ID comments carried forward in tests/docs. | ~200 |
| **Duplicate `dependency` updaters** | `.github/dependabot.yml` (63 lines) and `renovate.json` (39 lines) | Both Dependabot and Renovate are configured in the same repository. | ~39 or ~63 (approval item) |

## Summary of Largest Savings Opportunities (Est.)

1. Consolidate `tests/system/journeys/` + `tests/stress/` + `e2e/` onto one harness: ~5,000–8,000 lines (long-term)
2. Merge `tests/ui/` and `tests/system/ui/` Playwright suites: ~2,500–4,000 lines
3. Deduplicate `docs/` vs `website/docs/operations/` + `features/` vs `use-cases/`: ~1,160 lines
4. Table-drive repeated Vitest page tests (`*CreatePage.test.tsx`, `*Page.test.tsx`): ~600–1,000 lines
5. Collapse `ui/src/forms/registry/*.ts` duplication via schema-driven metadata: ~800 lines
6. Parameterize Create/Edit page wrappers (14 files): ~500 lines
7. Consolidate mock servers across `tests/stress/` and `tests/system/`: ~400–600 lines
8. Merge `ui/src/utils/log*.ts` + `parseLogLine.ts`: ~200 lines
9. Extract `buildListQuery()` in `ui/src/api/client.ts`: ~150 lines
10. Delete verified dead UI components & unused API client methods (see `dead.md`): ~200+ lines
