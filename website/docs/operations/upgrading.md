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
- Access to the target cluster (`kubeopencode-system` namespace)

## Migrating from Task and CronTask to Job and CronJob (breaking)

Releases from `v0.2.0-fork.8` on rename the `Task` kind to `Job` and `CronTask` to `CronJob` (same API group, `kubeopencode.io/v1alpha1`). Plan this as a migration, not a routine upgrade:

> **Installing the new CRDs does not touch your old Tasks, but deleting the old CRDs (`tasks.kubeopencode.io`, `crontasks.kubeopencode.io`) deletes every Task and CronTask.** The new controller does not watch the old kinds.

1. **Let running Tasks finish** and export what you need to keep: `kubectl get tasks,crontasks -A -o yaml > old-tasks.yaml`. A finished Task keeps its result only in its pod logs and its Agent's worker storage.
2. **Convert your manifests** (GitOps repositories, Helm charts, instruction files that tell agents to submit Tasks):

   | Before | After |
   |--------|-------|
   | `kind: Task`, `kind: CronTask` | `kind: Job`, `kind: CronJob` |
   | CronTask `spec.taskTemplate` | CronJob `spec.jobTemplate` |
   | Agent/Template `maxConcurrentTasks` | `maxConcurrentJobs` |
   | CronTask/Config `maxRetainedTasks`, quota `maxTaskStarts`, Config `taskDefaults` | `maxRetainedJobs`, `maxJobStarts`, `jobDefaults` |
   | label `kubeopencode.io/crontask` | `kubeopencode.io/cronjob` |
   | short names `tk`, `ct` | `kj`, `kcj` (`kubeoc` keeps the alias `ct` for cronjobs) |
   | REST `/api/v1/.../tasks`, `/crontasks` | `/jobs`, `/cronjobs` |
   | RBAC resources `tasks`, `crontasks` (and `tasks/status`, `tasks/finalizers`) | `jobs`, `cronjobs`, ... plus per-capability subresources (`jobs/kill`, ...), see [Security](../security.md#rest-api-authorization-matrix) |
   | Metrics `kubeopencode_tasks_total`, `kubeopencode_task_duration_seconds` | `kubeopencode_jobs_total`, `kubeopencode_job_duration_seconds` |
   | `kubeopencode task-submit`, `/workspace/task.md` | `kubeopencode job-submit`, `/workspace/job.md` |

   Fields keep their meaning; `status.session` stays, and Jobs add `status.jobId` and `status.worker` (see [Job actions](../features/job-actions.md)).
3. **Install the new release and its CRDs** (Step 3 and 4 below). Apply the CRDs with `kubectl apply --server-side -f charts/kubeadp/crds/`; the old CRDs stay in place until you delete them.
4. **Apply the converted manifests**, check the new Jobs, then delete the old CRDs with `kubectl delete crd tasks.kubeopencode.io crontasks.kubeopencode.io`.
5. **Agents.** The Agent server pod now runs `kubeadp-agent worker`; Git contexts are synced by the `repo-sync` sidecar (the `git-sync` container is gone, `podSpec.systemContainers.gitSync` became `repoSync`); `agentImage` and `attachImage` are ignored. **Enable `persistence` (`sessions` and `workspace`)** on Agents whose jobs must survive a pod restart: the worker keeps job records on the `sessions` volume, and without it a restart makes every Job `lost`.
6. **Chart values.** The dashboard Service port and the server port are separate (`server.service.port`, `server.containerPort`); a server-only release is possible with `controller.enabled=false` and `server.service.name`; OIDC login is configured under `server.auth.oidc`; example ClusterRoles come with `rbac.examples.enabled`.

## Notes for upgrades from fork.14 and fork.15

- **System image pin.** The `job-submit` pod and the init containers use `KubeadpConfig.spec.systemImage` (the chart sets it from `kubeadpConfig.systemImage.image`; empty means the operator image). If it is pinned to an older release, new Job options fail inside the submit pod (for example `unknown flag: --model` from a fork.13 pin). Bump the pin together with the operator, or leave it empty.
- **Client IP behind a proxy.** The server no longer trusts `X-Forwarded-For` / `True-Client-IP` from anyone. Set `server.trustedProxyCIDRs` (`--trusted-proxy-cidrs`) to the addresses of your ingress or gateway, otherwise every request, including share-link `allowedIPs` checks and rate limits, sees the proxy address.
- **Pod hardening.** The controller and server containers now run with `readOnlyRootFilesystem: true` and the `RuntimeDefault` seccomp profile (override in `controller.securityContext`, `controller.podSecurityContext`, `server.securityContext`, `server.podSecurityContext`).
- **RBAC.** `web-user` gains `jobs/resume` and `jobs/unrevert` and can only read the cluster configuration; the controller role no longer lists the legacy CRDs.
- **Agent image.** Jobs no longer see the Git credentials or the secret file paths in their environment (see [Security](../security.md)); rotate Git tokens that were configured on Agents before this release.

## Upgrade Steps

### Step 1: Check Current Version

```bash
helm list -n kubeopencode-system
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
  --namespace kubeopencode-system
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
kubectl apply -f kubeopencode/crds/
rm -rf kubeopencode/
```

Verify CRDs are updated:

```bash
kubectl get crd jobs.kubeopencode.io -o jsonpath='{.metadata.resourceVersion}'
kubectl get crd agents.kubeopencode.io -o jsonpath='{.metadata.resourceVersion}'
```

### Step 5: Verify Rollout

```bash
# Check deployments are running
kubectl rollout status deployment/kubeadp-controller -n kubeopencode-system
kubectl rollout status deployment/kubeadp-server -n kubeopencode-system

# Verify pods are healthy
kubectl get pods -n kubeopencode-system

# Confirm version
helm list -n kubeopencode-system
```

### Step 6: Validate

Run a quick smoke test to ensure the upgrade was successful:

```bash
# List agents
kubectl get agents -A

# List jobs
kubectl get jobs -A

# Check controller logs for errors
kubectl logs -n kubeopencode-system deployment/kubeadp-controller --tail=50
```

## Rollback

If something goes wrong, rollback to the previous version:

```bash
helm rollback kubeopencode -n kubeopencode-system
```

> **Note**: Helm rollback does **not** rollback CRD changes. If you need to rollback CRDs, manually apply the CRDs from the previous version.

## Version History with CRD Changes

This section tracks which releases include CRD changes, so operators know when manual CRD updates are required.

| Version | CRD Changes | Description |
|---------|-------------|-------------|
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
