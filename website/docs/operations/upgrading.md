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

## Migrating from the kubeopencode.io releases (fork.14 to fork.21) to kubeadp.io (breaking)

This release renames every public name from `kubeopencode` to `kubeadp`. The old and the new API group do not share objects: a cluster cannot be upgraded in place with `helm upgrade`. Run the two releases side by side and move the objects over.

| Old | New |
|-----|-----|
| API group `kubeopencode.io` | `kubeadp.io` |
| Kind `KubeOpenCodeConfig` (resource `kubeopencodeconfigs`) | `KubeadpConfig` (`kubeadpconfigs`) |
| Namespace `kubeopencode-system`, release `kubeopencode` | `kubeadp-system`, release `kubeadp` |
| Labels, annotations, finalizers `kubeopencode.io/...` (`stop`, `retry`, `retry-prompt`, `worker-job`, `retain-worker-job`) | `kubeadp.io/...` |
| Images `ghcr.io/kubeopencode/kubeopencode`, `...-agent-devbox` | `ghcr.io/cjblackout/kubeadp`, `ghcr.io/cjblackout/kubeadp-devbox` (the agent image stays `ghcr.io/cjblackout/kubeadp-agent`) |
| ClusterRoles `kubeopencode-*` | `kubeadp-*` (bind your users and OIDC groups again) |
| Helm values `kubeopencodeConfig` | `kubeadpConfig` |

Steps:

1. **Back up** every object: `kubectl get agents,agenttemplates,jobs,cronjobs,agentsessions,registries -A -o yaml` for the group `kubeopencode.io`, and `kubeopencodeconfigs`.
2. **Convert the manifests** you keep in Git: replace `kubeopencode.io` by `kubeadp.io`, `KubeOpenCodeConfig` by `KubeadpConfig`, `kubeopencode-system` by `kubeadp-system`. Finished Jobs are history and need no migration.
3. **Install the new release next to the old one**: apply the CRDs of this release (`charts/kubeadp/crds`) and `helm install kubeadp charts/kubeadp -n kubeadp-system --create-namespace` with your values (rename the `kubeopencodeConfig` key; set `server.trustedProxyCIDRs` and the OIDC settings as before). Both controllers can run at the same time because they watch different groups.
4. **Recreate the Agents first** (same names, so persistent volumes with the same names are reused), then AgentTemplates, Registries and CronJobs. Wait until the Agents are `Ready`; run a small Job on each to check.
5. **Cut over**: stop running Jobs of the old group (annotate `kubeopencode.io/stop=true`; add `kubeopencode.io/retain-worker-job: "true"` to keep a worker job's results), delete the old Agents, uninstall the old release, then delete the old CRDs. Do not delete the old CRDs before the old Agents are gone: their finalizers need the old controller.
6. Point the deployment repository (ArgoCD apps) at the new chart, CRDs and the agent image of this release, and rotate any Git token an Agent held on a release before the sandbox environment fix (see Security).

Roll back by keeping the old release running until step 5; nothing in steps 1 to 4 changes the old objects.

## Notes for upgrades from fork.14 and fork.15

- **System image pin.** The `job-submit` pod and the init containers use `KubeadpConfig.spec.systemImage` (the chart sets it from `kubeadpConfig.systemImage.image`; empty means the operator image). If it is pinned to an older release, new Job options fail inside the submit pod (for example `unknown flag: --model` from a fork.13 pin). Bump the pin together with the operator, or leave it empty.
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
   `podSpec.extraEnv` and add the variable *name* to `worker.sandbox.envAllow`.

See [Agent Configuration → Job Sandbox Visibility](../features/agent-configuration.md).
The upgrade itself is otherwise unchanged.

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
kubectl get jobs -A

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
