---
title: Plan a deployment
description: "Check cluster requirements, sizing estimates, namespace layout, and ports before installing kubeadp."
sidebar_position: 1
---

# Plan a deployment

Choose your cluster baseline, component sizing, and namespace layout before installing kubeadp. Separating the control plane from workload namespaces keeps RBAC boundaries clear and makes upgrades predictable. If you skip sizing Agent pods and storage upfront, concurrent builds can hit OOM kills or fill disks quickly.

## Requirements

- Kubernetes cluster v1.28+ with `containerd` (cgroups v2).
- Helm v3.12+ and `kubectl` configured for the cluster.
- A default `StorageClass` supporting dynamic PVC provisioning if you enable Agent persistence for workspaces or sessions.
- Outbound HTTPS access to `ghcr.io` (or a private mirror) for images, plus your model providers and Git hosts.
- No separate database: kubeadp keeps its objects in the Kubernetes API, and each Agent keeps its job and session data on its own volume.
- Optional: cert-manager or your own TLS Secret if you enable `server.tls.secretName`.

## Component sizing

The controller and dashboard server run with small default footprints. Size each Agent pod for its `maxConcurrentJobs`, language toolchains, and repository build size.

The table below answers how much CPU, memory, and disk to budget per component.

| Component | Default requests | Default limits | Sizing guidance |
| --- | --- | --- | --- |
| Controller | `100m` CPU, `128Mi` memory | `500m` CPU, `512Mi` memory | Single active replica via leader election; sufficient for typical clusters. |
| Dashboard and REST server | `100m` CPU, `128Mi` memory | `500m` CPU, `256Mi` memory | Run `server.replicas: 2` behind an Ingress or Gateway for availability. |
| Task-tracker bridge (optional) | `50m` CPU, `64Mi` memory | `200m` CPU, `128Mi` memory | Single replica (`Recreate` strategy). |
| Small Agent (1–2 concurrent Jobs) | `500m` CPU, `1Gi` memory | `2` CPU, `4Gi` memory | `1Gi` sessions PVC, `10Gi` workspace PVC. |
| Build Agent (3–6 concurrent Jobs) | `1`–`2` CPU, `2`–`4Gi` memory | `4`–`8` CPU, `8`–`16Gi` memory | `2Gi` sessions PVC, `20`–`50Gi` workspace PVC. |

Use a dedicated `StorageClass` with fast local or SSD-backed volumes for build Agents so Git worktrees and dependency caches stay responsive.

## Namespace layout

Place the control plane in `kubeadp-system` and keep user workloads in team namespaces:

The table below answers which resources belong in each namespace.

| Namespace | Contents |
| --- | --- |
| `kubeadp-system` | Controller, server, admission webhook Secret, optional tracker bridge, and Secrets referenced by `KubeadpConfig`. |
| `<team>` (for example `platform`) | `Team`, `Project`, `AgentTemplate`, `Agent`, `AgentSession`, `Job`, `CronJob`, `A2APolicy`, and provider or Git Secrets. |

`KubeadpConfig` is cluster-scoped and must be named `cluster`.

## Ports

The table below answers which ports kubeadp uses inside the cluster.

| Port | Component | Purpose |
| --- | --- | --- |
| `2746` | Server | Dashboard UI and REST API (HTTP, or HTTPS when `server.tls.secretName` is set). |
| `4096` | Agent | Default worker and session API inside the cluster (`spec.port`). |
| `8090` | Tracker bridge | Incoming webhook listener when `tracker.enabled: true`. |
| `9443` | Controller | Provider-quota admission webhook server (certificate rotated automatically). |

## Related pages

- [Install kubeadp](./install.md)
- [Storage and cleanup](./storage-and-cleanup.md)
- [Backup and restore](./backup-and-restore.md)
- [Network](./network.md)
- [Helm values reference](../reference/helm-values.md)
