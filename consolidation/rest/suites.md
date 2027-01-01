# Test Suites & Harnesses Map — `rest` Area

Covers `tests/stress`, `tests/system`, `tests/ui`, and `e2e` (base commit `a220c3d21153`).

## 1. Suite Overview

| Suite | Language | Files (non-PNG) | Cases | Role / Where Run |
|---|---|---:|---:|---|
| `tests/stress/` | Bash + Python mocks | 69 | 675 `case_*` functions | Live cluster stress suite (`run.sh`) |
| `tests/system/` | Python + Playwright JS | 99 | 104 journeys + 28 UI specs | 2nd-gen system suite (journeys + stub/real UI; NOT in `dashboard-suite.yml`) |
| `tests/ui/` | Playwright JS | 50 (+132 PNG baselines) | 8 specs + 10 sections | **CI-gated** fixture suite in `.github/workflows/dashboard-suite.yml` (all 4 projects, no PNG diff) |
| `e2e/` | Go (Ginkgo) | 5 | 20 `It()` specs | Kind-based Go operator E2E suite |

## 2. Cross-Harness Comparison (What the Four Harnesses Do Alike)

| Concern | `tests/stress/` | `tests/system/` | `tests/ui/` | `e2e/` |
|---|---|---|---|---|
| **Setup** | `run.sh` creates `$STRESS_NS`, deploys `manifests/01-mock-llm.yaml` (58 lines) & `memory-mock.yaml` (58 lines) | `runner/framework.py:266` (`ensure_dir`), `runner/gitea.py:219,270` (`ensure_gitea`, `ensure_git_secret`), `ui/run.sh`, `ui/run-real.sh` | `serve-fixtures.js` (73 lines) serves `ui/dist` on port 2746 in CI (`dashboard-suite.yml:71-80`) | `e2e/suite_test.go` (382 lines) + `kind-config.yaml` (11 lines) |
| **Waiting / Polling** | `lib/` `poll_until` (tested in `test-harness.sh:3`) | `lib/wait.py:11,37` (`poll_until`, `wait_worker_ready`), `runner/truth.py:321` (`wait_agent_ready`), `runner/fake_product.py:606` (`wait_recorded_action`) | `src/harness.js:156` (`waitForClientURL`), `src/lib/waits.js:30,42` (`waitForBodyReady`, `waitForText`), `src/lib/shot.js:39` | Ginkgo `Eventually(...)` in `e2e/*_test.go` |
| **Clean-up** | `run.sh:133` (`cleanup()`), duplicated in `test-harness.sh:273` (`cleanup()`) | `lib/cleanup.py` (31 lines), `runner/truth.py:382,835` (`teardown`, `cleanup_case_leftovers`), `ui/run.sh:77`, `ui/run-real.sh:34` | Playwright fixture teardown | Ginkgo `AfterEach`/`AfterSuite` in `e2e/suite_test.go` |
| **Reporting** | `lib/report.sh:2,15` (`record_result`, JSON/JUnit/summary) | `ui/playwright.config.js:25` (`list` + `json`), `runner/matrix_check.py` (353 lines) | `playwright test --reporter=html,dot` (`dashboard-suite.yml:82`) | Ginkgo standard reporter |
| **Mocks / Fakes** | `mock-hindsight/mock.py` (175), `mock-llm/mock.py` (87), `mock-oidc/` (77) | `runner/fake_product.py` (2,347!), `fake_j7.py` (221), `fake_j8.py` (349), `fake_j9.py` (191), `fake_j10.py` (158), `stub.py` (336), `ui_fixture.py` (481), `mocks/{opencode,claude-code,antigravity,common.py,scenarios.py}` (1,668) | `src/fixtures.js` (1,046), `serve-fixtures.js` (73) | None (real Kind cluster) |

## 3. `tests/system/runner/` & `tests/system/lib/` Inventory

| File | Lines |
|---|---:|
| `tests/system/runner/fake_product.py` | 2347 |
| `tests/system/runner/truth.py` | 1037 |
| `tests/system/runner/crd_validate.py` | 492 |
| `tests/system/runner/ui_fixture.py` | 481 |
| `tests/system/runner/lint.py` | 480 |
| `tests/system/runner/matrix_check.py` | 353 |
| `tests/system/runner/fake_j8.py` | 349 |
| `tests/system/runner/stub.py` | 336 |
| `tests/system/runner/run.py` | 322 |
| `tests/system/runner/gitea.py` | 282 |
| `tests/system/runner/framework.py` | 271 |
| `tests/system/runner/fake_j7.py` | 221 |
| `tests/system/runner/fake_j9.py` | 191 |
| `tests/system/runner/rest.py` | 164 |
| `tests/system/runner/fake_j10.py` | 158 |
| `tests/system/lib/wait.py` | 65 |
| `tests/system/runner/stub_j7.py` | 56 |
| `tests/system/runner/stub_j8.py` | 43 |
| `tests/system/lib/cleanup.py` | 31 |
| `tests/system/runner/stub_j10.py` | 25 |
| `tests/system/lib/__init__.py` | 6 |

## 4. `tests/stress/cases/` Summary (675 cases across 47 files)

