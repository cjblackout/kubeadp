---
title: Upgrade kubeadp
description: "Upgrade kubeadp CRDs and the Helm release safely from the published OCI chart, and follow release-specific guides."
sidebar_position: 17
---

# Upgrade kubeadp

Every kubeadp upgrade applies the target release's CRDs with server-side apply **before** running `helm upgrade`, because Helm never upgrades CRDs on its own. Read the release-specific guide first so removed fields are migrated before the new schema drops them. If you run `helm upgrade` without updating CRDs first, the `preflight` hook stops the upgrade before breaking running Agents.

## Standard upgrade steps

1. Back up your Helm values, kubeadp custom resources, and persistent `sessions` volumes (see [Backup and restore](./backup-and-restore.md)).
2. Complete every pre-upgrade check in the release guide below.
3. Extract and apply the CRDs from the published chart:

   ```bash
   helm show crds oci://ghcr.io/cjblackout/helm-charts/kubeadp --version <VERSION> \
     | kubectl apply --server-side --force-conflicts -f -
   ```

   Each `customresourcedefinition.apiextensions.k8s.io/...` line reports success.

4. Upgrade the Helm release:

   ```bash
   helm upgrade kubeadp oci://ghcr.io/cjblackout/helm-charts/kubeadp \
     --version <VERSION> \
     --namespace kubeadp-system \
     --skip-crds -f values.yaml
   ```

   Helm prints `STATUS: deployed` once the preflight hook passes.

5. Confirm the control plane and active Agents are healthy:

   ```bash
   kubectl rollout status deployment -n kubeadp-system
   kubectl get agents -A
   ```

   All deployments report rolled out, and active Agents show `Ready=True` and `WorkerReachable=True`.

## Release upgrade guides

| Upgrade path | Guide |
| --- | --- |
| `0.2.0-fork.x` to `2026.12.1` | [Upgrade to 2026.12.1](./upgrade-2026.12.1.md) |
| `2026.12.1` to `2026.12.2` | [Upgrade to 2026.12.2](./upgrade-2026.12.2.md) and [Changes in 2026.12.2](./upgrade-2026.12.2-changes.md) |
| `2026.12.3` to `2026.12.4` | [Release notes of 2026.12.4](https://github.com/cjblackout/kubeadp/releases/tag/2026.12.4) |
| `2026.12.2` to `2026.12.4` | [Release notes of 2026.12.3](https://github.com/cjblackout/kubeadp/releases/tag/2026.12.3) with version `2026.12.4` |
| `2026.12.1` to `2026.12.4` | [Upgrade to 2026.12.2](./upgrade-2026.12.2.md) with version `2026.12.4` |

`2026.12.1` is the oldest supported starting version for `2026.12.2` and its hotfixes. Upgrade older installations to `2026.12.1` first.

## Limits

- Helm never upgrades CRDs automatically; always apply CRDs first.
- Keep `hooks.preflight.enabled: true` during upgrades so missing prerequisites fail before workloads roll.

## Related pages

- [Install kubeadp](./install.md)
- [Backup and restore](./backup-and-restore.md)
- [Troubleshooting](./troubleshooting.md)
- [Release notes](https://github.com/cjblackout/kubeadp/releases)
