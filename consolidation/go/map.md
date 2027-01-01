# Consolidation Map — Go Area

Base commit: `a220c3d211533eed55eeb2a7e43768ad1ed9b5e9` (branch `job/int-98`).
Scope: `api/`, `cmd/`, `internal/`, `hack/`, `go.mod`, `Makefile`, `deploy/`, `charts/` (460 tracked files; `vendor/` excluded: 5,469 files / 1,654,340 lines).
Totals (`consolidation/go/lines.txt`): **67,264** production, **58,901** test, **55,152** generated (181,317 total).

---

## 1. Module Map

### 1.1 `api/v1alpha1/` (25 files: 5,977 prod, 699 test, 4,702 generated)

| Module | Prod | Test | Purpose | Callers | Owned Concept | State Read/Written |
|---|---:|---:|---|---|---|---|
| `agent_types.go` | 1,338 | — | `Agent`, `AgentSpec`, `AgentStatus`, proxy, persistence, standby, updatePolicy, quota/compaction refs, podSpec | All controllers, server handlers, `internal/features`, `internal/teams` | Agent CRD schema | CRD struct only |
| `job_types.go` | 1,062 | — | `Job`, `JobSpec`, `JobStatus`, `ActionRequest`, `StallPolicy`, `WorkerJobStatus` | Job controller, handlers, tracker, `internal/kubeadp` | Job CRD schema & action vocabulary | CRD struct only |
| `agenttemplate_types.go` | 300 | — | `AgentTemplate` CRD types & mutually exclusive `sessions`/`orchestrator` CEL | `agent_controller`, `template_*`, template handler | AgentTemplate CRD schema | CRD struct only |
| `agentsession_types.go` | 290 | — | `AgentSession` CRD types (displayName, model, sandbox, acceptTerms, share, access, hindsight) | `agentsession_*`, handlers | AgentSession CRD schema | CRD struct only |
| `cronjob_types.go` | 250 | — | `CronJob` CRD types (`schedule`, `concurrencyPolicy`, `maxRetainedJobs`, `jobTemplate`) | `cronjob_controller`, `cronjob_handler` | CronJob CRD schema | CRD struct only |
| `config_types.go` | 220 | — | Cluster-scoped `KubeadpConfig` singleton types (`systemImage`, `workerDefaults`, `jobDefaults`, `agentDefaults`, `a2a`, retention) | `config_resolver`, `config_handler`, `template_merge` | Cluster config CRD schema | CRD struct only |
| `project_types.go` | 260 | — | `Project` CRD types (repos, contexts, skills, mcpServers, plugins, credentials, grants, instructions, hindsight, externalSecrets) | `project_controller`, `job_project`, `server/handlers` | Project CRD schema | CRD struct only |
| `team_types.go` | 120 | — | `Team` CRD types (displayName, description, `a2a.enabled`) | `team_controller`, `internal/teams`, `team_handler` | Team CRD schema | CRD struct only |
| `a2apolicy_types.go` | 280 | — | `A2APolicy` CRD types (rules, selectors, actions, CEL `when`, TTL) | `internal/a2a`, `a2apolicy_controller`, handlers | A2APolicy CRD schema | CRD struct only |
| `access_types.go` | 180 | — | Per-run `spec.access` Kubernetes RBAC grants and status types | `internal/controller/access.go`, `access_token.go`, handlers | Run K8s access grant schema | CRD struct only |
| `agent_hosts.go` | 130 | — | `EffectiveHosts()`, `HostsJobs()`, `HostsSessions()`, `SessionsConfig()` (with deprecated `spec.orchestrator` fallback) | `agent_controller`, `agent_hosts`, `features`, handlers | Hosted roles (`jobs`/`sessions`) | Pure helpers on `Agent`/`AgentTemplate` |
| `worker_types.go` | 350 | — | `WorkerConfig` (`gcMaxAgeDays`, `stallMinutes`/`stallPolicy`, `proxy`, `hindsight`, `a2a`, etc.) & mirrored `WorkerInfo` status | `worker_config`, `worker_sync`, `agent_types` | Worker daemon config & status mirror | CRD struct only |
| `orchestrator_types.go` | 140 | — | `OrchestratorConfig` (`a2a`, `preview`, `instructions`, `supervisor`) & `OrchestratorStatus` | `agent_types`, `orchestrator`, `agent_hosts` | Session hosting config schema | CRD struct only |
| `context_types.go`, `skill_types.go`, `quota_types.go`, `compaction_types.go`, `run_settings_types.go`, `run_credential_types.go`, `register.go`, `doc.go` | ~1,057 | 699 | Shared sub-types for contexts, skills, start-rate & provider quota, compaction, run settings, run credentials, GVK registration | Controllers, handlers, `internal/kubeadp` | Shared CRD value types | CRD registration & validation tests |
| `zz_generated.deepcopy.go` | 0 | 0 | Generated DeepCopy methods (**4,702 generated lines**) | All K8s API callers | Scheme serialization | Generated via `hack/update-deepcopy.sh` |

