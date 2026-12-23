---
title: How the operator keeps state true
---

The kubeadp operator treats Kubernetes `status` as a cache, never the durable source of truth. Every non-terminal Job is driven by a pure decision function (`decideJobState` in `internal/controller/job_state.go`), bounded requeues (`<= 30s`), tolerant JSON decoding, Agent Pod watches, and a leader-elected periodic anti-entropy re-enqueue runnable (`60s` with `+-20%` jitter).

Legacy workers that do not advertise liveness (`WorkerSupportsLiveness=false`, i.e., no `live` field, no `boot_id`, and no `job.liveness` feature) keep trusting the worker's reported `running` status without `WorkerSyncStale` or staleness termination. Liveness-capable workers (`WorkerSupportsLiveness=true`) enforce the evidence rules below.

Reachability itself comes from a single source: the Agent's `WorkerReachable` condition (owned by `worker_sync`). When the Agent reports the worker unreachable, the Job controller stops probing the worker per job and anchors the unreachable window on the Agent condition's transition time; it resumes probing only when the condition flips back to reachable.

## Decision rule table

| Input condition | Worker kind | Decision kind | Resulting Phase | Condition / Action | Requeue |
| --- | --- | --- | --- | --- | --- |
| `CurrentPhase` is `Completed` or `Failed` | Any | `KeepTerminal` | Unchanged | Never leave a terminal phase | None |
| `JobID == ""`, `Agent` missing `> 5m` or submit Pod failed / missing `> 30s` | Any | `SubmitFailed` | `Failed` (`lost`) | `AgentError` / `SubmitFailed` / `PodNotFound` | None |
| `JobID == ""`, `Queued` or `Pending` waiting on Agent | Any | `Queued` / `Pending` | Unchanged | `AgentServerNotReady` / `Pending` (waits indefinitely) | `5s`–`30s` |
| `JobID != ""`, worker returns `404` | Any | `Lost` | `Failed` (`lost`) | `JobLost=True` (`Lost`) + event | None |
| `JobID != ""`, worker returns terminal status | Any | `Terminal` | `Completed` / `Failed` | `Succeeded` / `Stopped` / `JobLost` | None |
| Worker `running` | Legacy | `RunningVerified` | `Running` | Trusts reported `running` (`WorkerSyncStale=False`) | `5s` |
| Worker `running`, `pid_alive == false` or `pid_start_time_match == false` | Liveness | `Lost` | `Failed` (`lost`) | `JobLost=True` (`Lost`) + event | None |
| Worker `running`, `pid_alive == true` (or fresh `last_activity_at <= 20m`) | Liveness | `RunningVerified` | `Running` | `WorkerSyncStale=False` | `5s` |
| Worker `running`, `pid_alive == true`, `last_activity_at > 20m` | Liveness | `Stalled` | `Running` | `JobStalled` warning event (deduped) | `30s` |
| Worker `running`, `live` absent/unknown (`<= 30s` / `30s..10m` / `> 10m`) | Liveness | `Unverified` / `Lost` | `Running` / `Failed` | `WorkerSyncStale=True` after `30s`; `JobLost=True` after `10m` | `3s` / None |
| Worker `boot_id` changed without `pid_alive == true` (`> 30s`) | Liveness | `Lost` | `Failed` (`lost`) | `JobLost=True` + event | None |
| Worker unreachable, for however long | Any | `Unreachable` | `Running` | `WorkerReachable=False`, `WorkerSyncStale=True` after `30s`. An unreachable worker is never a reason to call a job lost | `10s` |

## A finished Job whose worker job runs

Two endings are checked against the worker for 24 hours, once a minute: a Job given up as lost, and a Job whose last retry failed. When the worker reports the job again, the Job goes back to `Running` (event `JobFound`) and takes over what the worker says. A retry whose answer got lost is checked at once and counts as done when the job runs.

## Status fields and conditions

- `status.worker.observedAt`: timestamp of the last successful worker observation (throttled to avoid status churn).
- `status.worker.bootId`: worker `boot_id` from `/api/v1/info` observed when the job status was fetched.
- `status.worker.reason`: why the last run ended, for an ending that is neither a success nor a kill (also part of the condition message).
- `status.worker.live`: optional `{pidAlive, pidStartTimeMatch, lastActivityAt}` summary (absent fields mean unknown, never false).
- `WorkerSyncStale`: `True` with `WorkerSyncStale` or `LivenessUnverified` when worker sync or liveness evidence is stale; `False` with `WorkerSyncFresh` when fresh.
- `ReconcileError`: `True` with `ReconcilePanic` when a controller recovers from a panic, isolating failures to the affected object.
- Metric: `kubeadp_job_state_decisions_total{decision}` counts every `decideJobState` outcome.
