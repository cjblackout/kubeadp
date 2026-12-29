---
title: Backup and restore
description: "Protect Agent PVCs, kubeadp custom resources, and Secrets, and restore them after deletion or cluster loss."
---

# Backup and restore

kubeadp stores cluster state in Kubernetes custom resources and Secrets, and stores Agent job records, session transcripts, and worktrees on optional persistent volumes. Back up both before upgrades or cluster migrations. If you rely on ephemeral volumes and delete or restart an Agent pod, running and historical Job records on that Agent are lost.

## What to back up

Use `deletionPolicy: Retain` on production Agents so deleting an Agent object keeps its PVCs in the cluster.

| Asset | Contents | Backup method |
| --- | --- | --- |
| Custom resources (`KubeadpConfig`, `Team`, `Project`, `AgentTemplate`, `Agent`, `AgentSession`, `CronJob`, `A2APolicy`) | Desired configuration and policies | Export YAML with `kubectl get` or store source manifests in GitOps. |
| Finished `Job` objects (`jobs.kubeadp.io`) | Prompt, conditions, action history, and status metadata | Usually skip (recreate from `CronJob` or Git). Export them only if you need an audit trail of past prompts and outcomes; without them you lose the Kubernetes `Job` record while the `sessions` PVC still holds the worker database and transcripts until garbage-collected. |
| Secrets (provider keys, Git PATs, OIDC cookie/client secrets, TLS secrets) | Credentials and signing keys | Back up with your secret manager (for example External Secrets Operator) or encrypted cluster backups. |
| `sessions` PVC | Worker job database, session transcripts, and agent `HOME` | Volume snapshot or Velero PVC backup. |
| `workspace` PVC | Cloned repositories and worktrees | Volume snapshot or re-clone from Git remotes if branches are pushed. |

## Export kubeadp resources

1. Export cluster-scoped configuration and namespaced resources:

   ```bash
   kubectl get kubeadpconfig cluster -o yaml > kubeadpconfig.yaml
   kubectl get teams,projects,agenttemplates,agents,agentsessions,cronjobs.kubeadp.io,a2apolicies -n platform -o yaml > platform-kubeadp.yaml
   ```

   Always spell `cronjobs.kubeadp.io` (and `jobs.kubeadp.io` if you export Jobs); bare `cronjobs` returns Kubernetes `batch/v1` CronJobs and misses kubeadp's. Both files contain the current specs; verify neither is empty before storing them.

2. Back up your Helm values file separately alongside the target chart version.

## Restore an Agent with retained PVCs

When an Agent is recreated with the same name and namespace, the controller automatically reattaches existing retained PVCs whose names match.

1. Restore any required `Secret`, `Team`, and `Project` manifests first.
2. Confirm the retained PVCs are still `Bound` or `Available` in the namespace:

   ```bash
   kubectl get pvc -n platform -l kubeadp.io/agent=<agent-name>
   ```

   You see the `sessions` and `workspace` claims for `<agent-name>`.

3. Apply the `Agent` manifest with the same `metadata.name` and `spec.persistence`.
4. Verify the Agent pod mounts the existing claims and reports `WorkerReachable=True`.

## Restore into a new cluster

1. Install the same chart version and CRDs (see [Install kubeadp](./install.md)).
2. Restore Secrets, `KubeadpConfig/cluster`, `Team`, `Project`, `AgentTemplate`, and `A2APolicy` resources.
3. Restore PVC snapshots (if preserving job history and unpushed branches) before applying `Agent` resources.
4. Apply `Agent`, `AgentSession`, and `CronJob` resources, then verify pods show `1/1 Running`.

## Limits

- `spec.persistence.<vol>.deletionPolicy` defaults to `Delete`; set `Retain` explicitly on Agents whose history matters.
- Deleting a `Job` removes its worker record on disk unless you annotate `kubeadp.io/retain-worker-job: "true"` first.

## Related pages

- [Storage and cleanup](./storage-and-cleanup.md)
- [Operations checklist](./day-two-checklist.md)
- [Upgrade kubeadp](./upgrade.md)