### 1.2 `cmd/kubeadp/` (21 files: 2,086 prod, 697 test)

Unified binary `ghcr.io/cjblackout/kubeadp` using `github.com/spf13/cobra`.

| Module | Purpose | Callers | Owned Concept | State Read/Written |
|---|---|---|---|---|
| `main.go`, `constants.go` | Cobra root command, version subcommand, shared defaults | Binary entrypoint | CLI dispatch & version | Process args |
| `controller.go`, `apiserver_wait.go`, `webhook_certs.go` | Controller manager startup, webhook TLS certs (`cert-controller`), leader election, flags (`--a2a-operator-url`, `--server-ca-secret`, etc.), reconciler wiring | Controller Deployment | Controller runtime wiring | Env, flags, K8s API |
| `server.go` | REST server startup, OIDC/auth config, TLS, `internal/server.New` | Server Deployment | Server process lifecycle | Env, flags, TLS files |
| `tracker_bridge.go` | `tracker-bridge` subcommand: starts `internal/tracker` webhook server + watch controller on manager | Tracker Deployment | Tracker bridge lifecycle | Config YAML, secret files, K8s API |
| `context_init.go`, `url_fetch.go`, `plugin_init.go` | Init container helpers (mount contexts, fetch URL contexts with CA bundle, install npm plugins) | Agent pod init containers | Init-time workspace prep | Pod volumes, HTTP, ConfigMaps |
| `predelete.go`, `preflight.go` | Helm pre-delete hook and preflight checks | Helm hooks | Install/uninstall lifecycle | K8s API |
| `logging.go`, `init_logging.go` | zap/logr setup and structured logging init | All subcommands | Logging bootstrap | Flags, env |

### 1.3 `internal/controller/` (157 files: 25,648 prod, 34,798 test)

