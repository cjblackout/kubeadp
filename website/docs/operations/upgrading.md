---
sidebar_position: 3
title: Upgrading
description: Upgrade SOP for kubeadp on existing clusters
---

# Upgrade SOP (Standard Operating Procedure)

This document describes how to upgrade kubeadp on an existing cluster.

## Prerequisites

- `helm` CLI installed
- `kubectl` or `oc` CLI with cluster admin access
- Access to the target cluster (`kubeadp-system` namespace)

## API group

The API group is `kubeadp.io` (`kubeadp.io/v1alpha1`). Resources that were created under a previous API group are different objects: the controller does not read them. Re-apply your manifests with `apiVersion: kubeadp.io/v1alpha1` and the `kubeadp.io/...` annotations and labels, check the new resources, and delete the CRDs of the previous group afterwards (deleting a CRD deletes every object of that kind). RBAC rules and GitOps manifests that name the group change with it.

## Upgrading to 2026.12.1

- **Agents are always persistent**: Every Agent (worker and orchestrator) now unconditionally receives both `sessions` (default `1Gi`) and `workspace` (default `10Gi`) PVCs using the cluster default `StorageClass` (unless overridden in `spec.persistence`). Existing Agents that previously ran without `spec.persistence` will have these PVCs created on upgrade and their Deployment rolled with `Recreate` strategy. Any data previously stored in ephemeral `emptyDir` volumes is not migrated to the new PVCs; git contexts are re-cloned into the new workspace PVC by `repo-sync`.
- **Direct worker submission**: The controller now submits every Job directly to the Agent's worker API using the Job UID as an idempotency key, without creating a submit Pod. A Job always names its Agent via `spec.agentRef`.

## Migrating from the kubeopencode.io releases (fork.14 to fork.21) to kubeadp.io (breaking)

This release renames every public name from `kubeopencode` to `kubeadp`. The old and the new API group do not share objects: a cluster cannot be upgraded in place with `helm upgrade`. Run the two releases side by side and move the objects over.

| Old | New |
|-----|-----|
| API group `kubeopencode.io` | `kubeadp.io` |
| Kind `KubeOpenCodeConfig` (resource `kubeopencodeconfigs`) | `KubeadpConfig` (`kubeadpconfigs`) |
| Namespace `kubeopencode-system`, release `kubeopencode` | `kubeadp-system`, release `kubeadp` |
| Labels, annotations, finalizers `kubeopencode.io/...` (`stop`, `retry`, `retry-prompt`, `worker-job`, `retain-worker-job`) | `kubeadp.io/...` |
| Images `ghcr.io/kubeopencode/kubeopencode`, `...-agent-kubeadp-agent` | `ghcr.io/cjblackout/kubeadp`, `ghcr.io/cjblackout/kubeadp-agent` (the agent image stays `ghcr.io/cjblackout/kubeadp-agent`) |
| ClusterRoles `kubeopencode-*` | `kubeadp-*` (bind your users and OIDC groups again) |
| Helm values `kubeopencodeConfig` | `kubeadpConfig` |

Steps:

