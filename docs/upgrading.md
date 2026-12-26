# Upgrade SOP (Standard Operating Procedure)

This document describes how to upgrade kubeadp on an existing cluster.

## Per-run credentials

`Project.spec.credentials` is no longer mounted into every attached Agent pod. Instead, project credentials are delivered only to runs (Jobs and AgentSessions) of that Project, alongside any `spec.credentials` declared on the Job, CronJob template, or AgentSession itself. They are stored in the daemon's private per-run tmpfs directory (`0700`/`0600`), never in the workspace, state database, logs, status, or events, and are renewed when the Secret changes without restarting the Agent pod.

### If a Project used a refused env name or mount path

- **Reserved environment variable names** (for example `PATH`, `HOME`, `LD_*`, `KUBEADP_*`, `AGENT_RUN_*`, `NODE_OPTIONS`, `GIT_CONFIG_*`, or engine provider keys such as `ANTHROPIC_API_KEY` / `OPENAI_API_KEY`): move engine sign-in and provider keys to `Agent.spec.credentials` (or `AgentTemplate.spec.credentials`), or rename application variables to non-reserved names. `AWS_*` variables remain allowed for Terraform and AWS CLI runs.
- **Disallowed `mountPath` values**: only paths strictly below `/etc/ssl/certs`, `/etc/kubeadp-run`, `/run/secrets`, `/home/agent/.ssh`, `/home/agent/.config`, `/home/agent/.docker`, `/home/agent/.kube`, `/home/agent/.aws`, or `/home/agent/.gnupg` are accepted, with no `..` traversal or symlink escapes. Update any Project credential pointing elsewhere to one of these roots.
- **Binary Secrets**: non-UTF-8 values and values containing NUL bytes cannot be exposed as environment variables; expose them with `mountPath` instead.

`Agent.spec.credentials` and `AgentTemplate.spec.credentials` remain supported for engine sign-in and provider keys. Git tokens used by `repo-sync` remain with `repo-sync`.

## Moved Run Settings (Grants, Contexts, Skills, MCP Servers, Instructions)

Precedence order everywhere: `Job` / `AgentSession` > `Project` > `Agent` > `KubeadpConfig`. Effective values and their origins are reported in `status.effective` on `Job` and `AgentSession`.

| Old field | New place | Example |
|---|---|---|
| `Agent.spec.worker.sandbox.envAllow` / `AgentTemplate.spec.worker.sandbox.envAllow` / `KubeadpConfig.spec.workerDefaults.sandbox.envAllow` | `Project.spec.grants.env`, `Job.spec.grants.env`, `AgentSession.spec.grants.env` | `grants: { env: ["MY_FLAG"] }` |
| `Agent.spec.worker.sandbox.roPaths` / `AgentTemplate.spec.worker.sandbox.roPaths` / `KubeadpConfig.spec.workerDefaults.sandbox.roPaths` | `Project.spec.grants.roPaths`, `Job.spec.grants.roPaths`, `AgentSession.spec.grants.roPaths` | `grants: { roPaths: ["/opt/shared"] }` |
| `Agent.spec.sessions.instructions.sessionsFrom` / `AgentTemplate.spec.sessions.instructions.sessionsFrom` | `Project.spec.instructions`, `AgentSession.spec.instructions`, `Job.spec.instructions` (joined in order: agent, project, run) | `instructions: { name: "proj-inst", key: "rules.md" }` |
| `Agent.spec.contexts` / `AgentTemplate.spec.contexts` (target move) | `Project.spec.contexts`, `AgentSession.spec.contexts`, `Job.spec.contexts` | `contexts: [{ name: "notes", type: "Text", text: "Always run checks." }]` |
| `Agent.spec.skills` / `AgentTemplate.spec.skills` (target move) | `Project.spec.skills`, `AgentSession.spec.skills`, `Job.spec.skills` | `skills: [{ name: "lint", git: { repository: "https://example.com/skills.git" } }]` |
| `Agent.spec.mcpServers` / `AgentTemplate.spec.mcpServers` (target move) | `Project.spec.mcpServers`, `AgentSession.spec.mcpServers`, `Job.spec.mcpServers` | `mcpServers: [{ name: "fs", package: "@modelcontextprotocol/server-filesystem", args: ["/workspace"] }]` |