| Module (file / group) | Prod | Purpose | Owned Concept | State Read/Written |
|---|---:|---|---|---|
| `job_controller.go` | 2,376 | Main `JobReconciler`: gates (suspend, ready, capacity, start-rate quota, provider quota), timeout/stop, cleanup, finalizer `kubeadp.io/worker-job` | Job reconciliation loop | R/W `Job`, R `Agent`/`Project`/`KubeadpConfig`, Events, Metrics |
| `job_sync.go` | 1,239 | Mirrors worker job state/events/hindsight into `Job.status.worker`, handles retry/completion/loss convergence | Worker↔Job state sync | R/W `Job.status`, worker HTTP API |
| `job_state.go` | 626 | Pure `decideJobState` function driving non-terminal Job transitions + stall detection | Job state machine | Pure (input → decision) |
| `job_direct_submit.go` | 570 | Submits Jobs directly to worker HTTP API with Job UID idempotency key & start options | Job submission payload | R `Job`/`Agent`/`Project`, POST worker `/api/v1/jobs` |
| `job_actions.go` | 646 | Executes append-only `spec.actionRequests` (retry, kill, interrupt, pause, resume, message, compact, fork, revert, unrevert, commit, discard, review, clean) | Job action execution | R/W `Job.spec`/`status.actions`, worker HTTP API |
| `job_lifecycle.go`, `job_reopen.go`, `job_scheduling.go` | ~600 | Job deletion/finalizer cleanup, reopen completed jobs on retry, scheduling/FIFO queue helpers | Job lifecycle helpers | R/W `Job`, worker HTTP |
| `job_project.go`, `job_contexts.go`, `url_context.go`, `context_processor.go`, `skill_processor.go` | ~900 | Resolves `spec.project`/repository, validates/mounts contexts & URLs & skills | Job project & context resolution | R `Project`/`ConfigMap`/`Secret` |
| `agent_controller.go` | 2,272 | Main `AgentReconciler`: finalizer `kubeadp.io/agent`, Deployment/Service/PVC/Secret/SA lifecycle, suspend/standby, update-pending hold, legacy team secret cleanup | Agent reconciliation loop | R/W `Agent`, Deployments, Services, PVCs, Secrets, ConfigMaps, SAs |
| `server_builder.go` | 1,497 | Builds Agent Deployment, container env/mounts, probes, CA bundles, git credentials, sandbox env allow-list | Agent pod spec generation | Pure builders from `Agent`/`Template`/`Project` |
| `pod_builder.go` | 1,164 | Shared pod/container builders, `DefaultOperatorImage`, init containers, volumes | Container & image constants | Pure builders |
| `worker_sync.go` | 876 | Polls worker `/api/v1/info` and mirrors into `Agent.status.worker`; sets `WorkerReachable`, `WorkerSyncStale`, `InstructionsLoaded`, `SandboxReady`, `EngineSetupRequired` | Worker status & reachability truth | R/W `Agent.status`, GET worker `/api/v1/info` |
| `worker_config.go` | 718 | Renders daemon TOML/JSON config (`gcMaxAgeDays`, stall, proxy, hindsight, compaction, `engine_terms`, a2a) | Worker daemon config rendering | R `Agent`/`Template`/`KubeadpConfig`, W ConfigMap |
| `orchestrator.go`, `orchestrator_reconcile.go` | ~1,000 | Orchestrator ConfigMap (`/etc/agent-orchestrate/config.json`), instructions ConfigMap, preview Service | Legacy/ConfigMap session hosting | R/W ConfigMaps, Services |
| `agentsession_controller.go`, `agentsession_apply.go` | ~700 | `AgentSessionReconciler`: live `PUT/DELETE /api/v1/sessions/{name}` when daemon advertises `sessions.apply`, ConfigMap fallback otherwise | Session reconciliation | R/W `AgentSession`, worker sessions API |
| `agent_hosts.go`, `agent_conditions.go`, `agent_state.go`, `agent_server_pod.go`, `agent_init_failure.go`, `agent_oom.go` | ~900 | Effective `hosts` enforcement (`HostsChangeBlocked`), condition helpers, server pod diagnostics (init failure, OOM) | Agent runtime state & conditions | R Pod, R/W `Agent.status` |
| `quota_gate.go` | 1,072 | Start-rate quota + provider quota v2 gate (`off`/`audit`/`warn`/`strict`), pacing, staleness, override | Quota admission | R/W `Job`/`Agent.status`, Metrics |
| `quota_webhook.go` | ~250 | Validating admission webhook for quota-override annotation / quota fields | Quota admission webhook | AdmissionReview |
| `access.go`, `access_token.go` | 1,614 | Per-run `spec.access` Role/RoleBinding reconciliation & short-lived projected API token push/renew/revoke | Run K8s access & token delivery | R/W RoleBindings, TokenRequest, worker `access-token` API |
| `run_creds.go`, `run_resolver.go` | ~1,100 | Per-run credential Secret resolution, hashing, boot-id tracking & push to worker | Run credential delivery | R Secrets, worker `credentials` API |
| `template_merge.go`, `template_rules.go` | ~900 | Merges `Agent > AgentTemplate > KubeadpConfig.agentDefaults > built-in`; checks engine/role/scope (`TemplateValid`) | Template inheritance & validation | Pure + R `AgentTemplate`/`KubeadpConfig` |
| `cronjob_controller.go` | 597 | `CronJobReconciler`: cron schedule (`robfig/cron/v3`), concurrencyPolicy, `maxRetainedJobs`, manual trigger annotation | CronJob scheduling | R/W `CronJob`, creates `Job` |
| `project_controller.go`, `project_external.go` | ~500 | `ProjectReconciler`: validates Project (`Valid`), collects `projectContexts`/`projectSkills`, ExternalSecret refs | Project validation | R/W `Project.status` |
| `team_controller.go`, `team_status.go` | ~300 | `TeamReconciler`: member list, readiness, `A2AReady`, deletion finalizer while members exist | Team status | R/W `Team.status`, R `Agent` |
| `a2apolicy_controller.go`, `a2a_sa.go`, `a2a_oidc_mirror.go`, `auditor.go` | ~500 | Reconciles `A2APolicy`, creates per-run mesh ServiceAccounts, mirrors OIDC/bundle, runs A2A audit pump | A2A mesh operator glue | R/W `A2APolicy`, SAs, ConfigMaps |
| `repo_sync.go`, `git_host_auth.go` | ~500 | Renders `repo-sync.toml` sidecar config + per-host Git HTTPS credentials (`KUBEADP_GIT_CREDENTIALS`) | Git sync & credentials | R Secrets, W ConfigMap |
| `config_resolver.go`, `stall_policy.go`, `hindsight.go`, `share.go`, `heartbeat.go`, `mount_visibility.go`, `error_class.go`, `resilience.go`, `object_event_recorder.go`, `metrics.go` | ~1,600 | Cross-cutting helpers: cluster config resolution, stall policy precedence, Hindsight bank resolution, share token Secret, connection heartbeat, mount visibility check, error classification, `recoverReconcile`/`updateStatusWithFallback`, Prometheus metrics | Cross-cutting controller policies | R `KubeadpConfig`, R/W status, Metrics, Events |

