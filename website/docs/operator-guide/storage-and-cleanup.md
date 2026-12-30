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
3. Raise `spec.persistence.<vol>.size` if your `StorageClass` supports volume expansion, or move to a new claim manually if it does not (see below).

## Expand or replace a volume

What happens when you change `spec.persistence.<vol>.size` depends on the claim and its `StorageClass`:

| Case | Controller behavior | Condition on Agent |
| --- | --- | --- |
| Larger size, claim is `Bound`, `StorageClass` has `allowVolumeExpansion: true` | Patches only `spec.resources.requests.storage` on the claim (for both `Delete` and `Retain` policies). Never deletes or recreates the claim. | `StorageExpansion=True` (`Resizing` while `status.capacity` is smaller than the request, then `FileSystemResizePending` if the filesystem needs a restart). Removed once `status.capacity` reaches the wanted size and no resize is pending. |
| `StorageClass` has `allowVolumeExpansion: false` or unset | Leaves the claim unchanged and emits one Warning event. | `StorageExpansion=False` (`ExpansionNotAllowed`) naming the claim, current size, wanted size, class, and remedy. |
| `StorageClass` is missing or unset on the claim | Leaves the claim unchanged and emits one Warning event. | `StorageExpansion=False` (`StorageClassNotFound`) naming the claim, sizes, class, and remedy. |
| API server refuses the patch (quota, policy, driver) or reading the `StorageClass` (`Forbidden`) | Leaves the claim unchanged, continues reconciling the Agent, and backs off for 5 minutes before retrying. | `StorageExpansion=False` (`ExpansionFailed`) with the API server message, claim, and remedy. |
| Wanted size is smaller than the claim size | Leaves the claim unchanged (Kubernetes cannot shrink claims) and emits one Warning event. | `StorageExpansion=False` (`ShrinkNotSupported`). |
| Claim is not yet `Bound` | Leaves the claim unchanged until it binds and emits one Warning event. | `StorageExpansion=False` (`ClaimNotBound`). |

When a claim reports `FileSystemResizePending`, the controller restarts the Agent pod through the normal update hold (`UpdatePending`) so running Jobs are not interrupted. Online expansion completes without restarting the pod.

`StorageBounded` compares actual disk usage against the real claim size (`status.capacity`, falling back to `spec.resources.requests`), not against `spec.persistence.<vol>.size`.

### Move to a new claim manually (when expansion is impossible)

Kubernetes cannot rename a PVC, and the controller only manages claims that carry the Agent's labels:

```yaml
labels:
  app.kubernetes.io/name: kubeadp-server
  app.kubernetes.io/instance: <agent>
  app.kubernetes.io/component: server
  app.kubernetes.io/managed-by: kubeadp
  kubeadp.io/agent: <agent>
```

For a `StorageClass` without `allowVolumeExpansion: true` (or when shrinking a volume), replace the claim in place with this sequence. Set your values once:

```bash
export NS=<namespace>
export AGENT=<agent>
export VOL=workspace          # or sessions
export OLD_PVC="${AGENT}-server-${VOL}"
export TMP_PVC="${OLD_PVC}-tmp"
export NEW_SIZE=20Gi
export NEW_SC=<storage-class>
```

1. **Retain and suspend the Agent** so the existing claim is kept and nothing writes to it:
   ```bash
   kubectl -n "$NS" patch agent "$AGENT" --type=merge -p \
     "{\"spec\":{\"suspend\":true,\"persistence\":{\"${VOL}\":{\"deletionPolicy\":\"Retain\"}}}}"
   kubectl -n "$NS" wait --for=delete pod -l "kubeadp.io/agent=${AGENT}" --timeout=120s
   ```

2. **Create a temporary claim** with the new size and storage class:
   ```bash
   kubectl -n "$NS" apply -f - <<EOF
   apiVersion: v1
   kind: PersistentVolumeClaim
   metadata:
     name: ${TMP_PVC}
   spec:
     accessModes: [ReadWriteOnce]
     storageClassName: ${NEW_SC}
     resources:
       requests:
         storage: ${NEW_SIZE}
   EOF
   ```

