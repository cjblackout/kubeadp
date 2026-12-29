# Development Guidelines for kubeadp

This document provides guidelines for AI assistants working on the kubeadp project.

## Project Overview

> **Disclaimer**: This project uses [OpenCode](https://opencode.ai) as its primary AI coding tool. kubeadp is not built by or affiliated with the OpenCode team.

kubeadp brings Agentic AI capabilities into the Kubernetes ecosystem. By leveraging Kubernetes, it enables AI agents to be deployed as services, run in isolated virtual environments, and integrate with enterprise management and governance frameworks.

> **IMPORTANT FOR AI ASSISTANTS**: The OpenCode project source code is located at `../opencode/` (sibling directory to kubeadp). Always prioritize searching the local OpenCode codebase first before using web search.

**Key Technologies:** Go 1.25, Kubernetes CRDs, Controller Runtime (kubebuilder), Helm

**Architecture Philosophy:**
- No external dependencies (no PostgreSQL, Redis) — Kubernetes-native (etcd for state, Pods for execution)
- Simple API: Job (WHAT to do) + Agent (HOW to execute)
- Use Helm/Kustomize for batch operations (multiple Jobs)
- Event-driven triggers delegated to [Argo Events](https://argoproj.github.io/argo-events/)

**Unified Binary:** Single container image (`ghcr.io/cjblackout/kubeadp`) with subcommands: `controller`, `server`, `context-init`, `url-fetch`, `plugin-init`, `pre-delete`, `preflight`, `tracker-bridge`, `version`. Image constant: `internal/controller/pod_builder.go` → `DefaultOperatorImage`.

## Core Concepts

### Resource Hierarchy

1. **Job** - Single job execution (the primary API)
2. **CronJob** - Scheduled/recurring job execution (creates Jobs on cron schedule)
3. **Agent** - AI agent configuration (HOW to execute)
4. **AgentTemplate** - A type of Agent (engine, hosts, settings) that Agents are instances of (optional)
5. **KubeadpConfig** - Cluster-scoped system-level configuration (optional, singleton named `cluster`)
6. **AgentSession** - A supervised interactive session on an **orchestrator** Agent (not a Job)
7. **Project** - Namespaced bundle of shared Agent configuration (display name, Git repos, contexts, skills, MCP servers, grants, instructions, plugins, credentials, ExternalSecrets); every Agent names at least one project (`spec.projects`, required, no default — the Projects must exist before the Agent is created). The controller only maintains Project status (`Valid` condition); every run of an attached Agent gets the config, a same-named entry of the run winning.
8. **Team** - Namespaced record of a group of Agents (display name, declared A2A policy); every Agent references one via `spec.teamRef` (required, also when `spec.templateRef` is set; an Agent never inherits a team from its template). The controller maintains status only (members, orchestrators, `Ready`/`MembersReady`/`A2AReady`); a finalizer blocks deletion while members exist.

### Projects and the workspace layout

Every Project has a folder in the workspace (`workspace_layout.go`, `core/workspace_layout.rs`): `<workspaceDir>/<project>/contexts/<context>` (checkouts of repo-sync, read-only), `<workspaceDir>/<project>/jobs/<id>` (worktrees, branch `job/<id>`), `<workspaceDir>/<project>/sessions/<id>` (a repository per session, branch `session/<id>`, `session_place.go`, `orchestrate/session_repo.rs`). A Project without repositories gets the empty repository `contexts/<project>`. The worker names a repository by its key `<project>/<context>`; a name without a slash is one of 2026.12.1, whose runs keep their paths. The repository of repo-sync (`.roots/<name>/.git`) is the single source of the objects: only repo-sync writes to it, no object is ever deleted, jobs (through `.agent-repos/<project>/<context>.git`) and sessions borrow from it (`core/source.rs`). Ids of jobs, sessions and forks are 12 random hexadecimal characters; `AgentSession.spec.sessionId` is the conversation of the engine, not that id. The oldest version an upgrade starts from is 2026.12.1; code for anything older is removed. Job project resolution (`job_project.go jobProject`): `spec.project` must name a Project attached to the Agent; the repository comes from the Project (`spec.repository`, else the Project's only repository, else the empty repository named after the Project), and a Project with several repositories and no named repository fails with reason `RepositoryRequired`, while a `spec.project` that is not attached fails with `ProjectNotAttached`.

### The Job model (a Job is one worker job)

A `Job` is bound one to one to a job on its Agent's `kubeadp-agent` worker, and the two share one lifecycle:

- **Start:** the controller submits the job directly to the worker over its HTTP API (`job_direct_submit.go`; the Job UID is the idempotency key), with all start options of the Job spec (`project`, `gitRef`, `model`, `effort`, `sandbox`, `addDirs`, `plan`, `printTimeout`, `proxy`, `jobset`, `hindsight`, `fromWorktree`, `fromPatch`, `maxRuntime`, `timeout`, `contexts`, ...). The worker job id is stored in `status.jobId` (shown by `kubectl get jobs.kubeadp.io` as `JOB ID`); the worker's state is mirrored in `status.worker`.
- **Delete:** the finalizer `kubeadp.io/worker-job` kills (if running) and cleans the worker job; `kubeadp.io/retain-worker-job: "true"` keeps it. A worker that is down does not block the deletion.
- **Actions:** `spec.actionRequests` (append-only, executed once per `id`, results in `status.actions`): retry, kill, interrupt, pause, resume, message, compact, fork, revert, unrevert, commit, discard, review, clean. Shortcut annotations: `kubeadp.io/retry=<nonce>` (+ `kubeadp.io/retry-prompt`) and `kubeadp.io/stop=true`. `resume` is the worker's pause with `paused:false`, `unrevert` is revert with an empty commit; a fork becomes its own Job when the worker has a job record for it.
- **Lost:** if the worker no longer knows the job (for example a restart without persistence) the Job fails with worker status `lost`; enable Agent persistence to keep jobs across restarts.
- **State truth:** `syncWorkerJob` and `Reconcile` drive non-terminal Jobs through the pure `decideJobState` function (`job_state.go`), requiring liveness evidence (`status.worker.live`), tracking `status.worker.observedAt`/`bootId`, bounding all non-terminal requeues to `<= 30s`, and re-enqueuing non-terminal Jobs/Sessions on Agent Pod changes and every `60s` (`PeriodicReenqueuer`).
- **Condition & status resilience:** every condition is normalized with `sanitizeCondition`, status writes use `updateStatusWithFallback` (conflict retry + minimal fallback), and reconcilers are wrapped with `recoverReconcile` (`ReconcileError`).
- Engine is selectable only on Agent/AgentTemplate (`spec.engine`), never per Job and never per AgentSession (a session always runs the engine of its Agent; `AgentSession.spec.engine` was removed — `status.engine`/`status.engineReady` report the engine the supervisor uses).
- **Stalled jobs:** `decideJobState` flags a stalled run (no progress for `stallPolicy.threshold`, no busy child), then retries it with backoff and aborts after `stallPolicy.maxRetries` (`Failed`, reason `JobStalled`); progress lives in `status.stall` and survives restarts. Policy precedence: Job > Agent/template > KubeadpConfig `workerDefaults` > built-in defaults; execution-starting actions (retry) that wait for admission show `ActionQueued` and only time out after 30m when the wait can never progress (suspended Agent / server not ready).

### Agent roles and sessions

`Agent.spec.hosts` names what an Agent hosts: `jobs`, `sessions` or both (default both; a template value is only a default; `status.hosts` is the value in use and every consumer reads it through `Agent.EffectiveHosts()`). Removing `jobs` or `sessions` waits until no matching Job or AgentSession is left (condition `HostsChangeBlocked`). `spec.sessions` holds the settings for sessions (A2A, preview ports, instructions, supervisor); `spec.orchestrator` is its deprecated name, read only while `spec.sessions` is unset. The controller always starts the daemon as `kubeadp-agent run` and tells it what to host with the `KUBEADP_HOSTS` env var (`daemonCommand`/`HostsEnv` in `agent_hosts.go`); `worker` and `orchestrator` are still available as standalone subcommands of the same binary. When the daemon advertises `sessions.apply` in `Agent.status.worker.features`, `AgentSessionReconciler` applies and deletes sessions live via the daemon API (rolling the pod only for `spec.repo` or `spec.instructions` changes), whereas older daemons fall back to the sessions ConfigMap (`orchestrator.go`, `orchestrator_reconcile.go`).

The session terminal cockpit (dashboard session page + `kubeadp-cli session attach`) attaches over WebSocket to `GET /api/v1/namespaces/{ns}/agentsessions/{name}/terminal` (`agentsessions/terminal` subresource; `get` for read-only, `update` additionally for read-write). The server handler (`agentsession_terminal_handler.go`) bridges to the orchestrator's `/api/v1/sessions/{name}/attach` endpoint with the Agent's bearer token, forwarding binary (terminal) and text (state/resize/error) frames both ways.

### Worker status, conditions, instructions and mount visibility

`worker_sync.go` mirrors the worker's `/api/v1/info` view into `Agent.status.worker` (capacity, disk, toolchains, per-engine `capabilities` and `auth`, `models`, `quota`, `projects`, `remoteControl`, `instructions`) and sets the Agent conditions `WorkerReachable`, `WorkerSyncStale`, `InstructionsLoaded` (reasons `Loaded`/`NotConfigured`/`Missing`; `False`+`Missing` raises Warning event `InstructionsMissing`) `SandboxReady` (from `sandbox.error` of `/api/v1/info`; while `False`, `agentHold` keeps new Jobs `Queued`) and `MountsVisible` (`Visible`/`Invisible`). The Agent `WorkerReachable` condition is the single reachability source: the Job and AgentSession controllers defer to it (gate their worker calls on it and anchor the unreachable window on its transition time) instead of probing the worker themselves. `mount_visibility.go` inspects the Agent/template `podSpec.extraVolumeMounts`, credential mounts and `extraEnv` against what a job sandbox can see (jobs get a private `/tmp` and their own `HOME`; controller-created mounts are always visible and never reported) and names each invisible mount or allow-listed env var in the condition message with the fix. Global-instruction files come from `orchestrator.instructions` (ConfigMap keys `global.md` and `session-<name>.md` mounted at `/etc/kubeadp-agent/instructions`, user-owned ConfigMaps, pod rolls on data change); the worker's view of them is reported in `status.worker.instructions` (`state`/`path`/`reason`/`sizeBytes`).

### Credentials and trust between Agents

- **Git hosts:** a Git context's `secretRef` (keys `password`, optional `username`) authenticates over HTTPS. One credential per Git host (`internal/controller/git_host_auth.go`): repo-sync gets a token per repository (`token_env` in `repo-sync.toml`) and the worker gets `KUBEADP_GIT_CREDENTIALS` + `KUBEADP_GIT_TOKEN_<n>` for its own fetches (its git ignores config files by design). Never on the sandbox allow-list.
- **teamRef:** Every Agent has its own API token Secret `<name>-kubeadp` (key `api-token`), read only by the controller, the server and that Agent; the shared `kubeadp-group-<team>` Secret does not exist. An orchestrator calls its workers over the server as the central authority using those per-Agent tokens, and A2A verifies across them the same way. Use `KubeadpSecretNameFor(agent)` to find an Agent's Secret, never `KubeadpSecretName(name)` when an Agent is at hand.

| Caller | Target | Credential | Allowed Endpoints |
|---|---|---|---|
| Controller / kubeadp server | Agent `/api/v1/*` and `/api/v1/a2a/deliver` | That Agent's own `<agent>-kubeadp` `api-token` | All operator routes on that Agent only (token of Agent A returns `401` on Agent B) |
| Run (session or job) | kubeadp server `POST /api/v1/namespaces/{ns}/jobs` | Run's projected ServiceAccount token (`kubeadp-mesh` audience, pod-bound) | Create jobs in its own namespace, impersonating the run SA (requires `jobs:start` policy and `create` on `jobs`; restricted options/contexts checked against starter or ConfigMap SAR) |
| Run (session or job) | kubeadp server `/api/v1/a2a/v1/{directory,messages,read,audit}` | Agent's projected `kubeadp-mesh` token (pod-bound) | A2A mesh routes authorized by `A2APolicy` |
| Run (session or job) | Own Agent HTTP listener (`127.0.0.1`) | None | No route: a run token is not accepted (`401`). Hooks and MCP tools of a run use the Unix delivery socket |
| User / `kubeadp-cli` | kubeadp server `/api/v1/*` | Kubernetes bearer token or OIDC session cookie + CSRF header | Routes authorized by `SubjectAccessReview` (`RouteAuthzTable`) |
| Probes | Agent `/healthz`, `/readyz` | None | Liveness and readiness only |
- **Condition reasons** must match the CRD pattern (CamelCase tokens): never write a worker status such as `quota-exhausted` verbatim (a rejected status write leaves a Job Running and holding its slot).

### Important Design Decisions

- **Agent** (not KubeadpConfig) - Stable, project-independent naming
- **Agent = running instance** - Always creates Deployment + Service (no Pod mode vs Server mode)
- **agentRef** - A Job names the Agent it runs on (`spec.agentRef`, required); AgentTemplates serve only as a base for Agents
- **No Batch/BatchRun** - Use Helm/Kustomize (Kubernetes-native approach)
- **CronJob** - Scheduled job execution (CronJob:Job = CronJob:Job). Creates Jobs on cron schedule with concurrency policy, maxRetainedJobs (blocks creation, does NOT delete), and manual trigger support
- **Single-container server**: The Agent Deployment's server container runs the `kubeadp-agent` image (which bundles the `kubeadp-agent` binary, `kubeadp-cli` and all CLI engines) with `kubeadp-agent worker` (for an Agent that hosts only jobs) or `kubeadp-agent orchestrator` (for one that hosts sessions, with `AGENT_ORCHESTRATE_CONFIG=/etc/agent-orchestrate/config.json`). Git contexts are synced by `kubeadp-agent repo-sync` (`/etc/kubeadp-agent/repo-sync.toml`).

### Context System

Projects, Jobs, Cron Jobs and Agent Sessions use inline **ContextItem** for additional context. Types: Text, ConfigMap, Git, Runtime, URL.

Key behaviors:
- Job contexts: with a `mountPath` (relative to the job's worktree, below it) the content becomes a file or directory of the worktree, written as the first commit of the job branch (so it is not part of the job diff); without one it is added to the job's instructions. A URL context without a mountPath is written to `.kubeadp/contexts/<name>` and a note is added to the instructions. A Git context needs an https URL and a mountPath. A Job uses only credentials of its Agent; the worker must advertise the `job.contexts` feature. Contexts cannot be combined with `fromWorktree` of another worktree.
- Project contexts: every run of an attached Agent gets the Project's contexts; a same-named context of the run (Job or Agent Session) wins. A Project's Git contexts are its repositories (synced into the Agent workspace by repo-sync); the Git and URL contexts of a run are fetched by the worker.

> See `website/docs/user-guide/contexts-and-instructions.md` for examples.

### Agent Configuration (Summary)

Key Agent spec fields: `templateRef`, `teamRef` (required), `profile`, `engine` (opencode|antigravity|claude-code; single source of truth), `hosts` (set of `jobs` and/or `sessions`, mutable; empty defaults to both), `projects` (project references; required, MinItems 1, no default — the Projects must exist before the Agent), `kubeadpImage` (runs the daemon), `workspaceDir` (required), `port` (default: 4096), `extraPorts` (additional Service/Deployment ports for DinD, VS Code, etc.), `persistence`, `suspend`, `standby` (automatic suspend/resume lifecycle), `plugins` (OpenCode plugins installed via npm; controller creates a plugin-init container that runs `npm install` into a shared `/plugins` volume, loads via `file:///plugins/node_modules/<package>` path into OpenCode config's `plugin` array — agent container does not need npm), `config` (inline YAML/JSON object → `/tools/opencode.json`), `credentials`, `caBundle`, `proxy`, `imagePullSecrets`, `podSpec`, `maxConcurrentJobs`, `quota` (start-rate pair and/or provider enforcement), `worker` (daemon config: `gcMaxAgeDays`, `stallMinutes`/`stallPolicy`, `defaultEffort`, `maxRuntime`, `proxy`, `hindsight`, `a2a`), `sessions` (session hosting config; deprecated alias `orchestrator` read only when `sessions` is unset).

> See `website/docs/operator-guide/` for YAML examples; every field is in `website/docs/reference/resources/agent.md` (generated).

**Docker in Docker (DinD)**: Custom images built `FROM` the `kubeadp-agent` image can add Docker CLI/daemon. Full DinD (build + run containers) is supported via `podSpec.runtimeClassName` (Sysbox recommended) or `podSpec.securityContext` (privileged/rootless). No code changes needed — existing `AgentPodSpec` fields are sufficient. See `website/docs/recipes/docker-in-docker.md`.

**Git sync (repo-sync)**: A Project's Git contexts are cloned and kept current by a `kubeadp-agent repo-sync` sidecar (an init container clones once before the worker starts); there is no `git-sync` container. The `sync` field keeps `enabled`, `interval` (minimum 30 s, default 300 s) and `policy` (`HotReload`, and `Rollout` accepted for compatibility with the same behaviour). Configuration is rendered into the ConfigMap `<agent>-repo-sync` (`/etc/kubeadp-agent/repo-sync.toml`); the token comes from the Git secret via `KUBEADP_REPO_SYNC_TOKEN`. Code: `internal/controller/repo_sync.go`.

### AgentTemplate

A type of Agent; an Agent is an instance of it (`spec.templateRef.name`). Scope: `spec.teamRef` or `spec.projectRef`, neither = every Agent of the namespace. `internal/controller/template_rules.go` checks engine, role and scope (`TemplateValid`; a refused Agent keeps its running pod) and reports `status.inherited`; `template_merge.go` merges: Agent > template > `KubeadpConfig.spec.agentDefaults` > built-in. Named lists are combined (`inheritNamed`, `templateRef.omit` leaves entries out), the Agent's `config`/`configRef` replaces the template's, blocks are merged field by field. Jobs never use a template.

> See `website/docs/operator-guide/templates-and-defaults.md` for the rules and examples.

### Agent Lifecycle

Agent always creates a Deployment + Service running `kubeadp-agent run` (what it hosts comes from `spec.hosts` via the `KUBEADP_HOSTS` env var). Supports persistence (sessions/workspace PVCs), manual suspend/resume (`suspend`), and standby mode (`standby` auto-suspends after idle, auto-resumes when new job arrives). Standby is connection-aware: active web terminal or CLI attach sessions prevent auto-suspend via annotation heartbeat (`kubeadp.io/last-connection-active`).

> See `website/docs/operator-guide/agents.md` for suspend, standby and updates.

### Session Share Link

`AgentSession` resources support shareable terminal links for users without Kubernetes credentials. When `spec.share.enabled: true`, the controller generates a cryptographic token (32-byte, base64url) stored in a Secret `{session-name}-share` with `kubeadp.io/session-name` and `kubeadp.io/session-namespace` annotations. The server exposes a standalone terminal page at `/s/{token}` outside the auth middleware, bridged directly to the orchestrator's `/api/v1/sessions/{name}/attach` endpoint. Links are read-only by default (`readOnly: true`, binary/non-resize input is dropped in the bridge); typing is allowed only when `readOnly: false`. Options: `expiresAt` (expiry time), `allowedIPs` (CIDR allowlist), `readOnly` (default `true`). CLI: `kubeadp-cli session share/unshare`.

### REST API authorization and login

Every REST route has exactly one rule in `internal/server/authz.go` (`RouteAuthzTable`: method + chi pattern → `kubeadp.io` resource, verb, subresource, for example `jobs/kill` or `agents/worker/models`); a route without a rule is refused (default-deny). The server checks the caller with a SubjectAccessReview and acts as the caller (impersonation); Job actions append `actionRequests` with the server's own client after the per-capability check. Callers authenticate with a Kubernetes bearer token (TokenReview) or, when `server.auth.oidc` is enabled, with an ID token of an external OIDC provider that the server verifies itself (`internal/server/oidc`; mandatory `oidc:` name prefixes, HttpOnly session cookie, CSRF header on writes). The UI shows a full-screen login until the server accepts the caller. See `website/docs/concepts/security-model.md`.

### Job Timeout

Jobs support an optional `timeout` field (Go duration string, e.g., `"30m"`, `"1h"`, `"2h30m"`). The timeout clock starts when the Job enters the Running phase (`status.startTime`), not at creation time. Queue time (Pending/Queued phases) is excluded. When the timeout is exceeded, the controller stops the worker job and sets `Phase=Completed` with condition `Stopped`, reason `Timeout`; the worker enforces the same timeout one minute later as a backstop. If not set, the Job runs indefinitely (backward compatible).

### Job Stop

Stop running Jobs via annotation: `kubectl annotate job.kubeadp.io <name> kubeadp.io/stop=true`. Prefer this over `kubectl delete job.kubeadp.io`. Logs are lost when stopped.

### Job Cleanup

Automatic cleanup via `KubeadpConfig` (cluster-scoped singleton named `cluster`): `ttlSecondsAfterFinished` and/or `maxRetainedJobs` per namespace.

### CronJob (Scheduled Execution)

CronJob creates Jobs on a cron schedule. Key fields: `schedule` (cron expression), `timeZone`, `concurrencyPolicy` (Allow/Forbid/Replace, default Forbid), `startingDeadlineSeconds` (optional, seconds to wait before skipping a missed schedule), `maxRetainedJobs` (blocks creation when reached, default 10), `suspend`, `jobTemplate`.

- Manual trigger: annotation `kubeadp.io/trigger=true` or API `POST /trigger`
- CronJob does NOT delete Jobs — cleanup is handled by global KubeadpConfig
- Generated Jobs are named `{cronjob-name}-{unix-timestamp}` with label `kubeadp.io/cronjob={name}`

## Code Standards

### File Headers

All Go files must include:
```go
// Copyright Contributors to the kubeadp project
```

### Naming Conventions

- **API Resources**: Semantic names (`Agent`, not `KubeadpConfig`)
- **Go Code**: Standard Go conventions (PascalCase exported, camelCase unexported)
- **CRD Group**: `kubeadp.io`, API Version: `v1alpha1`

### Code Comments

- Write all comments in English
- Use godoc format for exported types/functions

## Local Development Environment

> **IMPORTANT FOR AI ASSISTANTS**: When the user mentions "local", "local dev", "local development", "Kind cluster", "local setup", or asks to set up/debug/fix their local environment, refer to **`CONTRIBUTING.md` → "Local Development Environment" section** for the canonical guide. Key commands:

> **Environment**: Before running build or setup commands, always detect the OS first (`uname -s`). Platform-specific notes:
> - **Linux (Debian/Ubuntu)**: `docker buildx` is **NOT** bundled with `docker-ce` — install `docker-buildx-plugin` separately (`sudo apt install docker-buildx-plugin`) or download manually to `~/.docker/cli-plugins/`. Custom agent Dockerfiles may use BuildKit-only features (`COPY --chmod`), so BuildKit must be available.
> - **macOS**: Docker Desktop includes `buildx` and BuildKit by default. No extra steps needed.

| Job | Command |
|------|---------|
| **Full setup (recommended)** | `make local-dev-setup` |
| **Rebuild + reload after code changes** | `make local-dev-reload` |
| **Teardown** | `make local-dev-teardown` |

The `deploy/local-dev/` directory contains **manifests and examples only** (AgentTemplate, Agents, RBAC, Kustomization). It does NOT contain setup instructions — those live in `CONTRIBUTING.md`.

**Image tag workflow summary** (critical for debugging image pull errors):
- All images (controller, server, agents) use the `:dev` tag uniformly in Kind clusters. The `:latest` tag MUST NOT be used in Kind (causes `ErrImagePull` due to `imagePullPolicy: Always`).
- Controller image: `docker-build` tags as `:<VERSION>`, `:latest`, and `:dev`. Loaded into Kind as `:dev`.
- Agent images: tagged as `:<VERSION>`, then re-tagged to `:dev` by the Makefile. Loaded into Kind as `:dev`.
- System image (context-init, url-fetch, plugin-init): overridden via `KubeadpConfig.spec.systemImage` to use `:dev` with `imagePullPolicy: Never` in Kind.
- `imagePullPolicy` must be `Never` for all locally-built images in Kind.

## Development Workflow

### Building and Testing

```bash
make build          # Build controller
make test           # Run unit tests
make lint           # Run linter
make update         # Regenerate CRDs and deepcopy
make verify         # Verify generated code is up to date
make run            # Run controller locally
make fmt            # Format code
```

### E2E Testing

> **CRITICAL**: E2E commands are for **local Kind clusters only**. For remote clusters, use `docker-buildx` + `kubectl rollout restart`.

> **CRITICAL**: NEVER run `make e2e-test` alone. Always execute all three steps:

```bash
make e2e-teardown   # Step 1: Clean up existing Kind cluster
make e2e-setup      # Step 2: Setup complete e2e environment
make e2e-test       # Step 3: Run e2e tests
```

For iterative e2e testing (after full flow ran once in this session):
```bash
make e2e-reload     # Rebuild + reload controller image + run e2e-test
```

> **CRITICAL**: `e2e-reload` is ONLY for e2e testing (hardcoded Kind cluster `kubeadp-e2e`). For local-dev, use:
> ```bash
> make local-dev-reload
> ```
> This rebuilds images (tagged `:dev`), loads into Kind, and restarts all deployments. Never manually run `docker-build` + `kind load` for local-dev — use `local-dev-reload` to avoid tag mismatches.
>
> **Known issue: Kind image cache stale after reload.** `make local-dev-reload` does `kind load docker-image` + `kubectl rollout restart`, but Kind nodes cache images by digest. If the `:dev` tag digest on the node matches, `kind load` skips the actual load. The restarted Pod then pulls the stale cached image. **Workaround:**
> ```bash
> # 1. Tag with a unique name to force Kind to re-tag on the node
> docker tag ghcr.io/cjblackout/kubeadp:dev ghcr.io/cjblackout/kubeadp:dev-$(date +%s)
> kind load docker-image ghcr.io/cjblackout/kubeadp:dev-$(date +%s) --name kubeadp
> # 2. Patch the deployment to use the new tag
> kubectl set image deployment/kubeadp-controller controller=ghcr.io/cjblackout/kubeadp:dev-$(date +%s) -n kubeadp-system
> # 3. Verify with: kubectl exec -n kubeadp-system deployment/kubeadp-controller -- /kubeadp version
> ```
> Also remember to `kubectl apply -f deploy/crds/` if CRD schemas changed (new fields won't be accepted until CRDs are updated).

### Docker, Registry, and Deployment

```bash
make docker-build   # Build image (local)
make docker-push    # Push image
make docker-buildx  # Multi-arch build+push (recommended for remote clusters)
```

> **CRITICAL**: Always deploy to `kubeadp-system` namespace.

### UI Server

The UI server listens on port **2746** (not 8080). To access:

```bash
kubectl port-forward -n kubeadp-system svc/kubeadp-server 2746:2746
# Then open http://localhost:2746
```

Helm flag `--set server.enabled=true` deploys the UI server. Port is configured in `charts/kubeadp/values.yaml` (`server.port: 2746`).

### Agent Images

The server/worker runs the `kubeadp-agent` image (see `docker/kubeadp-agent/`), which bundles the `kubeadp-agent` binary, `kubeadp-cli` and all CLI engines. `agents/` holds the test `echo/` image.

```bash
make agent-build AGENT=echo       # Build the test echo agent locally (Kind)
docker build -f docker/kubeadp-agent/Dockerfile -t kubeadp-agent .  # Build the kubeadp-agent server image
```

## Key Files and Directories

```
api/v1alpha1/             # CRD type definitions (agent_types.go, job_types.go, cronjob_types.go, agentsession_types.go, orchestrator_types.go, worker_types.go, config_types.go, agenttemplate_types.go, context_types.go, skill_types.go, project_types.go, quota_types.go, team_types.go, a2apolicy_types.go, access_types.go, compaction_types.go, run_settings_types.go, run_credential_types.go)
cmd/kubeadp/         # Unified binary (controller, server, context-init, url-fetch, plugin-init, pre-delete, preflight, tracker-bridge, version)
src/kubeadp-agent/        # Rust agent workspace: kubeadp-agent (daemon server; subcommands run, worker, orchestrator, repo-sync), kubeadp-cli (unified CLI: worker-plane job commands, cluster-plane reads, config/auth contexts), mcp-a2a tools; docker/kubeadp-agent/ builds the image
internal/controller/      # Reconcilers (a2a_oidc_mirror, a2a_sa, a2apolicy_controller, access, access_token, agent_conditions, agent_controller, agent_hosts, agent_init_failure, agent_oom, agent_server_pod, agent_state, agentsession_controller, agentsession_apply, agenttemplate_controller, auditor, config_resolver, context_processor, cronjob_controller, error_class, git_host_auth, heartbeat, hindsight, job_actions, job_contexts, job_controller, job_direct_submit, job_lifecycle, job_project, job_reopen, job_scheduling, job_state, job_sync, metrics, mount_visibility, object_event_recorder, orchestrator, orchestrator_reconcile, pod_builder, project_controller, project_external, quota_gate, quota_webhook, repo_sync, resilience, run_creds, run_resolver, server_builder, share, skill_processor, stall_policy, team_controller, team_status, template_merge, template_rules, url_context, worker_config, worker_sync)
internal/kubeadp/         # Typed Go client of the kubeadp-agent worker API (jobs, runs, sessions, A2A) with a fake worker for tests
internal/server/          # REST API: handlers/, authz.go (default-deny route table, one RBAC resource/verb/subresource per route), middleware/ (TokenReview auth), oidc/ (external OIDC login)
deploy/crds/              # Generated CRD YAMLs
deploy/local-dev/         # Local development manifests and examples (setup instructions in CONTRIBUTING.md)
charts/kubeadp/      # Helm chart
agents/                   # Test agent images (echo/)
e2e/                      # E2E tests
docs/                     # Documentation
```

## Making Changes

### New Feature Checklist

> **CRITICAL**: When planning a new feature, go through EVERY item below and mark "needed/not needed" with reason BEFORE writing any code. This prevents missing critical steps mid-development.

**1. API Layer**
- [ ] `api/v1alpha1/` — New/modified types with kubebuilder markers
- [ ] `api/v1alpha1/register.go` — Register new resource type
- [ ] Run `make update` — Regenerate deepcopy + CRDs (`deploy/crds/` and `charts/kubeadp/crds/`)

**2. Controller Layer**
- [ ] `internal/controller/` — New/modified reconciler
- [ ] `cmd/kubeadp/controller.go` — Register new controller
- [ ] `internal/controller/pod_builder.go` — If Pod construction changes
- [ ] `internal/controller/template_merge.go` — If template merge logic changes

**3. Server / API Handler Layer**
- [ ] `internal/server/server.go` — Register new routes
- [ ] `internal/server/authz.go` — A `RouteAuthzTable` rule for every new route (default-deny) and the matching ClusterRole examples/docs
- [ ] `internal/server/handlers/` — New handler file
- [ ] `internal/server/types/types.go` — New request/response types

**4. CLI Layer (`kubeadp-cli`)**
- [ ] `src/kubeadp-agent/src/cli/` — New/modified subcommands (e.g., `kubeadp-cli get <resource>`, `kubeadp-cli job <action>` in `kubeadp_cli.rs` / `cli_def.rs`)
- [ ] `src/kubeadp-agent/src/cli/client.rs` — Worker-plane execution for new verbs

**5. UI Layer**
- [ ] Every new or changed spec field has a control in the console (`SPEC.md`, section 1.1); `ui/src/forms/registry/knownGaps.ts` gets no new entries
- [ ] `ui/src/pages/` — New page components (List / Detail / Create)
- [ ] `ui/src/App.tsx` — Register routes
- [ ] `ui/src/components/Layout.tsx` — Sidebar navigation entry
- [ ] `ui/src/api/client.ts` — API client methods

**6. UI Mock Data**
- [ ] `ui/src/mocks/data.ts` — Mock data for new resource
- [ ] `ui/src/mocks/handlers.ts` — MSW handlers for new API endpoints

**7. Tests**
- [ ] Unit tests — Controller logic (`make test`)
- [ ] Integration tests — `internal/controller/*_test.go` (`//go:build integration`), update `suite_test.go` scheme if needed
- [ ] E2E tests — `e2e/*_test.go`, update `suite_test.go` if needed
- [ ] UI tests — `ui/src/**/__tests__/`

**8. Helm Chart (especially RBAC!)**
- [ ] `charts/kubeadp/templates/rbac/controller-clusterrole.yaml` — Controller permissions
- [ ] `charts/kubeadp/templates/rbac/web-user-clusterrole.yaml` — UI user permissions
- [ ] `charts/kubeadp/templates/server/clusterrole.yaml` — **Server permissions (most commonly missed!)**
- [ ] `charts/kubeadp/values.yaml` — New config values if needed

**9. Documentation**
- [ ] `SPEC.md` (product) and `src/kubeadp-agent/SPEC.md` (agent program) — describe the new behaviour
- [ ] `website/docs/concepts/architecture.md` — Architecture, resource relationships
- [ ] `website/docs/user-guide/` and `website/docs/operator-guide/` — Task pages with YAML examples
- [ ] `python3 hack/gen-docs.py` — Regenerate the reference (CRDs, Helm values, REST routes, `kubeadp-cli`)
- [ ] `README.md` — User-facing feature summary
- [ ] `AGENTS.md` — Update AI assistant guidelines
- [ ] `deploy/local-dev/` — Example YAML for local testing

**10. Website**
- [ ] `python3 tests/docs/check-links.py`, `check-examples.py` and `check-facts.py` pass; a new page is in `website/sidebars.ts`

**11. Production suites**
- [ ] `tests/stress/` — New cases for the feature (valid, invalid, every engine)
- [ ] `tests/ui/` — New Playwright cases (desktop, mobile, light, dark) and baselines

**12. Build Verification**
- [ ] `make update && make build && make test && make lint && make verify`
- [ ] `go.mod` / `go.sum` / `vendor/` — If new dependencies added

### API Changes (Add/Update/Delete Fields)

1. Update `api/v1alpha1/types.go` with kubebuilder markers
2. Run `make update` then `make verify`
3. **Update documentation** in `website/docs/concepts/architecture.md`
4. **Update integration tests** in `internal/controller/*_test.go`
5. **Update E2E tests** in `e2e/`

> **IMPORTANT**: API changes are incomplete without documentation, integration tests, AND E2E tests.

### Modifying Controllers

1. Update logic in `internal/controller/`
2. Ensure proper error handling, logging, and status conditions
3. Test with `make run` or `make e2e-setup`

### Adding or Modifying Agents

1. Add/update agent files in `agents/<agent-name>/`
2. **Update GitHub workflow** `.github/workflows/push.yaml` (path filter + build job)
3. Update `agents/README.md` if adding a new agent
4. Test with `make agent-build AGENT=<name>`

> **IMPORTANT**: Agent changes are incomplete without updating the CI workflow.

### Updating CRDs

```bash
make update-crds    # Generates to deploy/crds/ and charts/kubeadp/templates/crds/
```

## Testing Guidelines

Three-tier strategy: unit (`make test`), integration (`make integration-test`, uses envtest), E2E (`make e2e-test`, uses Kind).

- Integration tests use `//go:build integration` tag (standard Kubernetes ecosystem pattern)
- Integration test files live alongside source code in `internal/controller/`
- E2E tests in `e2e/` directory

## Production stress test and dashboard suite

Two suites cover everything kubeadp does end to end and run against the deployed system (production) after every deploy and before a release is called done:

- `tests/stress/` (`tests/stress/run.sh`): the stress test. It talks to the cluster with `kubectl`, to the operator REST API with a bearer token and to the workers through the operator. It covers every CRD (valid and invalid objects, defaults, immutability), every Agent role and lifecycle (worker, orchestrator, suspend, standby, persistence, restarts), every Job option and every Job action, CronJobs, AgentTemplates, Projects, Teams, Sessions (apply, update, delete, terminal handshake), quota (start-rate and provider, audit/warn/strict, refresh only on demand), A2A, the full REST route table with every role level (default-deny, per-namespace, per-subresource), `kubeadp-cli`, sandbox hardening, security headers and trusted proxies, resilience (controller and agent pod kills, lost and self-terminated jobs converge) and an engine parity matrix (every worker endpoint against every engine; an endpoint that works for one engine and shells out to another engine's binary fails the test).
- `tests/ui/` (Playwright, `cd tests/ui && npx playwright test`): the same coverage through the dashboard, desktop and mobile, light and dark: every page, tab, button, dropdown and form (valid and invalid input), every empty, loading and error state (simulated with route interception), terminals, theme switch, console and network error budgets, accessibility and colour contrast (axe), link crawl, wording lint (no internal terms such as `spec.`, `daemon`, `peerGroup`, `kubeopencode` in user-facing text) and per-page screenshots compared with the committed baselines.

Rules:
- Safe to run in production: everything runs in the dedicated namespace `kubeadp-stress` (created and removed by the run), with its own mock LLM (no provider calls, no cost), its own ServiceAccounts and a namespace-scoped Role; it never changes objects outside that namespace and always cleans up (trap), also on failure. A run is time-boxed (at most 25 minutes) and idempotent; a leftover namespace from a crashed run is removed at the start of the next one.
- Output: a human summary, `report.json` and JUnit XML; exit code 0 only when every case passes. No skipped cases without an open issue that is named in the skip reason.
- Every new feature or bug fix adds its cases to BOTH suites in the same change (add the item to the New Feature Checklist below); a bug found in production first becomes a failing case, then gets fixed.
- The orchestrator runs both suites after every deploy of a new release and posts the result in the release task; a failing case blocks closing the release.
- Never hard-code one engine: the parity matrix runs each endpoint and each dashboard control for every engine that exists (opencode, claude-code, antigravity) and expects either the engine-appropriate result or a clear "not supported by this engine" (HTTP 501, `code: unsupported`).

## Documentation

| File | When to Update |
|------|----------------|
| `README.md` | User-facing changes, new features |
| `website/docs/quick-start.md` | Helm installation, first-use examples |
| `CONTRIBUTING.md` | Local development setup, contributor workflow |
| `website/docs/user-guide/`, `website/docs/operator-guide/` | Behaviour or settings users and operators work with |
| `website/docs/reference/` | Generated by `hack/gen-docs.py`; conditions, labels and metrics by hand |
| `website/docs/operator-guide/projects-and-teams.md` | Project CR, projects/ workspace layout, job project resolution |
| `docs/agent-images.md` | Agent image changes |
| `website/docs/concepts/security-model.md` | RBAC, credentials |
| `website/docs/concepts/architecture.md` | System design, API reference |
| `docs/troubleshooting.md` | Common issues |
| `charts/kubeadp/README.md` | Helm values |
| `AGENTS.md` | API changes (also update inline godoc) |

> **IMPORTANT**: Always update ALL relevant documentation when making changes. Designs and specs for open work belong in the issue tracker; repository docs describe what exists.

## Git Workflow

- **Conventional commits**: `feat:`, `fix:`, `docs:`, `refactor:`, `test:`, `chore:`
- **Always sign commits**: `git commit -s -m "feat: description"`
- **PRs**: Check for upstream repos first; create PRs against upstream, not forks
- **Releasing**: Follow `docs/releasing.md` (Release SOP) step-by-step. Never skip steps or improvise the release process.
- **Git worktrees**: When developing with worktrees, create them under `.worktree/` in the project root (e.g., `git worktree add .worktree/<branch-name> <branch>`). The `.worktree/` directory is in `.gitignore`.

## Troubleshooting

1. **CRDs not updating**: `make update-crds`
2. **Deepcopy errors**: `make update`
3. **Lint failures**: `make lint` locally first
4. **E2E failures**: Check Kind cluster storage class

> See `docs/troubleshooting.md` for debugging commands and detailed solutions.

## Best Practices

1. Keep reconcile loops idempotent
2. Use owner references for garbage collection
3. Never log sensitive data (tokens, credentials)
4. Use `kubectl annotate job.kubeadp.io <name> kubeadp.io/stop=true` to stop Jobs (not `kubectl delete`)

## Project Status

- **Version**: v0.2.0
- **API Stability**: v1alpha1 (subject to change)
- **License**: MIT License

---

**Last Updated**: 2026-06-07