### 1.4 `internal/server/` (106 files: 17,950 prod, 17,683 test)

| Module (file / group) | Prod | Purpose | Owned Concept | State Read/Written |
|---|---:|---|---|---|
| `server.go` | 1,057 | Chi router setup, middleware chain (auth, CSRF, rate limit, TLS, security headers, logging), route registration, SPA static serving | HTTP server & route wiring | Config, K8s client |
| `authz.go` | 350 | `RouteAuthzTable` (default-deny RBAC rules) & `SubjectAccessReview` middleware | REST authorization policy | K8s SAR API |
| `realip.go` | ~100 | Trusted proxy real-IP extraction | Client IP resolution | HTTP headers |
| `middleware/auth.go` | ~250 | K8s TokenReview & OIDC session cookie / bearer authentication middleware | Caller authentication | K8s TokenReview, OIDC |
| `oidc/oidc.go`, `flow.go`, `util.go` | ~1,100 | External OIDC verifier, auth-code login flow, cookie session, refresh & rate limiting | OIDC identity | JWKS, HTTP cookies |
| `types/types.go` | 1,202 | REST request/response DTOs for every resource & action | Server REST wire types | Pure types |
| `handlers/job_handler.go` | 1,183 | Job CRUD, name derivation, access update, stop, logs, quota-override | Job REST API | K8s API (impersonated), worker |
| `handlers/job_actions.go` | 995 | Job action POSTs (retry, kill, commit, discard, clean, review, message, interrupt, pause, resume, fork, revert, unrevert, compact) + inspections (export, diff, files, cat, job-log, report, events, todo, permissions) | Job actions & inspection proxy | `Job.spec.actionRequests`, worker HTTP |
| `handlers/job_session_handler.go` | ~200 | Job session & session messages read endpoints | Job session reads | Worker HTTP |
| `handlers/agent_handler.go` | 695 | Agent CRUD, suspend/resume, update-now, pod logs | Agent REST API | K8s API, Pod logs |
| `handlers/agent_worker.go` | 777 | Proxies worker info/capabilities/models/quota/projects/jobs/auth/gc/init/repair | Worker proxy REST API | Worker HTTP (`internal/kubeadp`) |
| `handlers/agent_terminal_handler.go`, `agentsession_terminal_handler.go`, `share_handler.go`, `agentsession_share_handler.go` | ~900 | WebSocket terminal bridges (agent/session) & unauthenticated `/s/{token}` share terminal | Terminal WebSocket & share links | K8s Secrets, WS proxy |
| `handlers/agentsession_handler.go` | 724 | AgentSession CRUD, name preview, start/stop/restart/log/message, access update | AgentSession REST API | K8s API, worker sessions API |
| `handlers/cronjob_handler.go` | 580 | CronJob CRUD, suspend/resume, trigger, history | CronJob REST API | K8s API |
| `handlers/agenttemplate_handler.go`, `config_handler.go`, `team_handler.go`, `projects.go`, `a2apolicies.go`, `a2a_policy_handler.go`, `access_handler.go`, `storageclasses_handler.go`, `references_handler.go`, `features_handler.go`, `info_handler.go`, `system_logs_handler.go` | ~3,500 | Resource CRUD handlers, schema/reference lookups, system log streaming, info/features | Supporting REST APIs | K8s API, Pod logs |
| `handlers/roles_handler.go` | 1,114 | Native K8s `Role`/`ClusterRole` CRUD & `available` toggle | RBAC role management REST API | K8s RBAC API |
| `handlers/a2a_directory_handler.go`, `a2a_audit_handler.go`, `a2a_messages_handler.go`, `a2a_read_handler.go`, `a2a_canmessage_handler.go`, `a2a_auth.go`, `a2a_mesh_auth.go` | ~2,400 | A2A mesh control-plane routes (directory SSE, message relay, worktree read relay, audit ingest/read, can-message probe) | A2A REST API & mesh auth | TokenReview, A2APolicy, worker HTTP, audit store |
| `handlers/common.go`, `spec_write.go`, `naming.go`, `filter.go` | ~1,200 | JSON/error helpers, impersonated client helper, strict `POST`/`PUT`/`PATCH` spec writes (`json-patch/v5`), DNS name derivation, list filtering | Shared handler utilities | K8s client, HTTP |

