# Budget (Round 2) — Derived From Measured Ratios

Rules enforced in this budget:
1. Only a module of the **same kind** may use the ratio of a measured example (`rust_engines.rs`, `go_handlers_proxy.go`, `ui_agent_kind.tsx`, `test_proof_go.md`, `test_proof_rust.md`).
2. Every other module is marked **`not known`** with a `[low, high]` range.
3. Numbers are **never** adjusted to hit 50%. When Expected > 50%, §3 names the exact contracts/features causing it and what the user could give up.

## 1. Area Totals (Low / Expected / High vs. Today and 50%)

| Area | Today | 50% Mark | Low | Expected | High | Expected % of Today | Meets 50%? |
|---|---:|---:|---:|---:|---:|---:|---|
| Go production | 67,264 | 33,632 | 35,400 | **43,200** | 51,600 | **64.2%** | No (+9,568L) |
| Go tests | 58,901 | 29,450 | 26,800 | **32,400** | 39,100 | **55.0%** | No (+2,950L) |
| Rust production | 101,596 | 50,798 | 51,900 | **65,800** | 80,500 | **64.8%** | No (+15,002L) |
| Rust tests | 106,062 | 53,031 | 49,500 | **59,200** | 70,800 | **55.8%** | No (+6,169L) |
| Console production (`ui/`) | 47,865 | 23,933 | 25,200 | **30,400** | 36,100 | **63.5%** | No (+6,467L) |
| Console tests (`ui/`) | 16,851 | 8,426 | 8,100 | **10,400** | 12,900 | **61.7%** | No (+1,974L) |
| Test harnesses (`tests/`, excl. `e2e/` 1,801) | 48,638 | 24,319 | 24,800 | **31,500** | 39,200 | **64.8%** | No (+7,181L) |
| Docs & website (`docs/` + `website/`) | 13,650 | 6,825 | 6,900 | **8,600** | 10,800 | **63.0%** | No (+1,775L) |

## 2. Per-Module Derivation (Measured Ratio vs. Not Known)

### 2.1 Go Production (67,264 today)

| Module Group | Today | Basis | Low | Expected | High |
|---|---:|---|---:|---:|---:|
| Job/Session/Agent handlers + `internal/kubeadp` (non-fake) | 8,277 | **Measured** (`go_handlers_proxy.go`: 40.3%–48.1%) | 3,333 | 3,660 | 3,983 |
| Other handlers (`cronjob`, `project`, `team`, `template`, `config`, `a2a*`, `roles`) | 9,673 | not known (mixed CRUD + RBAC + A2A) | 5,200 | 6,600 | 8,100 |
| `internal/server` (`server.go`, `authz.go`, `oidc`, `middleware`, `types`) | 2,807 | not known | 1,600 | 2,000 | 2,400 |
| `api/v1alpha1` | 5,977 | not known (CRD structs; drop `spec.orchestrator` only) | 5,200 | 5,600 | 5,850 |
| `internal/controller` (all reconcilers + builders) | 25,648 | not known (drop ConfigMap fallback ~900L) | 13,500 | 17,600 | 22,100 |
| `internal/kubeadp/fake/worker.go` | 1,231 | not known (test fake, shrinks w/ client) | 500 | 700 | 950 |
| `cmd/kubeadp`, `internal/{a2a,tracker,stresscheck,logging,teams,features,names}`, `charts/`, `deploy/local-dev/`, `hack/`, root | 13,651 | not known | 6,067 | 7,040 | 8,217 |
| **Total Go Prod** | **67,264** | | **35,400** | **43,200** | **51,600** |

### 2.2 Rust Production (101,596 today)

| Module Group | Today | Basis | Low | Expected | High |
|---|---:|---|---:|---:|---:|
| Engines core (6 files: `mod`, `capability`, `emulate`, 3 engines) | 9,549 | **Measured** (`rust_engines.rs`: 27.7%–34.0%) | 2,644 | 2,940 | 3,244 |
| Engine sub-modules (`serve.rs`, `stream_json`, `revert`, `setup`, etc.) | 3,939 | not known (real transport protocols) | 2,900 | 3,400 | 3,900 |
| `orchestrate/entry.rs` + `worker/entry.rs` + 5 shims + `orchestrate/lib.rs` | 1,457 | **Decided removal** (standalone subcommands dropped) | 0 | 150 | 250 |
| `cli/kubeadp_cli.rs` + `cli/*` | 3,733 | not known (route-table generated, minus TTY/auth) | 900 | 1,300 | 1,800 |
| `sandbox/` (`gvisor`, `kata`, `runc`, `policy`, `seccomp`, `relay`) | 7,163 | not known (OCI builder shared; policy/seccomp fixed) | 4,200 | 5,100 | 6,100 |
| `core/` (`job`, `runner`, `git`, `reposync`, `commands`, `a2a`, `quota`, `hindsight`, `auth`, `config`) | 48,801 | not known | 25,000 | 32,000 | 39,500 |
| `server/`, `state/`, `orchestrate/` (excl. `entry.rs`), `worker/` (excl. `entry.rs`), `mcp_a2a/`, `bin/`, `daemon`, `logging`, `docker/` | 26,954 | not known | 16,256 | 20,910 | 25,706 |
| **Total Rust Prod** | **101,596** | | **51,900** | **65,800** | **80,500** |