3. **Start a helper pod and copy the old claim to the temporary claim**:
   ```bash
   kubectl -n "$NS" run pvc-copy-out --restart=Never --image=alpine:3.20 \
     --overrides="{
       \"spec\": {
         \"containers\": [{
           \"name\": \"copy\",
           \"image\": \"alpine:3.20\",
           \"command\": [\"sh\", \"-c\", \"cp -a /old/. /tmp-pvc/ && ls -la /tmp-pvc\"],
           \"volumeMounts\": [
             {\"name\": \"old\", \"mountPath\": \"/old\", \"readOnly\": true},
             {\"name\": \"tmp\", \"mountPath\": \"/tmp-pvc\"}
           ]
         }],
         \"volumes\": [
           {\"name\": \"old\", \"persistentVolumeClaim\": {\"claimName\": \"${OLD_PVC}\", \"readOnly\": true}},
           {\"name\": \"tmp\", \"persistentVolumeClaim\": {\"claimName\": \"${TMP_PVC}\"}}
         ]
       }
     }"
   kubectl -n "$NS" wait --for=jsonpath='{.status.phase}'=Succeeded pod/pvc-copy-out --timeout=600s
   kubectl -n "$NS" delete pod pvc-copy-out
   ```

4. **Back up before deleting the old claim.** The next step permanently deletes `${OLD_PVC}` and its underlying volume (unless your `StorageClass` uses `reclaimPolicy: Retain`). Verify that the copy into `${TMP_PVC}` completed cleanly and take an external backup if the data is irreplaceable.

5. **Delete the old claim and create the new claim with the original name and the Agent's labels**:
   ```bash
   kubectl -n "$NS" delete pvc "$OLD_PVC"
   kubectl -n "$NS" apply -f - <<EOF
   apiVersion: v1
   kind: PersistentVolumeClaim
   metadata:
     name: ${OLD_PVC}
     labels:
       app.kubernetes.io/name: kubeadp-server
       app.kubernetes.io/instance: ${AGENT}
       app.kubernetes.io/component: server
       app.kubernetes.io/managed-by: kubeadp
       kubeadp.io/agent: ${AGENT}
   spec:
     accessModes: [ReadWriteOnce]
     storageClassName: ${NEW_SC}
     resources:
       requests:
         storage: ${NEW_SIZE}
   EOF
   ```

6. **Copy the data back from the temporary claim into the new claim**:
   ```bash
   kubectl -n "$NS" run pvc-copy-in --restart=Never --image=alpine:3.20 \
     --overrides="{
       \"spec\": {
         \"containers\": [{
           \"name\": \"copy\",
           \"image\": \"alpine:3.20\",
           \"command\": [\"sh\", \"-c\", \"cp -a /tmp-pvc/. /new/ && ls -la /new\"],
           \"volumeMounts\": [
             {\"name\": \"tmp\", \"mountPath\": \"/tmp-pvc\", \"readOnly\": true},
             {\"name\": \"new\", \"mountPath\": \"/new\"}
           ]
         }],
         \"volumes\": [
           {\"name\": \"tmp\", \"persistentVolumeClaim\": {\"claimName\": \"${TMP_PVC}\", \"readOnly\": true}},
           {\"name\": \"new\", \"persistentVolumeClaim\": {\"claimName\": \"${OLD_PVC}\"}}
         ]
       }
     }"
   kubectl -n "$NS" wait --for=jsonpath='{.status.phase}'=Succeeded pod/pvc-copy-in --timeout=600s
   kubectl -n "$NS" delete pod pvc-copy-in
   ```

7. **Verify the copied data and resume the Agent**:
   ```bash
   kubectl -n "$NS" patch agent "$AGENT" --type=merge -p \
     "{\"spec\":{\"suspend\":false,\"persistence\":{\"${VOL}\":{\"size\":\"${NEW_SIZE}\",\"storageClassName\":\"${NEW_SC}\"}}}}"
   kubectl -n "$NS" get pvc "$OLD_PVC"
   kubectl -n "$NS" get agent "$AGENT" -o jsonpath='{.status.conditions[?(@.type=="StorageExpansion")]}'
   ```
   Confirm the Agent pod reaches `Running`, the files are intact, and `StorageExpansion` is cleared.

8. **Clean up the temporary claim** (and restore `deletionPolicy: Delete` only if you do not want the claim retained on future Agent deletion):
   ```bash
   kubectl -n "$NS" delete pvc "$TMP_PVC"
   ```

## Common persistence settings

| Setting | Default | Situation to change it |
| --- | --- | --- |
| `persistence.sessions.size` | `1Gi` | Long-running sessions, large transcripts, or heavy package caches fill the default claim. |
| `persistence.workspace.size` | `10Gi` | Large repositories, build caches, or several concurrent worktrees need more disk. |
| `persistence.<vol>.storageClassName` | Cluster default | Workloads need faster SSD storage or a class that supports snapshots and expansion. |
| `persistence.<vol>.deletionPolicy` | `Delete` | Set `Retain` for any Agent whose job history or unpushed branches must survive deletion. |
| `spec.worker.gcMaxAgeDays` | `14` days (`0` disables automatic cleanup) | Disk usage climbs because finished job artifacts stay on disk too long. |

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