### 1.5 Other `internal/` packages

| Package | Files | Prod | Test | Purpose | Owned Concept |
|---|---:|---:|---:|---|---|
| `internal/kubeadp` | 30 | 4,020 | 1,819 | Typed Go client of `kubeadp-agent` daemon HTTP API (`jobs.go` 1,011, `system.go`, `sessions.go`, `sessions_apply.go`, `auth.go`, `runs.go`, `quota.go`, `access_token.go`, `run_creds.go`, `hindsight.go`, `capabilities.go`, `raw.go`, `coverage.go`) + `fake/worker.go` (1,231) | Agent daemon HTTP client contract |
| `internal/a2a` | 15 | 1,953 | 950 | `policy.go` (824), `policy_validate.go`, `bundle.go`, `store.go`, `lineage.go`, `names.go`, `oidc_mirror.go`, `metrics.go`, `constants.go` | A2A policy evaluation, bundle & audit |
| `internal/tracker` | 7 | 1,428 | 697 | `bridge.go`, `config.go`, `html.go` (`golang.org/x/net/html`), `reconciler.go`, `tracker.go`, `vikunja.go` | Task-tracker bridge (Vikunja) |
| `internal/stresscheck` | 7 | 1,320 | 432 | `crds.go` (567), `conditions.go`, `routes.go`, `funcs.go`, `skips.go`, `stresscheck.go` | Static completeness checks against CRDs/routes/conditions |
| `internal/logging` | 7 | 1,078 | 840 | `logging.go`, `http.go`, `klog.go`, `cap.go`, `rate.go` | Structured logging, redaction, rate-limiting |
| `internal/teams` | 4 | 367 | 234 | `teams.go`, `validity.go` | Team membership & validity |
| `internal/features` | 2 | 92 | 52 | `features.go` | Scope-level feature flags computation |
| `internal/names` | 1 | 33 | 0 | `names.go` | Bounded 63-char DNS1123 name + SHA-256 suffix |

### 1.6 `charts/`, `deploy/`, `hack/`, root

| Area | Files | Prod | Gen | Purpose |
|---|---:|---:|---:|---|
| `charts/kubeadp/` | 45 | 3,552 | 25,225 | Helm chart (`Chart.yaml`, `values.yaml`, `values.schema.json`, `README.md`, templates for controller/server/tracker/rbac/hooks/kubeadpconfig, 9 CRDs) |
| `deploy/crds/` | 9 | 0 | 25,225 | Exact duplicate copy of all 9 CRD YAMLs from `charts/kubeadp/crds/` |
| `deploy/local-dev/` | 15 | 699 | 0 | Local Kind dev manifests, Dockerfiles (`agent-dind`, `agent-vscode`), otel example |
| `hack/` | 7 | 352 | 0 | Codegen/deepcopy scripts, `boilerplate.txt`, `opencode-stream-reader.sh` |
| `Makefile` + `go.mod` | 2 | 709 | 0 | Build/test/lint/update/e2e/local-dev targets and Go module definition |

---

## 2. Concepts With Every Definition/Decision Location

Concepts shared across Go, Rust (`src/kubeadp-agent`) and Console/REST (`ui/`) use the canonical names below.