### 2.3 Console Production (`ui/` 47,865 today)

| Module Group | Today | Basis | Low | Expected | High |
|---|---:|---|---:|---:|---:|
| `AgentDetailPage` + `AgentForm` + 5 exclusive widgets | 3,462 | **Measured** (`ui_agent_kind.tsx`: 62.0%, incl. 1-time `ResourceKindView`) | 1,968 | 2,148 | 2,350 |
| Other pages & forms (`pages/`, `forms/`, `*Form.tsx`) | 13,500 | Same-kind ratio (**62.0%**) where widgets exist; list/create/edit lower | 5,200 | 6,800 | 8,400 |
| `ui/src/api/client.ts` | 2,976 | not known (generated DTOs + `buildListQuery`) | 1,100 | 1,500 | 1,900 |
| Remaining `ui/src/components/`, `utils/`, `hooks/`, `lib/`, `contexts/`, `auth.ts` | 27,927 | not known | 16,932 | 19,952 | 23,450 |
| **Total Console Prod** | **47,865** | | **25,200** | **30,400** | **36,100** |

### 2.4 Tests (Measured Proofs vs. Not Known)

| Test Group | Today | Basis | Low | Expected | High |
|---|---:|---|---:|---:|---:|
| Go `job_actions_test.go` | 1,135 | **Measured** (`test_proof_go.md`: 41%–49%) | 470 | 515 | 560 |
| Other Go tests | 57,766 | not known (same-kind handler tests ~45–55%; controller tests vary) | 26,330 | 31,885 | 38,540 |
| Rust `engine/emulate.rs` inline tests | 1,323 | **Measured** (`test_proof_rust.md`: 48%–57%) | 640 | 700 | 760 |
| Other Rust tests (inline + `tests/` incl. 11,880L bash) | 104,739 | not known | 48,860 | 58,500 | 70,040 |
| Console tests (`ui/`) | 16,851 | not known | 8,100 | 10,400 | 12,900 |
| Test harnesses (`tests/`, excl. `e2e/` 1,801) | 48,638 | not known (CI suite is `tests/ui`) | 24,800 | 31,500 | 39,200 |

## 3. Why Expected Totals Exceed 50% (and What Could Be Given Up)

| Area | Gap Above 50% (Expected) | Contracts / Features Causing It | What User Would Have to Give Up to Reach 50% |
|---|---:|---|---|
| **Go prod** | +9,568L | 9 CRD schemas (`api/v1alpha1` 5.6k), RBAC/SAR + OIDC + `roles_handler` + `access` + `quota_gate` + `a2a` relay/policy | Drop built-in K8s Role editor (`roles_handler`), flatten CRD surface (fewer settings), or remove `tracker-bridge`. |
| **Rust prod** | +15,002L | 3 real engine protocols (`claude` `stream-json`, `opencode serve`, `antigravity` DB), 3 sandboxes (`runc`, `gVisor`, `Kata`) + seccomp/relay, durable A2A inbox/policy/MCP, `reposync`, 18 SQLite migrations | Drop 1–2 engines or `opencode serve` bridge, drop one sandbox backend, or move A2A/Hindsight out of the agent binary. |
| **Console prod** | +6,467L | Every Kubernetes setting stays editable in UI; rich custom widgets (`AgentWorkerTabs`, `QuotaPanel`, `LogScreen`, `AgentMessagingPage`, `VolumesSection`) | Hide advanced pod/quota/auth fields behind raw YAML only instead of dedicated form controls. |
| **Go/Rust/UI tests** | +2.9k / +6.2k / +2.0k | Zero dropped cases requirement; complex failure/race/security edge cases still need explicit setup | Drop duplicate coverage across unit vs system tiers (requires policy change). |
| **Test harnesses** | +7,181L | 675 stress cases + 104 journeys + `tests/ui` fixture suite + engine mocks | Retire duplicated `tests/stress` bash cases once journeys prove them 1:1. |
| **Docs & website** | +1,775L | 60 pages of reference, upgrade guides, security, and use cases | Remove historical upgrade guides (`2026.12.1`) and collapse use-cases into features. |