1. **Back up** every object of the old group: `kubectl get agents.kubeopencode.io,agenttemplates.kubeopencode.io,jobs.kubeopencode.io,cronjobs.kubeopencode.io,agentsessions.kubeopencode.io,registries.kubeopencode.io,kubeopencodeconfigs.kubeopencode.io -A -o yaml`.
2. **Convert the manifests** you keep in Git: replace `kubeopencode.io` by `kubeadp.io`, `KubeOpenCodeConfig` by `KubeadpConfig`, `kubeopencode-system` by `kubeadp-system`. Finished Jobs are history and need no migration.
3. **Install the new release next to the old one**: apply the CRDs of this release (`charts/kubeadp/crds`) and `helm install kubeadp charts/kubeadp -n kubeadp-system --create-namespace` with your values (rename the `kubeopencodeConfig` key; set `server.trustedProxyCIDRs` and the OIDC settings as before). Both controllers can run at the same time because they watch different groups.
4. **Recreate the Agents first** (same names, so persistent volumes with the same names are reused), then AgentTemplates and CronJobs. Wait until the Agents are `Ready`; run a small Job on each to check.
5. **Cut over**: stop running Jobs of the old group (annotate `kubeopencode.io/stop=true`; add `kubeopencode.io/retain-worker-job: "true"` to keep a worker job's results), delete the old Agents, uninstall the old release, then delete the old CRDs. Do not delete the old CRDs before the old Agents are gone: their finalizers need the old controller.
6. Point the deployment repository (ArgoCD apps) at the new chart, CRDs and the agent image of this release, and rotate any Git token an Agent held on a release before the sandbox environment fix (see Security).

Roll back by keeping the old release running until step 5; nothing in steps 1 to 4 changes the old objects.

## Notes for upgrades from fork.14 and fork.15

- **System image pin.** The init containers use `KubeadpConfig.spec.systemImage` (the chart sets it from `kubeadpConfig.systemImage.image`; empty means the operator image). If it is pinned to an older release, the init containers run an older operator binary. Bump the pin together with the operator, or leave it empty.
- **Client IP behind a proxy.** The server no longer trusts `X-Forwarded-For` / `True-Client-IP` from anyone. Set `server.trustedProxyCIDRs` (`--trusted-proxy-cidrs`) to the addresses of your ingress or gateway, otherwise every request, including share-link `allowedIPs` checks and rate limits, sees the proxy address.
- **Pod hardening.** The controller and server containers now run with `readOnlyRootFilesystem: true` and the `RuntimeDefault` seccomp profile (override in `controller.securityContext`, `controller.podSecurityContext`, `server.securityContext`, `server.podSecurityContext`).
- **RBAC.** `web-user` gains `jobs/resume` and `jobs/unrevert` and can only read the cluster configuration; the controller role no longer lists the legacy CRDs.
- **Agent image.** Jobs no longer see the Git credentials or the secret file paths in their environment (see [Security](../security.md)); rotate Git tokens that were configured on Agents before this release.

## Jobs and the sandbox: files under `/tmp` or the old `HOME` are no longer visible

Job processes run in an isolated sandbox that gives every job **its own private `/tmp` and
its own `HOME`**. If you previously expected a job to read files the Agent pod placed under
`/tmp`, or to find configuration in the server container's `HOME`, those files are **not
visible to jobs** — the job has its own ephemeral `/tmp` and a `HOME` of its own
(`/data/sessions/home` with `persistence.sessions`, else a private `/tmp`).

Migrate such files:

1. Mount the file at a stable path **outside** `/tmp` (and outside the sandbox `HOME`),
   for example `/etc/...` or `/srv/...`, via `podSpec.extraVolumes` +
   `podSpec.extraVolumeMounts`.
2. List its directory in `worker.sandbox.roPaths` so the job sandbox mounts it read-only.
3. If a tool needs it through an environment variable, set the variable with
   `podSpec.extraEnv` — since this release the variable *name* is added to the sandbox
   allow-list automatically, so there is no need to repeat it in
   `worker.sandbox.envAllow` (that list is only for names that are not pod environment
   variables).

See [Agent Configuration → Job Sandbox Visibility](../features/agent-configuration.md).
The upgrade itself is otherwise unchanged.

### Compaction before a retry is on by default

Compaction is now configurable per Agent through `spec.compaction` (auto,
`thresholdTokens`, `keepTokens`, `model`, `instructions`, `beforeRetry`) and
applies to every session and every job on every engine. The same block is
available on AgentTemplates and on `KubeadpConfig.spec.agentDefaults`. A job is
never restarted without compaction: `beforeRetry` is on by default, so a retry
whose compaction fails does not start and shows the error. To retry without
compaction, set `compact: false` on the retry, `beforeRetry: false` on the job
or Agent. A job overrides the Agent with `Job.spec.compaction.beforeRetry`.
See [Compaction](../features/compaction.md).

## Upgrading to v0.2.0-fork.24 from v0.2.0-fork.23

This release changes the workspace layout on Agents, changes how stalled Jobs are handled, removes one AgentSession field, and adds several status surfaces. CRD updates are required (see the table below).

### Projects: every Agent names its projects (behaviour change)

Each Agent workspace keeps every repository checkout under a `projects/` subdirectory of the workspace instead of directly beside it, and each Project's Git contexts and the Agent's own Git-context repo are checked out there.

- An Agent that has no repositories gets one empty repository per project it is attached to, at `<workspaceDir>/projects/<project>`. The server pod creates it on first start (`git init` on branch `main` plus an empty initial commit) if it does not exist; an existing directory is never deleted or changed.
- A legacy checkout at the old direct path `<workspaceDir>/<name>` (including the old `<workspaceDir>/workspace`) is moved into the projects directory on the next server start; the data is preserved and the old path is kept as a symlink so existing absolute references keep working.
- Mount paths that name a sub-path of a context (`mountPath: sub/dir`) or an absolute path are unchanged. A context mount path that would collide with the projects directory itself is rejected.
- There is no default project any more. Every Agent must name at least one project in `spec.projects` (required), and the referenced Projects must exist. A Job must run in a Project attached to its Agent: set `spec.project` on the job; a Job whose project names no Project runs in a project only when the Agent has exactly one, otherwise it fails with condition reason `ProjectNotAttached`. The repository is resolved from the project (`spec.repository`, else the project's only repository, else the empty repository named after the project); a project with several repositories and no named repository fails with reason `RepositoryRequired`.
- **For an Agent that only ever used the default `workspace` project:** create a Project with the same name (no repositories is fine — the empty repository named after the project takes its place), attach it to the Agent in `spec.projects`, and set `spec.project` on the Jobs that must run in it. The migration itself needs no other action; the server pod moves legacy checkouts and keeps the symlink. Do not delete the `projects/` directory or the compatibility symlinks in a workspace you want to keep.

### Jobs on an orchestrator Agent fail fast

An orchestrator Agent (role `orchestrator`) does not run Jobs; the server now rejects Job submission to it immediately instead of leaving the Job stuck. Submit Jobs to worker Agents.

### Stalled Jobs: retry, backoff, and abort

Jobs that stop making progress are now handled by a configurable stall policy instead of only being flagged:

- `spec.stallPolicy` on the Job, `spec.worker.stallPolicy` on the Agent/AgentTemplate, and `kubeadpConfig.workerDefaults.stallPolicy` (chart value `kubeadpConfig.workerDefaults.stallPolicy`) configure it. Precedence: Job > Agent/template > cluster defaults > built-in defaults.
- Defaults: `enabled: true`, `threshold: 20m` of inactivity, `maxRetries: 2` (the Job is retried twice, then aborted and marked Failed with reason `JobStalled`), exponential backoff starting at 1m and capped at `backoffMax: 10m`.
- A Job that has a busy child process is never considered stalled, no matter how long it has been idle otherwise.
- Set `enabled: false` to restore the previous behaviour (the Job is only flagged as stale).
- Stall progress is kept in `Job.status.stall` and survives controller restarts.

### Queued retries are visible and cancellable

A retry (and other execution-starting actions) that cannot start yet is surfaced with the `ActionQueued` condition and waits for admission — a free Agent slot, provider quota, a ready server, or a free worker parallelism slot — in the order the actions were requested. As long as the wait can still progress (the Agent is merely busy), it lasts without a time limit and can be cancelled. Only a wait that can never progress (the Agent is suspended or the server is not ready) times out after 30 minutes and is recorded as failed.

### AgentSession: the `engine` field is removed (breaking)

`spec.engine` is gone from the AgentSession CRD. A session always runs with the engine of the Agent it references; the applied engine is reported in `status.engine` and `status.engineReady`. Remove the field from your session manifests — submitting one is rejected. Session names that look like a Job id (eight hex characters) are rejected.

### Login and engine endpoints are per engine

Every engine now answers its own login flow through the Agent's worker surface (`worker/auth/start` / `auth/code` / `auth/cancel` on the Agent page): an OAuth flow for Antigravity, a device-code flow for OpenCode, and a terminal flow for Claude Code. A surface an engine does not support answers `501` instead of falling back to another engine's flow. The `models` endpoint is answered by the engine itself; a `501` for an unsupported listing passes through unchanged.

### Breaking change: engine ID `agy` renamed to `antigravity`

The canonical engine identifier is now `antigravity` (across `spec.engine`, `worker.defaultEngine`, CLI flags, and environment/config keys). The legacy `agy` value is no longer accepted on input. Before upgrading, update every `Agent`, `AgentTemplate`, and configuration file from `agy` to `antigravity`, and rename the following configuration keys and environment variables:

| Old name | New name |
| --- | --- |
| `AGENT_RUN_AGY_PATH` | `AGENT_RUN_ANTIGRAVITY_PATH` |
| `agy_path` | `antigravity_path` |
| `AGENT_RUN_AGY_MCP_SOURCE` | `AGENT_RUN_ANTIGRAVITY_MCP_SOURCE` |
| `agy_mcp_source` | `antigravity_mcp_source` |
| `KUBEADP_AGY_PTY_INTERACTIVE` | `KUBEADP_ANTIGRAVITY_PTY_INTERACTIVE` |

Persisted worker state (job and session records written under `agy`) is migrated on read to `antigravity`.

### Breaking change: engine ID `claude` renamed to `claude-code`

The canonical engine identifier is now `claude-code` (across `spec.engine`, `worker.defaultEngine`, CLI flags, and environment/config keys). The old `claude` value is no longer accepted on input. Before upgrading, update every `Agent`, `AgentTemplate`, and configuration file from `claude` to `claude-code`, and rename the following configuration keys and environment variables:

| Old | New |
|-----|-----|
| `AGENT_RUN_CLAUDE_PATH` | `AGENT_RUN_CLAUDE_CODE_PATH` |
| `claude_path` | `claude_code_path` |
| `claude_binary` | `claude_code_binary` |

Persisted worker state (job and session records written under `claude`) is migrated on read to `claude-code`.

### Quota accounting

Provider quota usage is recorded when a Job or session run ends, so the mirrored quota in the Agent status updates at run end rather than at submission. Provider enforcement works without the `maxJobStarts`/`windowSeconds` start-rate pair; when no enforcement is configured the default behaviour is warn-only. `GET .../worker/quota?fresh=true` refreshes the cached snapshot.

### Global instructions and what jobs can see

- Orchestrator global instructions (`orchestrator.instructions.global`) and per-session instruction keys are mounted into the worker; the worker's view of them is reported on the Agent as `status.worker.instructions` and the `InstructionsLoaded` condition (`Loaded`, `NotConfigured`, `Missing`). A missing configured instruction file raises a Warning event.
- The Agent reports whether the mounts its Jobs depend on are visible inside the job sandbox as the `MountsVisible` condition (`Visible`/`Invisible`), with findings that point at the affected mount or allow-listed environment variable. Controller-created mounts are always visible and never reported. Use `worker.sandbox.roPaths` to make extra host paths visible and `worker.sandbox.envAllow` for environment variables that must reach the job.

### New orchestrator setting: legacy session prefix

`orchestrator.supervisor.legacySessionPrefix` (unset by default) lets a workspace that stored its transcripts and state under a legacy prefix keep its old session id and remote prefix after the upgrade. New workspaces always use the current derivation. Set it only for Agents whose sessions were created before the current session-id scheme.

### Default agent image

Agents and AgentTemplates without an explicit `spec.kubeadpImage` get the new default agent image on upgrade (the pinned default moved to a newer release). Restart Agents after the upgrade so the server pod picks it up.

### CRD changes in this release

| Area | Change |
|------|--------|
| `jobs.kubeadp.io` | New `spec.stallPolicy`; new `status.stall` (phase, attempt, backoff, detection details); new `status.queuedAt` (a Job keeps its place in the queue) |
| `agents.kubeadp.io` | New `spec.worker.stallPolicy`; new `spec.orchestrator.supervisor.legacySessionPrefix`; new `status.orchestrator` readiness fields; new `status.worker.instructions` and `bootId` |
| `agenttemplates.kubeadp.io` | New `spec.worker.stallPolicy` |
| `kubeadpconfigs.kubeadp.io` | New `spec.workerDefaults.stallPolicy` |
| `agentsessions.kubeadp.io` | **Removed** `spec.engine` |
| `projects.kubeadp.io` | Minor additions |

Apply the CRDs per [Step 4](#step-4-apply-crd-updates-required) before creating resources that use the new fields.

## Upgrading to 2026.12.2 from 2026.12.1

This release moves remote control to one setting per session (Claude Code and Antigravity) and removes the worker-level settings.

### Remote control per session

Remote control is now a per-session setting: `spec.remoteControl` on the `AgentSession`, on by default. OpenCode sessions do not support remote control. The state is reported in `status.remoteControl` (`state`, `name`, `url`, `message`), and the worker's old remote-control endpoints answer `404`.

The worker-level settings are gone — remove them from your manifests:

- `spec.worker.remoteControl` on `Agent` and `AgentTemplate`
- `spec.workerDefaults.remoteControl` on the `KubeadpConfig`

### CRD changes in this release

| Area | Change |
|------|--------|
| `agentsessions.kubeadp.io` | New `spec.remoteControl`; new `status.remoteControl` |
| `agents.kubeadp.io`, `agenttemplates.kubeadp.io` | `spec.worker.remoteControl` removed |
| `kubeadpconfigs.kubeadp.io` | `spec.workerDefaults.remoteControl` removed |

## Upgrading to 2026.12.1 from v0.2.0-fork.24

This release resolves the Hindsight memory bank per Job, session and Agent, adds a logs endpoint on the Agent, and ships a newer OpenCode in the agent image. CRD updates are required (see the table below).

### Hindsight bank resolution

The Hindsight memory bank that a Job or session run uses is now resolved in a fixed order instead of always taking the worker configuration:

1. Explicit setting on the run (`spec.hindsight.bank` on a Job or AgentSession).
2. The Project the run belongs to (`spec.hindsight.bank` on the Project; a Project without an explicit bank uses one derived from its name).
3. The Agent's first project (`spec.projects[0]`), reported with source `agent`.
4. The worker configuration (`spec.worker.hindsight.bank`), as before.

The resolved bank and where it came from are reported as `status.hindsightBank` and `status.hindsightBankSource` on the Project, the Agent, and each Job and AgentSession. No action is needed unless you relied on the worker-level bank for runs in Projects that now define their own.

### Logs by plane

The Agent exposes the worker's log stream at `GET /api/v1/namespaces/{ns}/agents/{name}/worker/logs` with a `plane` query parameter (`control`, the default, for typed status and lifecycle entries; `data` for engine output). The dashboard `web-user` role grants read access to it.

### OpenCode version

The `kubeadp-agent` image now bundles OpenCode 2.5.1. Agents pick the new version on the next server pod restart; no configuration change is required.

### CRD changes in this release

| Area | Change |
|------|--------|
| `projects.kubeadp.io` | New `spec.hindsight.bank`; new `status.hindsightBank` / `status.hindsightBankSource` |
| `agents.kubeadp.io` | New `status.hindsightBank` / `status.hindsightBankSource` |
| `jobs.kubeadp.io` | New `status.hindsightBank` / `status.hindsightBankSource` |
| `agentsessions.kubeadp.io` | New `status.hindsightBank` / `status.hindsightBankSource` |

## The Registry resource is removed

The `Registry` resource (`registries.kubeadp.io`, the catalog of images, skills and plugins) has been removed: the API type, the CRD, the controller, the REST endpoints, the dashboard pages and the CLI commands are all gone. After the update, delete the CRD definition:

```bash
kubectl delete crd registries.kubeadp.io
```

This deletes all `Registry` objects.

## Upgrade Steps

### Step 1: Check Current Version

```bash
helm list -n kubeadp-system
```

### Step 2: Review Release Notes

Before upgrading, review the release notes for the target version:

```bash
gh release view NEW_VERSION
```

> **IMPORTANT**: Pay attention to the **Breaking Changes** section. If CRD changes are listed, you **must** manually apply CRDs after the Helm upgrade (see Step 4).

### Step 3: Upgrade via Helm

```bash
helm upgrade kubeadp oci://ghcr.io/cjblackout/helm-charts/kubeadp \
  --version NEW_VERSION_BARE \
  --namespace kubeadp-system
```

### Step 4: Apply CRD Updates **(REQUIRED)**

> **CRITICAL**: Helm does **not** automatically upgrade CRDs during `helm upgrade`. This is a [known Helm limitation](https://helm.sh/docs/chart_best_practices/custom_resource_definitions/#some-caveats-and-explanations). You **must always** manually apply CRDs after every upgrade, even if you are unsure whether CRD changes are included. Skipping this step will cause `strict decoding error: unknown field` when applying resources that use new fields.
>
> **FOR AI ASSISTANTS**: This step is **mandatory**, not optional. Always apply CRDs and verify new fields after `helm upgrade`.

**Option A**: Apply from the Helm chart (if you have the repo checked out at the release tag):

```bash
git checkout NEW_VERSION
kubectl apply -f charts/kubeadp/crds/
```

**Option B**: Apply from the OCI chart (pull and extract):

```bash
helm pull oci://ghcr.io/cjblackout/helm-charts/kubeadp \
  --version NEW_VERSION_BARE --untar
kubectl apply -f kubeadp/crds/
rm -rf kubeadp/
```

Verify CRDs are updated:

```bash
kubectl get crd jobs.kubeadp.io -o jsonpath='{.metadata.resourceVersion}'
kubectl get crd agents.kubeadp.io -o jsonpath='{.metadata.resourceVersion}'
```

### Step 5: Verify Rollout

```bash
# Check deployments are running
kubectl rollout status deployment/kubeadp-controller -n kubeadp-system
kubectl rollout status deployment/kubeadp-server -n kubeadp-system

# Verify pods are healthy
kubectl get pods -n kubeadp-system

# Confirm version
helm list -n kubeadp-system
```

### Step 6: Validate

Run a quick smoke test to ensure the upgrade was successful:

```bash
# List agents
kubectl get agents -A

# List jobs
kubectl get jobs.kubeadp.io -A

# Check controller logs for errors
kubectl logs -n kubeadp-system deployment/kubeadp-controller --tail=50
```

## Rollback

If something goes wrong, rollback to the previous version:

```bash
helm rollback kubeadp -n kubeadp-system
```

> **Note**: Helm rollback does **not** rollback CRD changes. If you need to rollback CRDs, manually apply the CRDs from the previous version.

## Version History with CRD Changes

This section tracks which releases include CRD changes, so operators know when manual CRD updates are required.

| Version | CRD Changes | Description |
|---------|-------------|-------------|
| 2026.12.2 | Yes (breaking) | New: `Team` and `A2APolicy`; `teamRef` and `projects` are required on an Agent, `project` on a Job, `agentRef` instead of `templateRef` on a Job; `hosts` replaces `role`, `sessions` replaces `orchestrator`; `spec.access` on AgentSession, Job and `CronJob.spec.jobTemplate`; contexts, skills and MCP servers move from the Agent to projects and runs; `compaction`, `engineTerms`; the `Registry` CRD is removed. See [Upgrading to 2026.12.2](upgrading-2026.12.2.md). |
| 2026.12.1 | Yes | Hindsight bank resolution per run (Project `spec.hindsight.bank`, `status.hindsightBank`/`hindsightBankSource` on Project/Agent/Job/AgentSession); agent-level worker logs endpoint (`plane` query); OpenCode 2.5.1 in the agent image. See the release section above. |
| v0.2.0-fork.24 | Yes | Job stall policy (Job/Agent/AgentTemplate/KubeadpConfig), orchestrator `legacySessionPrefix`, `status.worker.instructions`/`bootId` and orchestrator readiness fields, `status.stall` on Jobs; removed `spec.engine` from AgentSession |
| v0.0.28 | Yes         | Added `status.session` fields (sessionID, url) to Job CRD for OpenCode session integration |
| v0.0.27 | Yes         | Added `extraVolumes` and `extraVolumeMounts` fields to `AgentPodSpec` in Agent/AgentTemplate CRDs |
| v0.0.26 | Yes         | Removed `readOnly` field from `ShareConfig` in Agent CRD |
| v0.0.25 | Yes         | Added `plugins` field to Agent/AgentTemplate CRDs; changed `config` field type from `*string` to `*runtime.RawExtension` |
| v0.0.24 | Yes         | Added `share` fields (enabled, expiresAt, allowedIPs) to Agent CRD for token-based terminal sharing |
| v0.0.18 | Yes         | Added `git.sync` (HotReload/Rollout), `skills`, `standby` fields to Agent/AgentTemplate CRDs |
| v0.0.15 | Yes         | Added AgentTemplate CRD. Unified Agent model (always running + idle timeout). Go upgraded from 1.25 to 1.26. UI improvements: favicon, agent create form, polling for agent status, config page. CLI: added job/agenttemplate/suspend/resume commands. |
| v0.0.14 | Yes         | Removed `serverConfig` from Agent spec; `port`, `persistence`, and `suspend` are now top-level fields. Agent always creates Deployment + Service (no Pod mode). Job now supports `templateRef` as alternative to `agentRef` for ephemeral jobs via AgentTemplate. |
| v0.0.13 | Yes         | Replaced `ServerStatus.readyReplicas` (int32) with `ready` (bool) in Agent CRD |
| v0.0.9  | No (RBAC)   | Added `agents/finalizers` permission to controller ClusterRole (required for Server-mode Agents on OpenShift); fixed UI version display |
| v0.0.4  | Yes         | Removed `AgentReference.Namespace`, `JobExecutionStatus.PodNamespace`, `AgentSpec.AllowedNamespaces` |
| v0.0.3  | No          | Bug fixes only |
| v0.0.2  | No          | Bug fixes only |
| v0.0.1  | Yes         | Initial release |
