# ADR: Operator–Daemon Contract

## Status

Accepted (2026-12-10)

## Context

kubeadp splits every Agent into two planes that meet at exactly one boundary:

- The **operator plane** — the Go controller and REST server (`internal/controller`, `internal/server`). It owns the Kubernetes API: it renders Pods, Services, Secrets and ConfigMaps, writes all status subresources, and answers dashboard and CLI requests.
- The **daemon plane** — the Rust daemon (`src/kubeadp-agent`) that runs as the single server container of every Agent Pod, as `kubeadp-agent worker` (role `worker`) or `kubeadp-agent orchestrator` (role `orchestrator`). It owns job execution, sessions, worktrees and engine processes, and exposes them over a JSON HTTP API under `/api/v1` (plus unauthenticated `/healthz` and `/readyz` probes and the A2A protocol surface).

The daemon never touches the Kubernetes API. The operator only changes daemon state through the daemon's own API verbs. Everything the operator knows about the daemon it learned by polling the daemon and mirroring it into resource status. This document records the contract that makes that split work: one typed client, one ownership table for status, a capabilities handshake instead of version coupling, and the mirroring rules in `worker_sync.go`.

## Decision

### 1. One typed Go client: `internal/kubeadp`

Every caller that talks to the daemon — operator reconcilers, REST server handlers, the CLI — goes through the single typed client in `internal/kubeadp`. There are no ad-hoc `http.Get` calls to the daemon anywhere else.

The client covers the whole `/api/v1` surface:

- **Jobs**: lifecycle (start, list/get, wait, kill, retry), logs, SSE events, export, diff, cat, files, results.
- **Run control**: interrupt, pause, compact, fork, revert, todo, permissions, plus the maintenance actions (message, commit, discard, review, clean, repair).
- **Sessions**: supervision (start/stop/restart/log/message) and declarative apply/delete.
- **System**: info, models, quota (v1 buckets and v2 provider snapshots), projects and branches, GC, init, health/readiness.
- **Auth**: status, OAuth start, code submit, cancel.
- **Remote control**: enable, disable, status.
- **Jobsets**: operator-side end with epoch bumping.

Non-negotiable client properties:

- `New(baseURL, token)` accepts only `http` URLs and refuses redirects (a misconfigured URL must never leak the bearer token to a third host).
- Default timeout 30 s; non-streaming responses capped at 4 MiB. Long-lived streams (SSE events, export) drop the client timeout and are bounded by context cancellation instead.
- One error type `*APIError` (HTTP status, machine-readable `code`, human message, `Retry-After` for 429) with sentinel errors (`ErrNotFound`, `ErrConflict`, `ErrUnsupported`, `ErrUnauthorized`, `ErrProviderQuotaDenied`, rate limit) matched via `errors.Is`, so callers branch on meaning instead of status numbers. Error strings never contain the bearer token.
- Tolerant decoding: responses may arrive wrapped in the standard command envelope (unwrapped automatically), loosely typed info payloads fall back to per-key decoding with a counter for observability, and raw payloads are retained where the schema is open.
- The bearer token always comes from the Agent's own auth Secret (`<agent>-kubeadp`, key `api-token`), read only by the controller, the server and that Agent; there is no shared `kubeadp-group-<group>` Secret. Server handlers read that Secret with the server's own identity — the caller was already authorized for the route, so read-only dashboard roles do not need Secret access.

**Route coverage is enforced by CI, not convention.** The Rust test suite emits the daemon's route table to `src/kubeadp-agent/docs/routes.json` (regenerate with `UPDATE_ROUTES_MANIFEST=1`). The Go test `internal/kubeadp/routes_test.go` fails the Go test run when any route in that manifest is missing from the `Implemented` map (route → client method) or the `NotExposed` map (route → reason) in `internal/kubeadp/coverage.go`. Routes are deliberately not exposed when another plane owns the interaction: the session attach WebSocket is bridged by the REST server's terminal route, A2A protocol routes belong to the A2A client, Prometheus scraping takes `/metrics`, and the jobset worktree archive transfer is a worker/CLI-only transfer route.

Tests run against the in-memory fake (`internal/kubeadp/fake.Worker`), which implements the same API surface including the capabilities document and the quota v2 state; every new client method needs a fake handler and a test.

