# Concurrency & Quota

## Concurrency Control

Limit concurrent jobs per Agent when using rate-limited AI services:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: rate-limited-agent
spec:
  profile: "Rate-limited agent for API-quota-constrained backends"
  executorImage: ghcr.io/cjblackout/kubeadp-devbox:latest
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  maxConcurrentJobs: 3  # Only 3 Jobs can run at once
```

When the limit is reached:
- New Jobs enter `Queued` phase instead of `Running`
- Queued Jobs automatically transition to `Running` when capacity becomes available
- Jobs are processed in approximate FIFO order

## Quota (Rate Limiting)

In addition to `maxConcurrentJobs` (which limits simultaneous running Jobs), you can configure `quota` to limit the rate at which Jobs can start using a sliding time window:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: rate-limited-agent
spec:
  profile: "Rate-limited agent with sliding window quota"
  executorImage: ghcr.io/cjblackout/kubeadp-devbox:latest
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  quota:
    maxJobStarts: 10     # Maximum 10 job starts
    windowSeconds: 3600   # Per hour (sliding window)
```

## Retries and the queue

A `retry` of a finished Job starts execution again, so it needs a slot like a new Job. New Jobs and retries share one queue per Agent:

- A Job (new, or a finished Job with a retry) starts only when the running Jobs plus the Jobs that have waited longer are fewer than `maxConcurrentJobs`. A younger Job never overtakes an older one, and a free slot is not left unused behind a waiter.
- A retry also waits for the Agent's start quota (and counts as a start once it runs), for a suspended Agent to resume (a waiting retry counts as work for `standby`) and for the worker's own `max_parallel` (a worker that answers `parallel_limit` is a wait, not a failure).
- A waiting retry stays in `spec.actionRequests` without a `status.actions` entry; the Job shows the condition `ActionQueued=True` with the reason (`WaitingForCapacity`, `WaitingForQuota`, `WaitingForAgent`, `WaitingForWorker`) and is not cleaned up while it waits. It runs in the order it was requested and is recorded as failed after 30 minutes without a slot.
- A `kill` or the `kubeadp.io/stop` annotation cancels the retries that wait; a retry requested after the kill is a new request. Every other action (commit, discard, message, ...) is never held back.
- Keep the worker's `max_parallel` at or above `maxConcurrentJobs`; with a lower value Jobs the operator starts wait or fail at the worker.

## Quota vs MaxConcurrentJobs

| Feature | `maxConcurrentJobs` | `quota` |
|---------|----------------------|---------|
| What it limits | Simultaneous running Jobs | Rate of new Job starts |
| Time component | No (instant check) | Yes (sliding window) |
| Queued Reason | `AgentAtCapacity` | `QuotaExceeded` |
| Use case | Limit resource usage | API rate limiting |

Both can be used together for comprehensive control. When quota is exceeded, new Jobs enter `Queued` phase with reason `QuotaExceeded`.
