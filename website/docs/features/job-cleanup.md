---
sidebar_position: 13
title: Job Cleanup
description: Automatic cleanup of finished Jobs via KubeOpenCodeConfig
---

# Job Cleanup

KubeOpenCodeConfig provides cluster-wide Job cleanup policies to prevent finished Jobs from accumulating indefinitely.

## Configuration

Job cleanup is configured via the `KubeOpenCodeConfig` resource (cluster-scoped singleton named `cluster`):

```yaml
apiVersion: kubeopencode.io/v1alpha1
kind: KubeOpenCodeConfig
metadata:
  name: cluster
spec:
  cleanup:
    ttlSecondsAfterFinished: 3600   # Delete finished Jobs after 1 hour
    maxRetainedJobs: 100            # Keep at most 100 per namespace
```

### Field Reference

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `cleanup.ttlSecondsAfterFinished` | *int32 | nil (disabled) | TTL for finished Jobs. nil = disabled |
| `cleanup.maxRetainedJobs` | *int32 | nil (unlimited) | Max completed Jobs per namespace. nil = unlimited |

## Behavior

### TTL-based Cleanup

Jobs are deleted after `ttlSecondsAfterFinished` seconds from completion. The TTL clock starts when the Job enters a terminal phase (`Completed` or `Failed`).

### Retention-based Cleanup

Only the most recent `maxRetainedJobs` completed Jobs are retained per namespace. Older completed Jobs are deleted. This prevents namespace clutter without setting a time-based TTL.

### Combined Cleanup

Both policies can be used together:
1. TTL is checked first — Jobs older than `ttlSecondsAfterFinished` are deleted
2. Retention is checked next — if more than `maxRetainedJobs` completed Jobs remain, the oldest are deleted

### Cascading Deletion

Deleting a Job automatically deletes its associated Pod and ConfigMap (via OwnerReferences).

### Default Behavior

Cleanup is **disabled by default**. Without a `KubeOpenCodeConfig` resource (or without the `cleanup` section), finished Jobs persist indefinitely.

:::tip
For production clusters, set `maxRetainedJobs` to prevent namespace clutter. For development, you may want a shorter TTL (e.g., `ttlSecondsAfterFinished: 3600`).
:::

## CronJob Interaction

CronJob has its own `maxRetainedJobs` field that blocks creation of new Jobs when the limit is reached. This is separate from the global cleanup policy:

- **CronJob `maxRetainedJobs`**: Blocks creation, does NOT delete old Jobs
- **KubeOpenCodeConfig `cleanup.maxRetainedJobs`**: Deletes old completed Jobs

Both can be used together — CronJob prevents over-creation, while global cleanup removes old Jobs.