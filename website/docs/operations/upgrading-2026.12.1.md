---
sidebar_position: 2
title: Upgrade 2026.12.1
description: How to upgrade kubeadp from 0.2.0-fork.x to 2026.12.1, and how to roll back or uninstall.
---

# Upgrading to 2026.12.1

This guide covers upgrading kubeadp from `0.2.0-fork.x` to `2026.12.1`, rolling back, and uninstalling.

## Order of steps

Follow these steps in order. The chart's `preflight` hook (`kubeadp preflight`) enforces steps 1 and 2 before `helm upgrade` proceeds.

### 1. Apply 2026.12.1 CRDs

Helm does not upgrade CRDs automatically. Apply the 2026.12.1 CRDs (including `teams.kubeadp.io`, `a2apolicies.kubeadp.io`, and the updated `agents.kubeadp.io` schema with `spec.teamRef`) before running `helm upgrade`:

```bash
kubectl apply --server-side -f charts/kubeadp/crds/
```

### 2. Create `Team` Resources and Set `Agent.spec.teamRef` (`peerGroup` Removed)

`Agent.spec.peerGroup` has been removed in `2026.12.1` and replaced by `Team` resources and `Agent.spec.teamRef`:

- Create a `Team` resource in each namespace where `Agent`s live.
- Set `spec.teamRef.name` on every `Agent` to reference its `Team`.
- Remove any `spec.peerGroup` field from `Agent` manifests.

If any `Agent` lacks `spec.teamRef` or references a missing `Team`, the `preflight` hook will fail the `helm upgrade` with a list of offending `Agent`s before any controller changes are applied.

### 3. Upgrade Operator and Agent Images Together

Upgrade the Helm release (operator + server) and all `kubeadp-agent` images together, including any standalone `kubeadp-agent worker` deployments:

- `agent-run` has been renamed to `kubeadp-cli` inside `kubeadp-agent` images.
- Update `Agent.spec.kubeadpImage` (and any standalone `kubeadp-agent worker` pods) to `2026.12.1` alongside the Helm chart upgrade:

```bash
helm upgrade kubeadp oci://ghcr.io/cjblackout/helm-charts/kubeadp \
  --version 2026.12.1 \
  --namespace kubeadp-system
```

### 4. Restart Running Jobs

Jobs started by `0.2.0-fork.x` workers may not carry `2026.12.1` worker state. Allow in-flight jobs to finish or restart them after the operator and agent pods are healthy.

## Removed features and migration

`2026.12.1` removes several older agent-to-agent mechanisms. Migrate before or right after upgrading:

- **Jobsets are removed.** `Job.spec.jobset`, the `--jobset` worker option, and the jobset root keys and secrets no longer exist. Any manifest that sets `spec.jobset` will be rejected by the updated schema: delete the field and rely on the A2A policy and per-Job ServiceAccounts instead.
- **Team shared-secret rotation and token epochs are removed.** Teams no longer share a rotating group Secret with a token epoch. The operator generates the `team-<team>` policy from the `Team` resource instead; members authenticate with their own mesh tokens.
- **The A2A policy fields `skills` and `rateLimit` are removed.** A2APolicy objects now hold only rules with `from`, `to`, `actions`, `when` and `ttl`. Remove any `skills` or `rateLimit` keys from existing policy manifests.
- **`peerGroup`-based trust is removed.** Trust between Agents is now expressed exclusively through `Team` membership and the `A2APolicy` rules (`team-<name>` and the lineage policies the operator generates). See step 2 above for the `peerGroup` to `Team` / `spec.teamRef` migration.

The A2APolicy CRD has no default that would allow traffic between unrelated Agents: after the upgrade, give every pair the rules it needs under the new model (see [A2A policy](../reference/a2apolicy.md)).

## Rollback

Rolling back directly from `2026.12.1` to `0.2.0-fork.24` via `helm rollback` is **not** automatically safe because `0.2.0-fork.24` expects `peerGroup` and does not understand `Team` / `A2APolicy` CRDs or `kubeadp-cli`.

If you must roll back to `0.2.0-fork.24`:

1. Restore `Agent.spec.kubeadpImage` (and any standalone workers) to the `0.2.0-fork.24` image.
2. Restore `Agent.spec.peerGroup` if your agents relied on it.
3. Run `helm rollback kubeadp <revision> -n kubeadp-system --no-hooks` (to skip the `2026.12.1` pre-upgrade hook).

## Uninstall

The chart's `pre-delete` hook (`kubeadp pre-delete`) runs before `helm uninstall` removes the controller. It strips `kubeadp.io/worker-job` (and any other `kubeadp.io/` operator finalizers) from `Job` resources so deletion does not hang once the operator is gone.

- **CRDs and custom resources are never deleted** by `pre-delete` or `helm uninstall`.
- To also remove CRDs after uninstalling:

```bash
helm uninstall kubeadp -n kubeadp-system
kubectl delete -f charts/kubeadp/crds/
```