| File | Cases | Sample behaviours proved |
|---|---:|---|
| `tests/stress/cases/01-crds-generated.sh` | 170 | `case_crds_011_a2apolicy_enum_rules_actions` (CRD A2APolicy enum field spec.rules[].actions[]: all values valid, bogus value rejected); `case_crds_012_a2apolicy_enum_rules_effect` (CRD A2APolicy enum field spec.rules[].effect: all values valid, bogus value rejected); `case_crds_013_a2apolicy_enum_rules_from_principalkind` (CRD A2APolicy enum field spec.rules[].from.principalKind: all values valid, bogus value rejected); … (+167 more) |
| `tests/stress/cases/01-crds.sh` | 13 | `case_crds_01_valid_minimal_all_kinds` (Create minimal valid objects for all namespaced CRDs and read KubeadpConfig singleton); `case_crds_02_defaults_applied` (Verify CRD defaults from charts/kubeadp/crds/*.yaml are applied on Agent and CronJob); `case_crds_03_immutability` (Verify spec.hosts accepts mutable updates between jobs and sessions); … (+10 more) |
| `tests/stress/cases/02-agents.sh` | 19 | `case_agents_01_worker_create_ready` (Create a live worker agent backed by mock-llm and verify Ready + status.worker.features); `case_agents_02_suspend_resume` (Suspend and resume worker agent); `case_agents_03_orchestrator_status` (Create orchestrator Agent and verify real deploymentReady/repoSyncReady/services/pvcs status); … (+16 more) |
| `tests/stress/cases/03-jobs.sh` | 30 | `case_jobs_01_simple_completed` (Run a simple Job to Completed/done via mock LLM using RUN: to create a file); `case_jobs_02_rest_endpoints` (Verify Job REST endpoints (diff, files, cat, logs, events, todo, export)); `case_jobs_03_actions_and_annotations`; … (+27 more) |
| `tests/stress/cases/04-cronjobs.sh` | 7 | `case_cronjobs_01_manual_trigger` (Manual trigger of CronJob creates a Job with expected name prefix and label); `case_cronjobs_02_suspend_resume` (A suspended CronJob creates no Job (trigger is refused), resume allows it again); `case_cronjobs_03_concurrency_allow` (concurrencyPolicy Allow: a trigger while a Job runs still creates another Job); … (+4 more) |
| `tests/stress/cases/05-projects-teams.sh` | 9 | `case_projects_01_project_crud` (Project CR CRUD: create, read, update and delete); `case_projects_05_project_rest_api` (Project REST API CRUD (/namespaces/{ns}/projects)); `case_projects_02_team_peergroup_secret` (Verify the per-Agent token Secret exists (each Agent has its own) and team listing); … (+6 more) |
| `tests/stress/cases/06-sessions-a2a.sh` | 13 | `case_sessions_01_orchestrator_lifecycle` (Create AgentSession on orchestrator and verify live apply + delete); `case_sessions_02_wrong_role_rejected` (AgentSession targeting a worker Agent is rejected with 422); `case_sessions_03_unauth_rejected` (Verify daemon auth rejects unauthenticated requests (401)); … (+10 more) |
| `tests/stress/cases/07-quota.sh` | 6 | `case_quota_01_cached_read_no_fresh` (exist, a snapshot time and well-formed snapshot windows); `case_quota_02_refresh_endpoint` (Refresh quota endpoint responds and enforces rate limit); `case_quota_03_provider_warn_strict` (off or read an older quota (QuotaDenied condition, phase Failed).); … (+3 more) |
| `tests/stress/cases/08-rest-authz-generated.sh` | 148 | `case_rest_011_get_api_v1_namespaces` (REST GET /api/v1/namespaces: no token=401, no-perm=403, admin GET not 401/403); `case_rest_012_get_api_v1_jobs` (REST GET /api/v1/jobs: no token=401, no-perm=403, admin GET not 401/403); `case_rest_013_get_api_v1_namespaces_namespace_jobs` (REST GET /api/v1/namespaces/{namespace}/jobs/: no token=401, no-perm=403, admin GET not 401/403); … (+145 more) |
| `tests/stress/cases/08-rest-authz.sh` | 2 | `case_rest_02_hardening_and_headers` (Verify path traversal, unknown routes (default-deny), and security headers); `case_rest_03_trusted_proxy_spoofing` (Verify X-Forwarded-For from untrusted peer is ignored) |
| `tests/stress/cases/09-cli-generated.sh` | 12 | `case_cli_011_get_agents` (CLI kubeadp-cli get agents -n $STRESS_NS); `case_cli_012_get_agents_wide` (CLI kubeadp-cli get agents -n $STRESS_NS -o wide); `case_cli_013_get_agents_json` (CLI kubeadp-cli get agents -n $STRESS_NS -o json); … (+9 more) |
| `tests/stress/cases/09-cli.sh` | 6 | `case_cli_01_table` (Table-driven kubeadp-cli CLI checks (get agents/jobs/cronjobs/teams/sessions)); `case_cli_02_session_apply_delete` (Verify kubeadp-cli session apply/delete create and remove an AgentSession via the server); `case_cli_03_help_wording` (kubeadp-cli help wording: no legacy 'agent-run' API name, no 'agy' shorthand, and 'antigravity' only as an --engine value example, across th); … (+3 more) |
| `tests/stress/cases/10-security.sh` | 27 | `case_security_01_sandbox_env_denylist` (Verify Job sandbox environment does not expose KUBEADP_API_TOKEN or KUBEADP_GIT_*); `case_security_02_pod_security_and_rbac` (Verify agent pod has no projected serviceaccount token volume); `case_security_03_run_access_granted` (grantable roles for an admin caller.); … (+24 more) |
| `tests/stress/cases/11-resilience.sh` | 3 | `case_resilience_01_mock_llm_outage_recovery` (Scale mock-llm to 0 and back to 1 and verify worker recovers); `case_resilience_02_lost_job_is_found` (A Job given up as lost although its worker job runs follows that job again.); `case_resilience_03_worker_pod_kill_recovery` (Killing the worker pod brings a replacement up and the Agent reports ready again.) |
| `tests/stress/cases/12-parity-generated.sh` | 75 | `case_parity_011_opencode_delete_api_v1_auth_credentials_provi` (Parity opencode DELETE /api/v1/auth/credentials/{provider} returns success or 501 unsupported); `case_parity_012_opencode_delete_api_v1_jobs_job_id_access_tok` (Parity opencode DELETE /api/v1/jobs/{job_id}/access-token returns success or 501 unsupported); `case_parity_013_opencode_delete_api_v1_jobs_job_id_clean` (Parity opencode DELETE /api/v1/jobs/{job_id}/clean returns success or 501 unsupported); … (+72 more) |
| `tests/stress/cases/12-parity.sh` | 1 | `case_parity_01_opencode_endpoints` (Every worker endpoint for opencode returns success or 501 {"code":"unsupported"}, never shelling out to antigravity) |
| `tests/stress/cases/13-observability.sh` | 2 | `case_observability_01_helm_lint_template` (Verify helm lint and helm template with server.auth on/off offline); `case_observability_02_operator_version` (Operator reports a calendar release version (YYYY.M.N), PR build (pr-<n>-<sha8>), or "dev" on local builds) |
| `tests/stress/cases/14-teams.sh` | 3 | `case_teams_01_create_team_cr` (Create Team CR in stress namespace); `case_teams_02_agent_requires_teamref` (Agent without spec.teamRef is rejected by CRD validation); `case_teams_03_delete_blocked_with_members` (Team delete blocked while members exist) |
| `tests/stress/cases/15-features.sh` | 4 | `case_features_01_get_features` (GET /api/v1/features returns expected feature flags for current config); `case_features_02_worker_capabilities` (GET /api/v1/features?agent=stress-worker returns worker-specific capabilities); `case_features_03_team_scope` (Effective features: Team scope reflects the Team CR (a2a toggled off)); … (+1 more) |
| `tests/stress/cases/16-logs-by-plane.sh` | 7 | `case_logs_01_data_plane_only` (The job log of plane=data holds transcript entries only.); `case_logs_02_control_plane_only` (The removed agent control-plane log endpoint returns 404.); `case_logs_03_plane_all_and_sse` (plane=all contains both planes and SSE follow=1 streams both); … (+4 more) |
| `tests/stress/cases/17-directory.sh` | 4 | `case_directory_01_lists_peers` (with URL/kind/role/state entries; a viewer (agents get/list) may read it); `case_directory_02_lists_sessions_and_jobs` (session/job directly)); `case_directory_03_authz` (the viewer (agents list) role is what the chart/example roles grant for the route); … (+1 more) |
| `tests/stress/cases/18-engine-native.sh` | 8 | `case_engine_native_01_models_list` (Engine-native models list returns JSON array); `case_engine_native_02_remote_control_route_removed` (route answers 404 now); `case_engine_native_03_auth_status` (Engine-native auth status returns authenticated boolean); … (+5 more) |
| `tests/stress/cases/19-hindsight-bank.sh` | 8 | `case_hindsight_01_bank_resolution` (updates the worker's project-banks ConfigMap without restarting the Agent pod.); `case_hindsight_11_mock_retain_once` (status.hindsightMemory.lastSuccessfulSave of the Job is populated.); `case_hindsight_12_mock_retry_replaces` (A retry replaces the same document_id and leaves one document with the new result.); … (+5 more) |
| `tests/stress/cases/20-auth.sh` | 2 | `case_auth_01_bearer_and_oidc` (Verify ServiceAccount bearer token and OIDC ID-token bearer authentication); `case_auth_02_oidc_config_reports_availability` (show an outage instead of redirecting to a provider that will not answer.) |
| `tests/stress/cases/22-audit.sh` | 4 | `case_audit_01_ingest_is_mesh_only` (and anonymous callers are refused.); `case_audit_02_mesh_token_without_agent_pod_rejected` ((TokenReview extras), so a bare --audience token has no principal.); `case_audit_03_query_rbac` (no-permission callers are refused.); … (+1 more) |
| `tests/stress/cases/23-a2a-policies.sh` | 6 | `case_a2apolicies_01_crud` (Create, list, get, update, and delete an A2APolicy via REST API); `case_a2apolicies_02_printer_columns_valid` (evaluate (kubectl renders such a column empty for every policy)); `case_a2apolicies_03_can_message` (The server answers "Can A message B?" with the rules that decide real messages); … (+3 more) |
| `tests/stress/cases/25-rest-routes-coverage.sh` | 5 | `case_rest_cov_01_schemas` (GET /api/v1/schemas/{kind} (cluster-scoped agents:list)); `case_rest_cov_03_access_endpoints` (Access endpoints: GET /access/roles, GET /access/discovery, and removed /serviceaccounts); `case_rest_cov_04_project_repo_branches` (unknown repository.); … (+2 more) |
| `tests/stress/cases/26-product-surfaces.sh` | 12 | `case_surfaces_01_helm_values_switches` (Helm chart values.yaml switches: render on/off and assert rendered resources); `case_surfaces_02_cli_subcommands` (CLI subcommands: happy path + failing input asserting exit codes and output); `case_surfaces_03_a2a_policy_matrix` (A2APolicy: apply Allow and Deny policies covering all 7 actions and verify REST readback); … (+9 more) |
| `tests/stress/cases/27-engine-home.sh` | 4 | `case_engine_home_opencode_startup` (antigravity home is absent.); `case_engine_home_antigravity_startup` (opencode home is absent.); `case_engine_home_claude_code_startup` (opencode home exists.); … (+1 more) |
| `tests/stress/cases/28-compaction.sh` | 1 | `case_compaction_live_values_and_retry_annotation` (retry is processed.) |
| `tests/stress/cases/28-operator-stability.sh` | 1 | `case_operator_stability_01_no_restarts` (The controller and the server must not have ended by themselves since the run started) |
| `tests/stress/cases/29-a2a-messages.sh` | 2 | `case_messages_01_mesh_only` (refused; a kubeadp-mesh token without an Agent pod has no sender principal.); `case_messages_02_mesh_without_agent_pod_rejected` (to, so a bare --audience token has no principal.) |
| `tests/stress/cases/29-tracker-bridge.sh` | 1 | `case_tracker_01_bridge_roundtrip` (and an in-namespace fake Vikunja server (python:3.12-slim, same image as mock-llm).) |
| `tests/stress/cases/30-a2a-read.sh` | 6 | `case_read_01_mesh_only` (The read route is mesh-only — anonymous and any user token are refused.); `case_read_02_mesh_without_agent_pod_rejected` (principal and is forbidden.); `case_read_03_job_reads_its_own_worktree` (missing path is refused as path_not_found.); … (+3 more) |
| `tests/stress/cases/31-display-name.sh` | 10 | `case_displayname_01_session_derived_name` (name "<display-label>-<agent>"; the response carries the display name.); `case_displayname_02_two_agents_same_display` (names; a third session on the same agent with the same display name conflicts.); `case_displayname_03_long_name_bounded` (A long display name derives a name within the 63-char limit.); … (+7 more) |
| `tests/stress/cases/32-roles.sh` | 2 | `case_roles_01_release_and_revoke` (without rights gets 403, and deleting the role removes its grant objects.); `case_roles_02_clusterrole_and_preservation` ((nonResourceURLs) survive a save, and that system ClusterRoles are read-only.) |
| `tests/stress/cases/33-a2a-sessions.sh` | 9 | `case_a2asess_01_opencode_to_opencode` (Same-engine A2A session pair: OpenCode to OpenCode (red if relay, framing, or task lookup breaks).); `case_a2asess_02_claude_to_claude` (Same-engine A2A session pair: Claude Code to Claude Code (red if hook drain, framing, or dedup breaks).); `case_a2asess_03_antigravity_to_antigravity` (Same-engine A2A session pair: Antigravity to Antigravity (red if Antigravity hook drain or framing breaks).); … (+6 more) |
| `tests/stress/cases/33-agent-liveness.sh` | 1 | `case_liveness_01_three_busy_jobs_no_restart` (job processes run at a lower CPU priority (nice 10) than the daemon.) |
| `tests/stress/cases/33-error-logging.sh` | 8 | `case_errorlogging_01_invalid_cron_schedule` (gave-up, hint) and the same reason on the CronJob condition.); `case_errorlogging_02_worker_down_logs_cause` (target and the retry consequence, and the Agent condition shows it too.); `case_errorlogging_03_quota_unreachable_is_degraded` (runs, and the agent status keeps the read error.); … (+5 more) |
| `tests/stress/cases/34-memory-resilience.sh` | 3 | `case_memres_01_session_turn_saved_once_after_outage` (Red if failed session turns are dropped or retried without deduplication.); `case_memres_03_interrupted_turn_retained_once_on_session_delete` (more than once.); `case_memres_02_project_bank_change_no_pod_restart` (Session status.hindsightBank ignores the Project bank.) |
| `tests/stress/cases/35-oidc-outage.sh` | 1 | `case_oidc_01_outage_recovery_and_no_log_flood` (recover after the provider returns, or emits >60 log lines/minute on outage.) |
| `tests/stress/cases/36-team-disabled-live.sh` | 1 | `case_teamoff_01_live_refusal_names_team_and_restores_without_restart` (Red if team-disabled rule is omitted, does not name the team, or triggers a pod restart.) |
| `tests/stress/cases/37-server-tls.sh` | 3 | `case_tls_01_chart_renders_tls_wiring` (Red if any TLS template branch regresses to HTTP or drops the CA wiring.); `case_tls_02_clients_reach_tls_and_wrong_ca_refused` (Red if TLS is broken, KUBEADP_SERVER_CA_FILE is ignored, or bad CA is accepted.); `case_tls_03_renewed_cert_used_without_restart` (Red if the server loads tls.crt/tls.key only at startup instead of reloading.) |
| `tests/stress/cases/38-suspended-agent-session.sh` | 1 | `case_suspend_01_session_not_running_on_suspended_agent` (Red if AgentSessionReconciler leaves status.phase=Running while Agent is suspended.) |
| `tests/stress/cases/39-agent-hosts.sh` | 7 | `case_hosts_01_both_blocks_and_refusals` (isolation, and legacy KUBEADP_ROLE upgrade migration).); `case_hosts_02_three_jobs_two_sessions_all_engines` (all five are simultaneously running as CRs and in the daemon HTTP API).); `case_hosts_03_pod_restart_continues_both` (reports "continued job after restart" for that jobId, and job finishes Completed.); … (+4 more) |
| `tests/stress/cases/40-run-creds.sh` | 8 | `case_run_creds_01_isolation` (Project A sees ALPHA_API_KEY and /etc/kubeadp-run/alpha-token; Project B sees neither.); `case_run_creds_02_missing_secret_waits_then_starts` (Missing Secret holds Job with Credentials=False/SecretNotFound; creating Secret releases it.); `case_run_creds_03_retry_with_credentials` (Retrying a completed Job delivers credentials inline (no 409 PUT).); … (+5 more) |

## 5. `tests/system/journeys/` Cases (104 cases)

| File | Line | ID | Behaviour proved |
|---|---:|---|---|
| `tests/system/journeys/j10_access.py` | 359 | `J10-01` | viewer: job read allowed, job create denied, no change |
| `tests/system/journeys/j10_access.py` | 363 | `J10-02` | operator: job create allowed, agent create denied, no change |
| `tests/system/journeys/j10_access.py` | 367 | `J10-03` | viewer read-only on jobs/agents; admin can create both |
| `tests/system/journeys/j10_access.py` | 371 | `J10-04` | admin enables a share link (config readable + active) |
| `tests/system/journeys/j10_access.py` | 375 | `J10-05` | share link: allowed IP 200, disallowed IP 403 |
| `tests/system/journeys/j10_access.py` | 379 | `J10-06` | share link: expiry lapses the token |
| `tests/system/journeys/j10_access.py` | 383 | `J10-07` | share link: unknown token rejected |
| `tests/system/journeys/j10_access.py` | 386 | `J10-08` | admin deletes a share link (disabled + token void) |
| `tests/system/journeys/j11_health.py` | 191 | `J11-01` | smallest CPU limit round-trips to the Agent CRD |
| `tests/system/journeys/j11_health.py` | 196 | `J11-02` | concurrent jobs on a CPU-limited agent share one bootId |
| `tests/system/journeys/j11_health.py` | 201 | `J11-03` | job-status API is correct and within a latency bound under load |
| `tests/system/journeys/j11_health.py` | 206 | `J11-04` | /health and /ready answer ok without auth |
| `tests/system/journeys/j11_health.py` | 211 | `J11-05` | Agent.spec.engine accepts declared set and refuses unknown |
| `tests/system/journeys/j12_auth.py` | 166 | `J12-01` | bearer token accepted and invalid/expired/wrong-aud rejected |
| `tests/system/journeys/j12_auth.py` | 173 | `J12-02` | unauthenticated requests return 401 on every protected route family |
| `tests/system/journeys/j12_auth.py` | 180 | `J12-03` | per-role RBAC enforced through bearer tokens |
| `tests/system/journeys/j13_teams.py` | 124 | `J13-01` | Team CR CRUD, auto-assignment, members, and health |
| `tests/system/journeys/j13_teams.py` | 131 | `J13-02` | Team A2APolicy trust surface |
| `tests/system/journeys/j13_teams.py` | 138 | `J13-03` | A2A operator directory with agent-token auth and scoping |
| `tests/system/journeys/j14_persistence_logs.py` | 83 | `J14-01` | Job state survives a restart of the agent |
| `tests/system/journeys/j14_persistence_logs.py` | 90 | `J14-02` | Agent pods and their logs |
| `tests/system/journeys/j14_persistence_logs.py` | 97 | `J14-03` | kubeadp-cli is the only CLI |
| `tests/system/journeys/j15_hindsight_usage.py` | 67 | `J15-01` | A project turns the memory of its sessions off |
| `tests/system/journeys/j15_hindsight_usage.py` | 74 | `J15-02` | Token usage per engine |
| `tests/system/journeys/j1_job_files.py` | 380 | `J1-01` | job status (CRD + worker) |
| `tests/system/journeys/j1_job_files.py` | 383 | `J1-02` | result text + usage |
| `tests/system/journeys/j1_job_files.py` | 386 | `J1-03` | log contains engine-native result line |
| `tests/system/journeys/j1_job_files.py` | 389 | `J1-04` | events stream ends done + result |
| `tests/system/journeys/j1_job_files.py` | 392 | `J1-05` | files list + pod fs truth |
| `tests/system/journeys/j1_job_files.py` | 395 | `J1-06` | cat content == pod cat |
| `tests/system/journeys/j1_job_files.py` | 398 | `J1-07` | diff shows scripted additions |
| `tests/system/journeys/j1_job_files.py` | 401 | `J1-08` | diff stat per file |
| `tests/system/journeys/j1_job_files.py` | 404 | `J1-09` | export tar.gz == scripted files |
| `tests/system/journeys/j1_job_files.py` | 407 | `J1-10` | commit recorded + diff stays base-relative |
| `tests/system/journeys/j1_job_files.py` | 411 | `J1-11` | discard removes only the requested file |
| `tests/system/journeys/j1_job_files.py` | 414 | `J1-12` | review recorded in CRD |
| `tests/system/journeys/j2_actions.py` | 406 | `J2-01` | todo list (bare list + todos file) |
| `tests/system/journeys/j2_actions.py` | 409 | `J2-02` | message to a running job |
| `tests/system/journeys/j2_actions.py` | 412 | `J2-03` | compact recorded on worker + CRD |
| `tests/system/journeys/j2_actions.py` | 415 | `J2-04` | fork creates a child Job CR |
| `tests/system/journeys/j2_actions.py` | 418 | `J2-05` | revert a finished run (unrevert no-op) |
| `tests/system/journeys/j2_actions.py` | 421 | `J2-06` | interrupt a running job |
| `tests/system/journeys/j2_actions.py` | 424 | `J2-07` | pause then resume a running job |
| `tests/system/journeys/j2_actions.py` | 427 | `J2-08` | stop a running job (idempotent 400 after) |
| `tests/system/journeys/j2_actions.py` | 430 | `J2-09` | kill a job |
| `tests/system/journeys/j2_actions.py` | 433 | `J2-10` | retry with a new prompt |
| `tests/system/journeys/j2_actions.py` | 436 | `J2-11` | session mirrors worker status |
| `tests/system/journeys/j2_actions.py` | 439 | `J2-12` | session messages are the plain transcript |
| `tests/system/journeys/j3_projects.py` | 248 | `J3-01` | project without repositories |
| `tests/system/journeys/j3_projects.py` | 251 | `J3-02` | project with several repos |
| `tests/system/journeys/j3_projects.py` | 254 | `J3-03` | explicit repository (Job.spec.repository) |
| `tests/system/journeys/j3_projects.py` | 257 | `J3-04` | private repo with credentials |
| `tests/system/journeys/j3_projects.py` | 260 | `J3-05` | repo update picked up |
| `tests/system/journeys/j4_capacity.py` | 281 | `J4-01` | queueing order (FIFO) |
| `tests/system/journeys/j4_capacity.py` | 284 | `J4-02` | retry while full is held |
| `tests/system/journeys/j4_capacity.py` | 287 | `J4-03` | cancel a queued retry |
| `tests/system/journeys/j4_capacity.py` | 290 | `J4-04` | timeout stops a long-running job |
| `tests/system/journeys/j4_capacity.py` | 293 | `J4-05` | queued retry waits without expiring (KA-117) |
| `tests/system/journeys/j5_failures.py` | 317 | `J5-01` | model error classifies failed (not quota) |
| `tests/system/journeys/j5_failures.py` | 321 | `J5-02` | quota error classifies quota-exhausted |
| `tests/system/journeys/j5_failures.py` | 325 | `J5-03` | stall retried then aborted |
| `tests/system/journeys/j5_failures.py` | 329 | `J5-04` | worker restart keeps the job (persistent) |
| `tests/system/journeys/j5_failures.py` | 333 | `J5-05` | worker restart without persistence stanza identical |
| `tests/system/journeys/j5_failures.py` | 337 | `J5-06` | controller restart loses no state |
| `tests/system/journeys/j5_failures.py` | 341 | `J5-07` | lost job is marked lost, not stuck Running |
| `tests/system/journeys/j6_defects.py` | 504 | `J6-01` | model list non-empty on a fresh worker |
| `tests/system/journeys/j6_defects.py` | 508 | `J6-02` | session runs the Agent's engine |
| `tests/system/journeys/j6_defects.py` | 511 | `J6-03` | login start returns a link (every engine) |
| `tests/system/journeys/j6_defects.py` | 516 | `J6-04` | empty default workspace not listed as a project |
| `tests/system/journeys/j6_defects.py` | 520 | `J6-05` | job files scoped to the job's worktree |
| `tests/system/journeys/j6_defects.py` | 523 | `J6-06` | reported storage matches df in the pod |
| `tests/system/journeys/j6_defects.py` | 526 | `J6-07` | empty job checklist reports [] |
| `tests/system/journeys/j6_defects.py` | 530 | `J6-08` | quota refresh returns data |
| `tests/system/journeys/j6_defects.py` | 533 | `J6-09` | queued retry does not expire while busy |
| `tests/system/journeys/j6_defects.py` | 537 | `J6-10` | no job left Running after a worker restart |
| `tests/system/journeys/j6_defects.py` | 541 | `J6-11` | worker remote-control daemon routes removed |
| `tests/system/journeys/j6_defects.py` | 547 | `J6-12` | incomplete Job CR is rejected |
| `tests/system/journeys/j6_defects.py` | 551 | `J6-13` | global instructions visible on the Agent |
| `tests/system/journeys/j6_defects.py` | 555 | `J6-14` | mounts reported on the worker |
| `tests/system/journeys/j6_defects.py` | 559 | `J6-15` | job without a project succeeds on a fresh workspace |
| `tests/system/journeys/j7_sessions.py` | 363 | `J7-01` | create on an orchestrator agent |
| `tests/system/journeys/j7_sessions.py` | 366 | `J7-02` | deny create on a worker agent |
| `tests/system/journeys/j7_sessions.py` | 369 | `J7-03` | read back + deterministic ids |
| `tests/system/journeys/j7_sessions.py` | 372 | `J7-04` | message accepted, empty message rejected |
| `tests/system/journeys/j7_sessions.py` | 375 | `J7-05` | lifecycle start/stop/restart |
| `tests/system/journeys/j7_sessions.py` | 378 | `J7-06` | duplicate create is rejected |
| `tests/system/journeys/j7_sessions.py` | 381 | `J7-07` | log tail |
| `tests/system/journeys/j7_sessions.py` | 384 | `J7-08` | delete |
| `tests/system/journeys/j7_sessions.py` | 387 | `J7-09` | suspended flag |
| `tests/system/journeys/j8_cronjobs.py` | 356 | `J8-01` | create a valid cron schedule |
| `tests/system/journeys/j8_cronjobs.py` | 360 | `J8-02` | reject invalid schedule/policy/missing ref |
| `tests/system/journeys/j8_cronjobs.py` | 364 | `J8-03` | two manual triggers create two child Jobs |
| `tests/system/journeys/j8_cronjobs.py` | 369 | `J8-04` | a Forbid trigger is skipped (409, no second child) |
| `tests/system/journeys/j8_cronjobs.py` | 375 | `J8-05` | a Replace trigger stops the running child |
| `tests/system/journeys/j8_cronjobs.py` | 380 | `J8-06` | maxRetainedJobs: trigger at the limit is skipped |
| `tests/system/journeys/j8_cronjobs.py` | 385 | `J8-07` | suspend stops scheduling, resume restores it |
| `tests/system/journeys/j8_cronjobs.py` | 390 | `J8-08` | history lists the child Jobs newest first |
| `tests/system/journeys/j8_cronjobs.py` | 394 | `J8-09` | delete removes the CronJob and its child Jobs |
| `tests/system/journeys/j9_quota.py` | 194 | `J9-01` | usage reported = model-reported tokens |
| `tests/system/journeys/j9_quota.py` | 197 | `J9-02` | strict budget deny with reported usage |
| `tests/system/journeys/j9_quota.py` | 200 | `J9-03` | strict admits under budget |
| `tests/system/journeys/j9_quota.py` | 203 | `J9-04` | warn holds then quota-override releases |
| `tests/system/journeys/j9_quota.py` | 206 | `J9-05` | audit runs and stamps would-deny reasons |
| `tests/system/journeys/j9_quota.py` | 209 | `J9-06` | worker /quota ledger math + decision |

## 6. `tests/system/ui/` Specs (28 `test()` cases)

| File | Line | Test ID / Title |
|---|---:|---|
| `tests/system/ui/specs/hindsight-bank.spec.js` | 5 | job create form accepts Hindsight bank override |
| `tests/system/ui/tests/00-restore.spec.js` | 21 | restores the J1 fixture before this project runs |
| `tests/system/ui/tests/01-j1-create.spec.js` | 16 | creates a job, shows it in the list, and deletes it again |
| `tests/system/ui/tests/02-j1-overview.spec.js` | 15 | header, grid, description, agent, worker panel and conditions match API + CR |
| `tests/system/ui/tests/03-j1-diff-files-todo.spec.js` | 15 | diff tab renders the exact diff and stat summary |
| `tests/system/ui/tests/03-j1-diff-files-todo.spec.js` | 38 | files tab lists the worktree and cat matches API, fixture and pod fs |
| `tests/system/ui/tests/03-j1-diff-files-todo.spec.js` | 87 | todo tab renders exactly the API/fixture checklist |
| `tests/system/ui/tests/04-j1-logs-yaml.spec.js` | 13 | logs tab shows the full authoritative log body in order |
| `tests/system/ui/tests/04-j1-logs-yaml.spec.js` | 58 | yaml tab renders the job document matching the CR |
| `tests/system/ui/tests/05-j1-actions.spec.js` | 20 | export, review, commit, discard, retry, kill each have verified effect |
| `tests/system/ui/tests/06-j2-message.spec.js` | 17 | message is recorded with the typed prompt (API + CR + panel agree) |
| `tests/system/ui/tests/07-j3-projects.spec.js` | 16 | project cards and the worker projects endpoint match the fixture |
| `tests/system/ui/tests/08-j4-capacity-queue.spec.js` | 17 | dashboard stat cards match job phases and the agent quota matches the fixture |
| `tests/system/ui/tests/09-d3-models.spec.js` | 21 | model list on the Models tab matches the fixture and the worker API |
| `tests/system/ui/tests/10-d4-session-engine.spec.js` | 26 | session rows and the agentsessions endpoint run the agent engine |
| `tests/system/ui/tests/11-d5-login-link.spec.js` | 25 | starting the login flow yields a link and instructions for the user |
| `tests/system/ui/tests/12-d6-terminal-clip.spec.js` | 24 | the terminal error panel keeps its actions on screen (desktop and phone) |
| `tests/system/ui/tests/13-d7-workspace-project.spec.js` | 22 | no project card (and no REST project) is the default workspace |
| `tests/system/ui/tests/14-d8-files-scope.spec.js` | 27 | no listed file belongs to another project (dashboard and REST) |
| `tests/system/ui/tests/15-d9-storage-dash.spec.js` | 25 | the Storage Free cell shows the worker disk figure (dashboard and REST) |
| `tests/system/ui/tests/16-da-checklist.spec.js` | 15 | a job that kept no list shows an empty checklist on API and Todo tab |
| `tests/system/ui/tests/17-db-quota-refresh.spec.js` | 14 | refreshing the provider quota keeps the five_hour usage on API and Quota tab |
| `tests/system/ui/tests/18-dc-agent-conditions.spec.js` | 19 | missing global instructions and invisible mounts show as False conditions on API and overview |
| `tests/system/ui/tests/19-dd-sessions-redirect.spec.js` | 19 | redirecting /sessions/<ns>/<name> lands on the agent page and keeps the target session expanded |
| `tests/system/ui/tests/20-de-session-collapse.spec.js` | 20 | expanding a second session closes the first so only the new one shows a terminal |
| `tests/system/ui/tests/21-auth.spec.js` | 9 | login screen offers configured sign-in methods and bearer token reaches dashboard |
| `tests/system/ui/tests/22-auth-oidc.spec.js` | 13 | OIDC browser login, identity, admin pages, CSRF header, reload persistence, and logout |
| `tests/system/ui/tests/22-auth-oidc.spec.js` | 93 | OIDC wrong password shows provider error without dashboard session |

## 7. `tests/ui/` Sections & Specs

Key files: `tests/ui/src/fixtures.js` (1,046 lines), `tests/ui/src/harness.js`, `tests/ui/src/sections/01–10`, `tests/ui/src/specs/` (`23-agent-messaging.spec.js`, etc.).

| File | Line | Test / Section |
|---|---:|---|
| `tests/ui/src/specs/23-agent-messaging.spec.js` | 69 | redirects from the old route and shows the rules table |
| `tests/ui/src/specs/23-agent-messaging.spec.js` | 80 | expands a rule to its definition list |
| `tests/ui/src/specs/23-agent-messaging.spec.js` | 88 | creates a rule from the form and it appears in the table |
| `tests/ui/src/specs/23-agent-messaging.spec.js` | 98 | asks before a custom rule is deleted |
| `tests/ui/src/specs/23-agent-messaging.spec.js` | 106 | opens the test access panel and lists the actions |
| `tests/ui/src/specs/23-agent-messaging.spec.js` | 118 | lists the principals of the directory |
| `tests/ui/src/specs/23-agent-messaging.spec.js` | 124 | shows the audit log and its empty and disabled states |
| `tests/ui/src/specs/23-agent-messaging.spec.js` | 137 | tells a recording that is off from an empty one |

## 8. `e2e/` Go Ginkgo Specs (20 `It()` specs)

| File | Line | Spec |
|---|---:|---|
| `e2e/agenttemplate_test.go` | 22 | should reconcile status with ObservedGeneration and Ready condition |
| `e2e/agenttemplate_test.go` | 68 | should use template values when Agent does not override |
| `e2e/agenttemplate_test.go` | 150 | should use Agent values when Agent specifies its own fields |
| `e2e/agenttemplate_test.go` | 228 | should allow multiple agents to reference the same template |
| `e2e/agenttemplate_test.go` | 295 | should fail job when referenced template does not exist |
| `e2e/agenttemplate_test.go` | 344 | should remove template label when templateRef is removed from Agent |
| `e2e/cronjob_test.go` | 44 | should create CronJob with nextScheduleTime set |
| `e2e/cronjob_test.go` | 82 | should clear nextScheduleTime when suspended and restore when resumed |
| `e2e/server_test.go` | 23 | should create Deployment and Service for Agent |
| `e2e/server_test.go` | 98 | should set ServerReady and ServerHealthy conditions |
| `e2e/server_test.go` | 148 | should create Job Pod that connects to Agent Deployment |
| `e2e/server_test.go` | 222 | should handle multiple Jobs connecting to the same Agent Deployment |
| `e2e/server_test.go` | 314 | should mount credentials as env vars in Agent Deployment |
| `e2e/server_test.go` | 383 | should set OPENCODE_PERMISSION when config has no permission field |
| `e2e/server_test.go` | 426 | should load Text context via context-init container in Deployment |
| `e2e/server_test.go` | 486 | should create a PVC when session persistence is configured |
| `e2e/server_test.go` | 564 | should NOT create a PVC when persistence is not configured |
| `e2e/server_test.go` | 601 | should create a workspace PVC when configured |
| `e2e/server_test.go` | 667 | should scale deployment to 0 when suspended and back to 1 when resumed |
| `e2e/server_test.go` | 751 | should auto-suspend after idle timeout and auto-resume when job created |

## 9. Overlapping Behaviours Across Suites

- **Agent / Job lifecycle & actions:** covered in `tests/stress/cases/02-agents.sh` + `03-jobs.sh`, `tests/system/journeys/j1_job_files.py` + `j2_actions.py`, `tests/system/ui/tests/01–06*.spec.js`, and `e2e/server_test.go`.
- **Projects & Teams:** covered in `tests/stress/cases/05-projects-teams.sh`, `tests/system/journeys/j3_projects.py` + `j13_teams.py`, and `tests/ui/src/sections/07-teams-projects-cronjobs.js`.
- **CronJobs:** covered in `tests/stress/cases/` (cronjob cases), `tests/system/journeys/j8_cronjobs.py`, `tests/ui/src/sections/07-teams-projects-cronjobs.js`, and `e2e/cronjob_test.go`.
- **Auth / OIDC / Login:** covered in `tests/stress/mock-oidc/`, `tests/system/journeys/j12_auth.py`, `tests/system/ui/tests/21-auth.spec.js` + `22-auth-oidc.spec.js`, and `tests/ui/src/sections/01-login.js`.
- **Agent Templates:** covered in `tests/stress/cases/`, `tests/ui/`, and `e2e/agenttemplate_test.go`.
- **Agent Messaging (A2A):** covered in `tests/stress/cases/06-sessions-a2a.sh`, `tests/ui/src/specs/23-agent-messaging.spec.js`, AND duplicated by title in `ui/src/pages/__tests__/AgentMessagingPage.test.tsx` (3 exact title overlaps recorded in `contracts/test-cases.json`).
- **Quota / Capacity / Persistence / Logs / Hindsight:** covered in both `tests/stress/` and `tests/system/journeys/{j4_capacity,j9_quota,j14_persistence_logs,j15_hindsight_usage}.py`.

