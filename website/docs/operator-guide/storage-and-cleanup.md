---
title: Storage and cleanup
description: "Persist Agent workspaces and sessions with PVCs, size volumes accurately, handle full disks, and clean up finished Jobs."
sidebar_position: 9
---

# Storage and cleanup

Agent persistence attaches Kubernetes PVCs so Job records, session transcripts, and Git worktrees survive pod restarts. Without persistence, restarting an Agent pod permanently loses its in-flight Job records (they fail with worker status `lost`), session history, and any unpushed local changes. Pair persistence with finished-Job cleanup in `KubeadpConfig` so old objects do not accumulate in etcd.

## What fills each volume and how to size it

- The **`sessions` volume** stores the worker job database, session transcripts, and the Agent's shared `HOME` (engine sign-in state and package caches). It grows slowly with conversation length and cache usage.
- The **`workspace` volume** stores each Project's Git repository source (`contexts/`), active Job worktrees (`jobs/`), and AgentSession repositories (`sessions/`). It grows fastest with large monorepos, build outputs, and concurrent Jobs.

**Sizing example:** For an Agent with 3 concurrent Jobs on a `1 GiB` repository whose build artifacts take `2 GiB` per worktree: budget `3 × (1 + 2) GiB = 9 GiB` for active worktrees plus `2 GiB` for the repository checkout and headroom — choose **`20Gi`** for `workspace` and **`2Gi`** for `sessions`.

## Enable Agent persistence

Set `deletionPolicy: Retain` on production Agents so deleting the Agent object leaves its PVCs intact for recovery or takeover.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: persistent-agent
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  persistence:
    sessions:
      size: 2Gi
      deletionPolicy: Retain
    workspace:
      size: 20Gi
      deletionPolicy: Retain
```

Check that the PVCs bind with `kubectl get pvc -l kubeadp.io/agent=persistent-agent`. Both claims show `Bound`.

> **Warning:** `deletionPolicy` defaults to `Delete`. Deleting an Agent with `Delete` permanently removes its PVCs and all stored worktrees and session history.

## What to do when a volume is full

1. Delete finished Jobs whose worktrees you no longer need (their workspace folders are cleaned automatically unless annotated `kubeadp.io/retain-worker-job: "true"`).
2. Lower `spec.worker.gcMaxAgeDays` so the worker prunes older finished artifacts on disk sooner.
3. Expand the PVC size in `spec.persistence.<vol>.size` if your `StorageClass` supports volume expansion (`allowVolumeExpansion: true`), and restart the Agent pod if the filesystem does not resize online.

## Common persistence settings

The table below answers when to change each persistence and cleanup setting.

| Setting | Default | Situation to change it |
| --- | --- | --- |
| `persistence.sessions.size` | `1Gi` | Long-running sessions, large transcripts, or heavy package caches fill the default claim. |
| `persistence.workspace.size` | `10Gi` | Large repositories, build caches, or several concurrent worktrees need more disk. |
| `persistence.<vol>.storageClassName` | Cluster default | Workloads need faster SSD storage or a class that supports snapshots and expansion. |
| `persistence.<vol>.deletionPolicy` | `Delete` | Set `Retain` for any Agent whose job history or unpushed branches must survive deletion. |
| `spec.worker.gcMaxAgeDays` | Worker default | Disk usage climbs because finished job artifacts stay on disk too long. |

Per-volume `deletionPolicy` resolves as `agent.<vol> > agent.deletionPolicy > template.<vol> > template.deletionPolicy > Delete`.

## Clean up finished Jobs

Finished Jobs remain in etcd until you configure `KubeadpConfig/cluster` (`spec.cleanup`) or Helm `kubeadpConfig.cleanup`:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: KubeadpConfig
metadata:
  name: cluster
spec:
  cleanup:
    ttlSecondsAfterFinished: 86400
    maxRetainedJobs: 100
```

When both fields are set, TTL runs first and `maxRetainedJobs` counts only Jobs that have not expired yet.

| Setting | Default | Situation to change it |
| --- | --- | --- |
| `spec.cleanup.ttlSecondsAfterFinished` | Unset (disabled) | You want finished Jobs deleted automatically after a fixed age (for example 24 hours). |
| `spec.cleanup.maxRetainedJobs` | Unset (disabled) | You want a hard cap per namespace regardless of how quickly Jobs finish. |

## Limits

- `CronJob.spec.maxRetainedJobs` blocks creating new Jobs at the limit; it does not delete finished Jobs.
- Deleting a `Job` kills and cleans its worker job on disk unless you annotate `kubeadp.io/retain-worker-job: "true"`.

## Related pages

- [Backup and restore](./backup-and-restore.md)
- [Templates and defaults](./templates-and-defaults.md)
- [Workspace layout](../concepts/workspace-layout.md)