### Find objects still using removed fields

Run this command to list any `Agent` or `AgentTemplate` objects across all namespaces that still declare `contexts`, `skills`, `mcpServers`, `worker.sandbox`, or `instructions.sessionsFrom`:

```bash
kubectl get agents.kubeadp.io,agenttemplates.kubeadp.io -A -o json | jq -r '
  .items[] |
  [
    (.kind),
    (.metadata.namespace + "/" + .metadata.name),
    ([
      (if (.spec.contexts // [] | length) > 0 then "contexts" else empty end),
      (if (.spec.skills // [] | length) > 0 then "skills" else empty end),
      (if (.spec.mcpServers // [] | length) > 0 then "mcpServers" else empty end),
      (if .spec.worker.sandbox != null then "worker.sandbox" else empty end),
      (if .spec.sessions.instructions.sessionsFrom != null then "sessions.instructions.sessionsFrom" else empty end),
      (if .spec.orchestrator.instructions.sessionsFrom != null then "orchestrator.instructions.sessionsFrom" else empty end)
    ] | join(","))
  ] | select(.[2] != "") | @tsv
'
```

## Prerequisites

- `helm` CLI installed
- `kubectl` or `oc` CLI with cluster admin access
- Access to the target cluster (`kubeadp-system` namespace)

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

### Step 4: Apply CRD Updates (REQUIRED)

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
| 2026.12.2 | Yes | Conversation compaction before a retry, on by default: a job is compacted before it is restarted, unless a retry passes `compact: false`, or `beforeRetry: false` is set on the job or Agent (or via the `kubeadp.io/retry-compact=false` annotation); a retry whose compaction fails does not start. See the release section in [Upgrading](../website/docs/operations/upgrading.md). |
| 2026.12.1 | Yes | Hindsight bank resolution per run (Project `spec.hindsight.bank`, `status.hindsightBank`/`hindsightBankSource` on Project/Agent/Job/AgentSession); agent-level worker logs endpoint (`plane` query); OpenCode 2.5.1 in the agent image. See the release section in [Upgrading](../website/docs/operations/upgrading.md). |
| v0.2.0-fork.24 | Yes | Job stall policy (Job/Agent/AgentTemplate/KubeadpConfig), orchestrator `legacySessionPrefix`, `status.worker.instructions`/`bootId` and orchestrator readiness fields, `status.stall` on Jobs; removed `spec.engine` from AgentSession; new `projects/` workspace layout in which every Agent names at least one project and a Project without repositories gets an empty repository named after it. See the release section in [Upgrading](../website/docs/operations/upgrading.md#upgrading-to-v020-fork24-from-v020-fork23). |
| v0.2.0-fork.8 | Yes (breaking) | `Task` became `Job` and `CronTask` became `CronJob` (kinds, REST, RBAC resources, labels, metrics, field names); Jobs gain `spec.attach`, `spec.actionRequests` and the worker start options, and `status.jobId`, `status.worker`, `status.actions`; Agents gain `spec.role` (`worker`/`orchestrator`), `spec.orchestrator`, `spec.worker`; `AgentSession` and `Registry` CRDs; Git sync uses `repo-sync` instead of `git-sync`. See the migration guide in [Upgrading](../website/docs/operations/upgrading.md). |
| v0.2.0  | Yes         | Added optional `kubeadpImage` field to Agent/AgentTemplate CRDs. Agent server Pods now run `kubeadp-agent worker` and Job Pods submit jobs through its API instead of using the opencode server API; `attachImage` is deprecated and unused. Update the CRDs before upgrading. |
| v0.1.9  | Yes         | Added optional `annotations` field to `AgentPodSpec` in Agent/AgentTemplate CRDs for pod template annotations (e.g., ConfigMap/Secret checksums to trigger rollouts, annotation-based tooling integration) |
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
