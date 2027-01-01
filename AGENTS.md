# Development Guidelines for kubeadp

Concise rules and pointers for AI assistants working on **kubeadp** (Go 1.25, Kubernetes CRDs, controller-runtime, Helm, Rust `kubeadp-agent`).

> **IMPORTANT**: Keep this file under **20,000 bytes** (hard docs check fails above **24,000 bytes** because Antigravity truncates single rule files at 24,000 bytes). Put detailed descriptions in `website/docs/`, `SPEC.md`, or `CONTRIBUTING.md` and link them here.

## Critical Rules (Read First)

- **Always deploy to `kubeadp-system` namespace.**
- **NEVER run `make e2e-test` alone.** Always run `make e2e-teardown && make e2e-setup && make e2e-test`.
- **E2E commands are for local Kind clusters only.** For remote clusters use `docker-buildx` + `kubectl rollout restart`.
- **`e2e-reload` is ONLY for e2e testing** (hardcoded Kind cluster `kubeadp-e2e`). For local dev use `make local-dev-reload` (never manual `docker-build` + `kind load`).
- **Kind images MUST use `:dev` with `imagePullPolicy: Never`** (never `:latest`, which triggers `ErrImagePull`).
- **If CRD schemas changed**, run `make update` and `kubectl apply -f deploy/crds/`.
- **Always use signed conventional commits**: `git commit -s -m "feat: ..."` (`feat:`, `fix:`, `docs:`, `refactor:`, `test:`, `chore:`).
- **New feature checklist**: go through every item in [Making Changes](#new-feature-checklist) and mark needed/not needed before writing code.
- **API changes are incomplete** without updated docs, integration tests, AND E2E tests.
- **Agent image changes are incomplete** without updating `.github/workflows/push.yaml`.
- **Never log sensitive data** (tokens, credentials). Never write secrets into sandbox allow-lists.
- **Condition reasons must match CRD CamelCase** (never write worker statuses like `quota-exhausted` verbatim).
- **Use `KubeadpSecretNameFor(agent)`**, never `KubeadpSecretName(name)` when an `Agent` is at hand.
- **Stop Jobs with `kubectl annotate job.kubeadp.io <name> kubeadp.io/stop=true`** (not `kubectl delete`).
- **Keep reconcile loops idempotent** and use owner references for garbage collection.
- **Never hard-code one engine**: parity tests run against every engine (`opencode`, `claude-code`, `antigravity`) and expect either the engine result or HTTP `501` (`code: unsupported`).
- **Local OpenCode source**: if present, search `../opencode/` before using web search.

## Architecture Invariants

- **No external database**: Kubernetes objects (etcd) are the state; Pods execute runs (no PostgreSQL/Redis).
- **No Batch resource**: use Helm/Kustomize for batch operations; event-driven triggers are delegated to Argo Events.
- **Engine selection**: the engine is set only on `Agent` or `AgentTemplate`, never per `Job` or `AgentSession`.
- **Jobs never use a template**: `AgentTemplate` applies only to `Agent`s.
- **Projects and Teams**: `spec.project` on a `Job` must name an attached `Project`; there is no default team or project (`spec.projects` and `spec.teamRef` are required on `Agent`, and a team is never inherited from a template).
- **repo-sync object store**: only `repo-sync` writes to `.roots/<name>/.git`, and no object is ever deleted there.
- **Upgrade floor**: the oldest supported version for upgrades is `2026.12.1`; compatibility code for older versions is removed.
- **Run token isolation**: a run never receives the Agent's API token, and no route of the Agent accepts a run token.
- **REST authorization**: every REST route needs exactly one rule in `internal/server/authz.go` (`RouteAuthzTable`); routes without a rule are refused (default-deny).
- **Controller invariants**: non-terminal requeues are at most 30 s; status writes go through `updateStatusWithFallback`; conditions go through `sanitizeCondition`.
- **CronJob cleanup**: a `CronJob` never deletes `Job`s (retention cleanup is handled by cluster-scoped `KubeadpConfig`).
- **Open-work specs**: designs and specs for open work go to the issue tracker, not into the repository; repository docs describe what exists.
- **Production suites gate releases**: both `tests/stress/` and `tests/ui/` run after every deployment, and any failing case blocks the release.
- **System tests**: `tests/system/RULES.md` is binding; instructions for a job come from `tests/system/job_prompt.py <group>`, results are merged with `tests/system/accept.sh <ref>` only.
- **Bug-fix order**: a defect found in production first becomes a failing case, then gets fixed.
- **Docs stay in sync**: all relevant documentation is updated in the same change.

## Code Standards

- **Go file header**: `// Copyright Contributors to the kubeadp project`
- **Conventions**: PascalCase exported, camelCase unexported; English comments; godoc on exported types/functions.
- **CRD group/version**: `kubeadp.io/v1alpha1`.
- **Git worktrees**: create under `.worktree/<branch-name>` (gitignored).
- **Releasing**: follow `docs/releasing.md` step-by-step; never skip or improvise steps.

## Commands

### Build, Test, Generate
```bash
make build          # Build controller
make test           # Unit tests
make lint           # Linter
make update         # Regenerate deepcopy and CRDs (deploy/crds/ and charts/kubeadp/crds/)
make update-crds    # Regenerate CRDs only
make verify         # Verify generated code is up to date
make run            # Run controller locally
make fmt            # Format code
```
Three-tier tests: unit (`make test`), integration (`make integration-test`, `//go:build integration`), E2E (`make e2e-test`, Kind).

### Local Kind Development
See `CONTRIBUTING.md` (Local Development Environment). Detect OS first (`uname -s`; on Linux Debian/Ubuntu install `docker-buildx-plugin` separately).
- `make local-dev-setup` / `make local-dev-reload` / `make local-dev-teardown`
- `deploy/local-dev/` contains manifests and examples only (not setup instructions).
- **Known issue (stale Kind image cache)**: if `kind load` skips loading an unchanged `:dev` digest, re-tag with `:dev-$(date +%s)`, `kind load`, and `kubectl set image deployment/kubeadp-controller controller=ghcr.io/cjblackout/kubeadp:dev-$(date +%s) -n kubeadp-system`.

### UI Server & Agent Images
- UI server listens on port **2746** (not 8080): `kubectl port-forward -n kubeadp-system svc/kubeadp-server 2746:2746` (`--set server.enabled=true`).
- Unified operator image (`internal/controller/pod_builder.go` -> `DefaultOperatorImage`): `ghcr.io/cjblackout/kubeadp`. Subcommands: `controller`, `server`, `context-init`, `url-fetch`, `plugin-init`, `pre-delete`, `preflight`, `tracker-bridge`, `version`.
- Agent daemon image: `docker/kubeadp-agent/Dockerfile` (bundles `kubeadp-agent`, `kubeadp-cli`, and CLI engines). Always started as `kubeadp-agent run` with `KUBEADP_HOSTS`.
- Test echo agent: `make agent-build AGENT=echo`.

## Architecture & Docs Pointers

| Topic | Documentation |
|-------|---------------|
| Product & agent specs | `SPEC.md`, `src/kubeadp-agent/SPEC.md` |
| System architecture & CRDs | `website/docs/concepts/architecture.md`, `website/docs/reference/resources/` |
| Projects, Teams, workspace layout | `website/docs/operator-guide/projects-and-teams.md`, `website/docs/concepts/workspace-layout.md` |
| Job lifecycle, timeouts, stop, actions | `website/docs/concepts/job-lifecycle.md`, `website/docs/user-guide/job-actions.md` |
| Agents, roles, hosts, templates, standby | `website/docs/operator-guide/agents.md`, `website/docs/operator-guide/templates-and-defaults.md` |
| Contexts & instructions | `website/docs/user-guide/contexts-and-instructions.md` |
| Engines & models | `website/docs/operator-guide/engines-and-models.md` |
| Security, credentials, RBAC, OIDC, A2A | `website/docs/concepts/security-model.md`, `website/docs/operator-guide/permissions.md` |
| Sessions & share links | `website/docs/user-guide/sessions.md`, `website/docs/user-guide/share-links.md` |
| CronJobs & cleanup | `website/docs/user-guide/cron-jobs.md`, `website/docs/operator-guide/storage-and-cleanup.md` |
| Git sync (repo-sync) | `website/docs/operator-guide/private-repositories.md`, `internal/controller/repo_sync.go` |
| Conditions, labels, metrics, REST API | `website/docs/reference/conditions-and-reasons.md`, `labels-and-annotations.md`, `metrics.md`, `rest-api.md` |
| Docker in Docker (DinD) | `website/docs/recipes/docker-in-docker.md` |
| Agent images & Helm values | `docs/agent-images.md`, `charts/kubeadp/README.md`, `website/docs/reference/helm-values.md` |
| Troubleshooting & releasing | `docs/troubleshooting.md`, `docs/releasing.md`, `CONTRIBUTING.md` |

## Key Directories

- `api/v1alpha1/` — CRD types (`agent_types.go`, `job_types.go`, `cronjob_types.go`, `agentsession_types.go`, `worker_types.go`, `config_types.go`, `agenttemplate_types.go`, `project_types.go`, `team_types.go`, `a2apolicy_types.go`, etc.)
- `cmd/kubeadp/` — Unified operator binary subcommands
- `src/kubeadp-agent/` — Rust workspace (`kubeadp-agent` daemon: `run`, `worker`, `orchestrator`, `repo-sync`; `kubeadp-cli`; `mcp-a2a`)
- `internal/controller/` — Reconcilers (`decideJobState` in `job_state.go`, `syncWorkerJob` / `syncInstructionsCondition` in `worker_sync.go`, `template_merge.go`, `template_rules.go`, `repo_sync.go`, `mount_visibility.go`, `git_host_auth.go`)
- `internal/kubeadp/` — Typed Go client of the worker API and fake worker for tests
- `internal/server/` — REST API (`authz.go` default-deny `RouteAuthzTable`, `handlers/`, `middleware/`, `oidc/`)
- `deploy/crds/` & `charts/kubeadp/` — Generated CRDs and Helm chart
- `tests/stress/` (`run.sh`) & `tests/ui/` (Playwright) — Production suites (safe in `kubeadp-stress`, mock LLM, always clean up, exit 0 only with all passing, no skipped cases without an open issue)

## New Feature Checklist

Mark each item needed/not needed with reason before coding:

1. **API Layer**: `api/v1alpha1/*_types.go`, `register.go`, `make update` (regenerates deepcopy + `deploy/crds/` + `charts/kubeadp/crds/`)
2. **Controller Layer**: `internal/controller/`, `cmd/kubeadp/controller.go`, `pod_builder.go`, `template_merge.go`
3. **Server / API Layer**: `internal/server/server.go`, `internal/server/authz.go` (`RouteAuthzTable`), `handlers/`, `types/types.go`
4. **CLI Layer**: `src/kubeadp-agent/src/cli/` (`kubeadp_cli.rs`, `cli_def.rs`, `client.rs`)
5. **UI Layer**: control for every new/changed spec field (`SPEC.md` §1.1; no new `ui/src/forms/registry/knownGaps.ts`), `pages/`, `App.tsx`, `components/Layout.tsx`, `api/client.ts`
6. **UI Mock Data**: `ui/src/mocks/data.ts`, `ui/src/mocks/handlers.ts`
7. **Tests**: unit (`make test`), integration (`//go:build integration`), E2E (`e2e/`), UI (`ui/src/**/__tests__/`)
8. **Helm Chart (RBAC)**: `charts/kubeadp/templates/rbac/controller-clusterrole.yaml`, `web-user-clusterrole.yaml`, **`server/clusterrole.yaml` (most commonly missed!)**, `values.yaml`
9. **Documentation**: `SPEC.md`, `src/kubeadp-agent/SPEC.md`, `website/docs/`, `python3 hack/gen-docs.py`, `README.md`, `AGENTS.md`, `deploy/local-dev/`
10. **Website checks**: `python3 tests/docs/check-links.py`, `check-examples.py`, `check-facts.py`; add new pages to `website/sidebars.ts`
11. **Production suites**: add cases to BOTH `tests/stress/` (valid, invalid, every engine) and `tests/ui/` (desktop, mobile, light, dark, baselines)
12. **Verification**: `make update && make build && make test && make lint && make verify`

## Modifying Agents

- Update files in `agents/<agent-name>/`, **`.github/workflows/push.yaml`** (path filter + build job), and `agents/README.md`.
- Verify with `make agent-build AGENT=<name>`.

## Troubleshooting Quick Ref

1. CRDs not updating: `make update-crds`
2. Deepcopy errors: `make update`
3. Lint failures: `make lint`
4. E2E failures: check Kind cluster storage class
5. Details: `docs/troubleshooting.md`

---
**Release**: `2026.12.2` | **API**: `v1alpha1` | **License**: MIT
