# Dead Code, Unused Exports & Unreferenced Files — `rest` Area

Base commit: `a220c3d21153`. Every entry cites the exact search command and its result. Items that cannot be proven dead are placed in **Unproven**.

## 1. Proven Dead UI Files

| File | Lines | Exact search & result |
|---|---:|---|
| `ui/src/components/FeatureGate.tsx` | 37 | `git grep -n FeatureGate` across all non-vendor files returns only `ui/src/components/FeatureGate.tsx:27` (all other hits are `vendor/k8s.io/client-go/...`). Zero prod callers, zero test callers. |
| `ui/src/components/FormSection.tsx` | 79 | `git grep -n FormSection` shows every other file imports `FormSectionConfig` from `./FormShell` (never `FormSection` from `./FormSection`). Only `ui/src/components/FormSection.tsx:4,24,37` defines it, plus a stale prose mention in `ui/src/forms/README.md:3`. Zero prod callers, zero test callers. |
| `ui/src/components/SearchableSelect.tsx` | 2 | `git grep -n SearchableSelect` returns only `ui/src/components/SearchableSelect.tsx:2` (a pure re-export shim of `Select`). Zero prod callers, zero test callers. |

## 2. Proven Dead / Test-Only API Client Methods (`ui/src/api/client.ts`)

Verified with `git grep -n "\b<sym>\b" -- ui/ tests/ e2e/` (exact hit counts):

| Method | Line | Endpoint | Evidence |
|---|---:|---|---|
| `a2aApi.getPolicy` | 2935 | `GET /namespaces/{ns}/a2apolicies/{name}` | 1 hit total (its own definition). |
| `api.getAgentWorkerInfo` | 2162 | `GET /namespaces/{ns}/agents/{name}/worker/info` | 1 hit total (its own definition). |
| `api.getFeatures` | 2297 | `GET /features?...` | 1 hit total (its own definition). |
| `api.getJobEventsUrl` | 1858 | `/api/v1/namespaces/{ns}/jobs/{name}/events` | 1 hit total (its own definition). |
| `api.getJobPermissions` | 1848 | `GET /namespaces/{ns}/jobs/{name}/permissions` | 1 hit total (its own definition). |
| `api.moveTeamMember` | 2291 | `/namespaces/{ns}/teams/{group}/members/{agent}/move` | 1 hit total (its own definition). |
| `api.revertJob` | 1792 | `/namespaces/{ns}/jobs/{name}/revert` | 1 hit total (its own definition). |
| `api.setClusterRoleAvailable` | 2405 | `POST /clusterroles/{name}/available` | 1 hit total (its own definition). |
| `api.setRoleAvailable` | 2389 | `POST /namespaces/{ns}/roles/{name}/available` | 1 hit total (its own definition). |
| `api.updateConfig` | 2147 | `PUT/PATCH /config` | 2 hits total: `client.ts:2147` and `vi.fn()` mock in `ui/src/components/__tests__/UnifiedFormsPhase2.test.tsx:42`. Zero prod callers. |
| `api.updateCronJob` | 2109 | `PUT/PATCH /namespaces/{ns}/cronjobs/{name}` | 2 hits total: `client.ts:2109` and `vi.fn()` mock in `ui/src/components/__tests__/UnifiedFormsPhase2.test.tsx:36`. Zero prod callers. |
| `api.updateProject` | 2250 | `PUT/PATCH /namespaces/{ns}/projects/{name}` | 2 hits total: `client.ts:2250` and `vi.fn()` mock in `ui/src/components/__tests__/UnifiedFormsPhase2.test.tsx:39`. Zero prod callers. |

> **Not dead (verified):** `normalizeAuthStart` (`ui/src/api/client.ts:983`) IS called at `ui/src/api/client.ts:2208`. `requestText` (`client.ts:1610`) and `retryUnlessClientError` (`client.ts:1555`) are internal helpers inside `client.ts` (not called externally, kept inside the module).

## 3. Unproven (Needs Cross-Area Verification)

- **33 server routes not matched by UI client** (listed in [`contracts/api-client-usage.json`](contracts/api-client-usage.json)): e.g. `GET /api/v1/a2a/v1/directory`, `GET /api/v1/agents`, `GET /api/v1/agentsessions`, `GET /api/v1/agenttemplates`, `GET /api/v1/clusterroles*`, `GET /api/v1/cronjobs`, `GET /api/v1/jobs`, `GET /api/v1/namespaces`, `POST /api/v1/namespaces/{namespace}/agentsessions/name-preview`, `POST /api/v1/namespaces/{namespace}/jobs/name-preview`, `GET /api/v1/schemas/{kind}`, `GET /api/v1/system/logs/{pod}`, `GET /api/v1/namespaces/{namespace}/agents/{name}/terminal`, `GET /api/v1/namespaces/{namespace}/agentsessions/{name}/terminal`, etc. Many are used by `kubeadp-cli`, WebSocket connections, `EventSource`, or A2A mesh callers outside `ui/src/api/client.ts`, or matched via template literals that normalized differently. **Must be checked against Go/Rust callers before removing.**
- **`.claudeignore`** (2 lines in root): tool-specific ignore file; cannot prove nothing reads it externally.
- **`OWNERS`** (3 lines in root): GitHub/Prow convention; not referenced by code.
- **Duplicate dependency updater configs** (`.github/dependabot.yml` 63 lines vs `renovate.json` 39 lines): both are active repo-level configs; which one is active in GitHub settings cannot be proved from git alone.
- **Legacy `ui/src/forms/COVERAGE.md` & `tests/coverage/`**: documentation/audit scripts not invoked by CI workflows found in `.github/workflows/`; may still be run manually.
- **`tests/ui/` 132 PNG baselines**: large binary surface; `.github/workflows/dashboard-suite.yml` runs `tests/ui/` across all four projects (`desktop/mobile x light/dark`) without screenshot baseline comparison (lines 6–7), so baselines may only be used for manual visual regression.
- **Legacy `e2e/` Go Ginkgo suite** (1,801 lines): not invoked by `.github/workflows/operator-tests.yml` (check if referenced by `Makefile` or manual scripts in the Go area).