| Concept | Locations Defining or Deciding It (Go area) | Multi-owner? |
|---|---|---|
| **job state** (`Pending`/`Queued`/`Running`/`Completed`/`Failed` + worker status) | `api/v1alpha1/job_types.go` (enum), `internal/controller/job_state.go` (`decideJobState`), `internal/controller/job_sync.go` (mirrors worker), `internal/controller/job_controller.go` (applies phase/conditions), `internal/server/handlers/agent_handler.go:549-551` (active-job check omits `Queued`!), `internal/features/features.go:82-87` (phase checks) | **YES** (6 places; `agent_handler` disagrees with comment on `Queued`) |
| **start options of a job** | `api/v1alpha1/job_types.go` (`JobSpec`), `internal/controller/job_direct_submit.go` (maps spec→worker payload), `internal/kubeadp/jobs.go` (HTTP client request struct), `internal/server/types/types.go` (`CreateJobRequest`), `internal/server/handlers/job_handler.go` (parses & validates) | **YES** (5 places) |
| **engine capability / name** (`opencode`, `antigravity`, `claude-code`) | `api/v1alpha1/agent_types.go` (CRD enum), `api/v1alpha1/agenttemplate_types.go`, `internal/controller/template_rules.go`, `internal/controller/worker_sync.go` (mirrors capabilities), `internal/kubeadp/capabilities.go` | **YES** (mirrors Rust registry) |
| **hosted roles** (`jobs`/`sessions`, deprecated `orchestrator`) | `api/v1alpha1/agent_hosts.go` (`EffectiveHosts`, `SessionsConfig`), `internal/controller/agent_hosts.go` (`HostsJobs`, `HostsSessions`, `daemonCommand`), `internal/controller/orchestrator.go` (`IsOrchestrator`), `internal/features/features.go` | **YES** (3 packages; `HostsJobs`/`HostsSessions` duplicated across `api/` and `controller/`) |
| **A2A mesh authentication** | `internal/server/handlers/a2a_auth.go` (`resolveMeshAgent`), `internal/server/handlers/a2a_mesh_auth.go` (`authenticate`), `internal/server/handlers/a2a_audit_handler.go:606,629` (`meshAuthenticate`, `tokenReviewUser`), `internal/server/handlers/a2a_directory_handler.go:220,247` (`meshAuthenticate`, `tokenReviewUser`), `internal/server/middleware/auth.go` (user auth) | **YES** (4 handler files duplicate auth helpers) |
| **A2A audit recording** | `internal/server/handlers/a2a_audit_handler.go` (ingest/read), `internal/server/handlers/a2a_messages_handler.go:359` (`recordAudit`), `internal/server/handlers/a2a_read_handler.go:256` (`recordAudit`), `internal/a2a/store.go` | **YES** (`recordAudit` duplicated in messages + read) |
| **project contexts / repo names** | `internal/controller/project_controller.go:207` (`projectContexts` — skips `ContextTypeSkill`), `internal/server/handlers/common.go:538` (`projectContexts` — keeps `ContextTypeSkill`), `internal/controller/job_project.go:121` (`projectRepoNames`), `internal/server/handlers/common.go:89` (`projectRepoNames`) | **YES** (2 semantic variants of `projectContexts`!) |
| **run secret delivery** (bootId + hash/expiry annotation + condition) | `internal/controller/access_token.go:123-175`, `internal/controller/run_creds.go:501-535` | **YES** (parallel implementations) |
| **cluster system config** | `internal/controller/config_resolver.go` (`resolveSystemConfig`), `internal/controller/agent_controller.go:1895` (`getSystemConfig`), `internal/controller/job_controller.go:1945` (`getSystemConfig`), `internal/controller/template_merge.go` (`agentDefaults`) | **YES** (thin wrapper duplicated) |
| **CRD schemas** | `api/v1alpha1/*_types.go`, `charts/kubeadp/crds/*.yaml`, `deploy/crds/*.yaml` | **YES** (two identical YAML trees: 25,225 lines each) |
| **REST routes & RBAC** | `internal/server/server.go` (registration), `internal/server/authz.go` (`RouteAuthzTable`), `charts/kubeadp/templates/server/clusterrole.yaml`, `charts/kubeadp/templates/rbac/*.yaml` | **YES** (route defined in `server.go`, rule in `authz.go`, RBAC in chart) |
| **DNS-safe naming** | `internal/names/names.go` (`Bounded`), `internal/server/handlers/naming.go`, `internal/a2a/names.go`, `internal/tracker/bridge.go` | **YES** (multiple naming helpers) |
| **suspend/resume state** | `internal/server/handlers/agent_handler.go:522` (`setSuspendState`), `internal/server/handlers/cronjob_handler.go:410` (`setSuspendState`), `internal/controller/agent_controller.go`, `internal/controller/cronjob_controller.go` | **YES** (2 handlers) |
| **worker HTTP API contract** | `internal/kubeadp/*.go`, `internal/kubeadp/coverage.go`, `internal/kubeadp/fake/worker.go` (1,231 lines), `internal/server/handlers/agent_worker.go` (777 lines), `internal/server/handlers/job_actions.go` (995 lines) | **YES** (cross-area with Rust `src/kubeadp-agent`) |