The job-submit path is a special case of the same contract: a Job Pod's container runs only `/kubeadp job-submit`, a small CLI that reads the token from the Secret mounted into the Pod, posts the prompt to `POST /api/v1/jobs` on the Agent's daemon, follows the job, and publishes the worker job id through the Pod termination message.

### 2. Who writes what

Status has one writer per area. Nothing else may write that area; readers are free.

| Status area | Only writer | Source | Cadence |
|---|---|---|---|
| `Agent.status.url`, `serviceName`, `deploymentName`, `role`, `ready`, `suspended`, server conditions | Agent reconciler (`updateAgentStatus`) | Kubernetes objects (Deployment readiness) | every reconcile |
| `Agent.status.worker.*` — the daemon mirror (version, ready, bootId, capacity, disk, models, capabilities, features, quota buckets, projects, auth, remoteControl, instructions, lastSyncTime) and the `WorkerReachable`/`WorkerSyncStale`/`InstructionsLoaded` conditions | `syncAgentWorker` (`worker_sync.go`) | daemon `/api/v1/info`, `/capabilities`, `/models`, `/quota`, `/projects`, `/auth/status`, `/remote-control/status` | 30 s steady state, 5 s until first success |
| `Agent.status.quota` — the provider quota mirror | `syncAgentWorker` | daemon `/quota` | with the sync, only when a provider quota is configured on the Agent or its template; never refreshed by reads |
| `MountsVisible` condition | `syncAgentWorker` (mount visibility check) | resolved Agent configuration | with the sync |
| `Job.status.worker.*` — the daemon mirror — and the outcome conditions derived from it | the Job reconciler; the daemon-derived part is written by `syncWorkerJob` (`job_sync.go`) through the pure `decideJobState` | daemon job API (Get; todo/permissions/diff while running, throttled; result/usage at terminal) | bounded requeue ≤ 30 s plus a 60 s anti-entropy re-enqueue for non-terminal Jobs |
| `Job.status.jobId`, queue/timeout/stop phases | the Job reconciler's submit, admission and lifecycle paths (never the mirror loop) | submit Pod termination message; Kubernetes objects | once per transition |
| `Job.status.actions[]` and action execution | Job action executor (`job_actions.go`), including the refresh of a finished Job's worker view after an action | daemon run-control API | once per action request |
| `AgentSession.status.*` (phase, engine, engineReady, conditions) | AgentSession reconciler (+ live apply) | daemon sessions API | reconcile; live apply/delete when the daemon advertises `sessions.apply` |
| Daemon-side state (jobs, sessions, worktrees, engine processes) | the daemon | engine processes | n/a |

Two rules follow from the table:

- The operator never invents daemon facts. Every daemon-derived field is a mirror with an owner, a source route and a cadence; fields the daemon does not report stay absent rather than defaulted.
- The daemon never writes Kubernetes. Its state becomes visible only because an owner mirrored it.

### 3. Capabilities handshake

The operator must not couple to daemon versions. Instead, `GET /api/v1/capabilities` is the handshake both sides agree on:

- The response carries per-engine **capability tables** (`engine`, `transport`, an `endpoints` map with `native` / `emulated` / `unsupported` support levels, inject channels, interactive-login support) and a flat **`features`** list of optional behavior flags, plus the daemon's `boot_id`. The Rust handler builds the tables from the static endpoint table plus each engine's self-report and never touches a live engine process; it always advertises `quota.v2`, and adds `sessions.apply` and `session.attach` when the supervisor (sessions API) is built in.
- The Go client normalizes the payload (`engines` folded into `capabilities` when only that key is populated) and offers `Features()` plus `CapabilitiesResponse.Has(feature)`.
- The operator mirrors the tables and the feature list into `Agent.status.worker.capabilities` and `Agent.status.worker.features`. Feature gating in the operator reads **only that mirror** (`AgentHasFeature`), never a live call, so behavior is stable within a reconcile even if the daemon restarts.

Feature flags in use, and what absence means:

- `sessions.apply` — the AgentSession controller applies and deletes sessions live through the daemon API and keeps the supervisor ConfigMap free of session entries. Without the flag (older daemons), sessions are rendered into the supervisor config and changes roll the Pod.
- `job.liveness` — the Job sync verifies liveness from worker-reported evidence: a reported `live` flag, a non-empty `boot_id`, or this feature flag. A legacy daemon that offers none of the three is trusted by reported status alone, without stale/evidence-based termination.
- `quota.v2` — provider quota snapshots and decisions are available; without it only the v1 buckets are mirrored.

Rules for new flags: they are additive strings; unknown flags are ignored by both sides; absence of the whole `features` key means "no optional behavior"; a flag is introduced in the Rust handler first, mirrored by `syncAgentWorker` automatically (the mirror copies the list verbatim), and only then may the operator start gating on it.

### 4. Status mirroring in `worker_sync.go`

`syncAgentWorker` is the single mirror loop for Agent status. Its rules:

- **Reachability is `GET /api/v1/info`.** A successful info call sets `WorkerReachable` and refreshes `lastSyncTime`; a failure sets `WorkerReachable` (reason `WorkerUnreachable`) and, once the sync is considered stale, `WorkerSyncStale`. Both feed the Agent state machine, which owns the requeue.
- **Restart detection is `boot_id`.** The daemon generates a fresh `boot_id` at startup; a changed `boot_id` between syncs raises a warning event and feeds job liveness verification (a Job seen as running under an old boot id must be re-verified). The id is also stored on `Job.status.worker.bootId` for the same purpose.
- **Bounded work.** Every daemon call runs under a 10 s context; the token Secret read gets its own deadline. A dead daemon must slow the loop, not block it: requeues after failures are fixed and bounded, and the periodic anti-entropy re-enqueue (60 s ± jitter) covers anything that slips.
- **Field-by-field mapping**, always narrowing: version from `info.server.version`; `capacity` from `info.capacity.max_parallel` / `running`; `disk` from `info.disk.workspace_root` total/available bytes; models reduced to ids and capped at 200; quota buckets reduced to group/percent; projects to name/branch/head/job count; auth to `authenticated`/`unauthenticated`; remote control to enabled/state; instructions to state/path/reason/size only — file contents are never mirrored.
- **Conditions derived from the mirror.** `InstructionsLoaded` translates the daemon's instructions state (`loaded` → True; `not_configured` → False, informational; `missing`/`unreadable` → False plus a warning event on transition). `MountsVisible` is computed from the resolved Agent configuration, not from the daemon, and reports each invisible mount or blocked environment variable by name.
- **Write discipline.** Conditions are sanitized against the CRD reason patterns before writing; status writes retry on conflict and fall back to a minimal write, so a rejected condition can never leave a resource stuck Running.
- **Consumer contract.** Everything downstream reads the mirror: the dashboard and REST API render `status.worker`; the Job sync combines the Agent's `boot_id` and worker readiness into its liveness input; the quota admission gate uses the client directly (refresh at most once per interval per account, fall back to the cached snapshot with explicit staleness rules) but still never refreshes `status.quota` as a side effect.

Mirroring is eventually consistent by design. Consumers must treat `lastSyncTime` and the sync-stale conditions as freshness evidence, not assume real-time daemon state; anything that needs to be current calls the daemon through the client (the REST worker proxy routes do exactly that).

## Consequences

- **Adding a daemon route** is a mechanical, CI-checked cross-change: regenerate the route manifest in the Rust crate, add the typed method, the fake handler and tests in `internal/kubeadp`, and register the route in `Implemented` or `NotExposed` in `coverage.go` — the Go route-coverage test fails until both sides agree. A REST route that proxies it additionally needs its authorization table rule.
- **Adding optional behavior** starts with a capability flag in the daemon, never with a version check in the operator; the pre-flag fallback must keep working, because a mirror can be a mix of fresh and old daemons across a rolling upgrade.
- **One client means one place** for cross-cutting behavior (redirect refusal, body caps, error mapping, tolerant decoding); fixes there apply to the controller, the server and the CLI at once.
- **The ownership table is the review lens** for status changes: a patch that writes a daemon-derived status field from anywhere other than its owner is wrong, and a patch that makes a reader also a writer needs to move the field to a new owner first.
- **Schema changes are CRD changes.** A newly mirrored field must be typed in `api/v1alpha1` first (with regeneration, docs and tests); the client may carry richer payloads internally, but only the typed subset is mirrored.
