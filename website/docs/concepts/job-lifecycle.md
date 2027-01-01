---
title: Job lifecycle
description: How a Job moves between phases, how liveness is verified, and how stalls and restarts are handled.
---

Each `Job` binds one-to-one to a worker job inside its Agent using the Job UID as the idempotency key. Check the `Succeeded` condition and `status.worker.status` when a Job reaches `Completed`, because `Completed` also covers timed-out, stopped, and failed runs.

## Phase transitions

```mermaid
stateDiagram-v2
  [*] --> Pending
  Pending --> Queued: Capacity, quota, sandbox, or update hold
  Pending --> Running: Worker accepts Job
  Queued --> Running: Hold cleared & worker accepts Job
  Pending --> Failed: Validation, missing Agent, or Strict quota denial
  Running --> Completed: Worker job ends (done, timeout, stopped, killed, failed)
  Running --> Failed: Worker job lost or JobStalled retries exhausted
```

`Pending` means validation, Agent startup, or a `Warn`-mode quota hold has not cleared yet. `Queued` means the Job is waiting for a free slot (`maxConcurrentJobs`), start quota, sandbox readiness, or an Agent update. `Running` binds the Job to a 12-character hex ID in `status.jobId`. `Completed` means the worker ended—always check the `Succeeded` condition and `status.worker.status` to know whether the work succeeded. `Failed` means the Job could not start or was aborted (`Lost`, `JobStalled`, `AgentNotFound`, `ProjectNotAttached`, `RepositoryRequired`, `ProviderQuotaDenied`).

## Liveness and boot ID checks

The controller records `status.worker.live`, `status.worker.observedAt`, and `status.worker.bootId` on each sync. A healthy `Running` Job is polled every 5 seconds; startup and liveness checks run every 3 seconds; every non-terminal requeue is capped at 30 seconds.

| Timer | Default | Purpose |
| --- | --- | --- |
| Liveness grace | 30 seconds | Grace window after a missing liveness signal or worker `bootId` change before flagging unverified or `Lost`. |
| Unreachable grace | 5 minutes | How long a Job waits for a missing Agent before failing with `AgentNotFound`. |
| Maximum staleness | 10 minutes | Maximum time a `Running` Job on a liveness-capable worker stays without fresh positive liveness evidence. |
| Default stall threshold | 20 minutes | Idle duration with no busy child process before triggering stall recovery. |

If the worker no longer has a record for the Job (for example, after a restart without persistence), the Job fails with worker status `lost`.

## Resume after an Agent restart

The worker resumes its interrupted jobs on startup, and the controller follows that: a Job that ended `self-terminated` (or was given up as `lost`) because its Agent restarted is compared with its worker job after the restart, and when the worker runs the job again the Job returns to `Running` with the `Ready` reason `JobResumed` — the `completionTime` is removed, the first `startTime` is kept, and the timeout and stall clocks go on. The comparison is triggered by a change of the Agent's server pod and by the periodic re-check inside the 24 h reopen window (immediately after a controller restart). A retry request that waits for that Job is answered as done by the resumed run, without starting a second turn; a retry with a prompt delivers the prompt to the running job as a message, once. The Job counts against the capacity of the Agent once. A Job the user stopped or killed, or that ended `done` or `failed`, is never reopened.

A Job that runs with credentials of its own is not continued the same way: after a restart the worker has lost the credentials that were delivered to the pod, so the Job reports the worker status `waiting` instead of `self-terminated`, and the controller keeps it `Running` and re-delivers the credentials and the access token. When they arrive, the Job goes on in the same conversation and worktree, and it still counts against the capacity of the Agent once. If the credentials do not arrive within a bounded time, the Job ends with a reason that says it timed out waiting for them, so a Job never waits for credentials that will never come.

## Stall recovery

Keep `stallPolicy` enabled (the default) unless you want stalled runs left idle for manual inspection. When a `Running` Job shows no activity and no live descendant process beyond the stall threshold, the controller flags `JobStalled`, stops the current turn, and retries the same worker job with a follow-up prompt that keeps the worktree and conversation. Attempts back off exponentially and abort as `Failed` (`JobStalled`) after `stallPolicy.maxRetries`. When disabled, the controller only sets `WorkerSyncStale` and emits a Warning event.

## Deletion and finalizer

The `kubeadp.io/worker-job` finalizer kills a running worker job and cleans its workspace on deletion. An unreachable worker does not block deletion: the job ID is recorded on the `Agent` (`kubeadp.io/pending-job-cleanups`, bounded) and cleaned once the worker is reachable again. Retained, adopted, and foreign worker jobs are never cleaned, and a worktree shared with another worker job is skipped. To keep the worker job after deleting the `Job`, set annotation `kubeadp.io/retain-worker-job: "true"` before deleting.

## Related pages

- [Follow a job](../user-guide/follow-a-job.md) — inspect phases, worker statuses, and tabs.
- [Job actions](../user-guide/job-actions.md) — manual retry, pause, resume, compact, and stop.
- [Templates and defaults](../operator-guide/templates-and-defaults.md) — precedence order for `stallPolicy`.
- [Conditions and reasons](../reference/conditions-and-reasons.md) — complete list of condition types and reasons.
