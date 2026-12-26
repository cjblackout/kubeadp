---
sidebar_position: 12
title: Job Stop
description: Stop running and waiting jobs
---

# Job Stop

Stop a running Job using an annotation. This is the recommended way to terminate a Job — prefer this over `kubectl delete job.kubeadp.io`.

## Stopping a Job

The annotation stops the Job's worker job (the worker job is killed, its worktree and log are kept until the Job is deleted). The same applies when a Job times out.

```bash
kubectl annotate job.kubeadp.io my-job kubeadp.io/stop=true
```

`kubeadp-cli job stop my-job` and **Stop** in the dashboard do the same.

When this annotation is detected:
- The controller stops the worker job; a Job that is still `Pending` or `Queued` never starts
- Job status is set to `Phase=Completed` with a `Stopped` condition
- The `Stopped` condition has reason `UserStopped`

## Checking Stopped Job Status

```bash
# Check the job phase
kubectl get job.kubeadp.io my-job -o jsonpath='{.status.phase}'
# Output: Completed

# Check the stopped condition
kubectl get job.kubeadp.io my-job -o jsonpath='{.status.conditions[?(@.type=="Stopped")]}'
```

## Important Notes

:::warning The Job log lives on the worker
When a Job is stopped, the worker keeps the Job log and worktree until the Job is deleted, so the log can still be read through the [job log endpoint](logs.md). The log is lost when the Job is deleted, or when the worker restarts without persistence. For durable log persistence, use an external log aggregation system (Fluentd, Loki, etc.) or Agent persistence.
:::

:::tip Prefer `kubectl annotate job.kubeadp.io` over `kubectl delete job.kubeadp.io`
Using the stop annotation preserves the Job object for status inspection and auditing. Deleting the Job removes it entirely.
:::

## Related

- [Job Timeout](job-timeout.md) — Automatic timeout for long-running jobs
- [Job Cleanup](job-cleanup.md) — Automatic cleanup of finished Jobs