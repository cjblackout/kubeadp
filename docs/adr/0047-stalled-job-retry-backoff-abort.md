# ADR 0047: Stalled-Job Retry with Backoff, then Abort

## Status
Accepted

## Context
An agent can "stall": its process stays alive (the operator sees `live.pidAlive` and
`live.pidStartTimeMatch` true and the PID's start time unchanged, so the job is not
dead and not lost) but it makes no progress — the activity log and worktree mtime
are older than the stall threshold. Today the operator only *warns*: the `JobStalled`
condition is set and the job keeps running indefinitely. A genuinely stuck run
therefore consumes the Agent's concurrency slot forever, blocks other queued work,
and never produces a result.

Two things are needed: (a) a **deterministic** definition of "stalled" that lives in
one place and that the operator can act on, and (b) an **automatic recovery** path
that stops the stuck run and retries it with backoff, giving the model a short
follow-up prompt while keeping its worktree and conversation — and, after a bounded
number of retries, fails the job instead of looping forever.

A second, related defect (KA-117): a queued retry was dropped after
`actionQueueTimeout` (30m) no matter why it waited. If the retry waited only because
the Agent was *busy* (its `maxConcurrentJobs` slots, the worker's own `max_parallel`,
or the start quota), the follow-up was lost and the Job quietly stayed Completed.
A retry waiting because the Agent is merely busy must wait without limit — exactly
like a Queued Job — stay visible in status, and remain cancellable.

## Decision

### 1. One deterministic definition of "stalled"

The worker already computes, in `core/activity.rs`, the single source of truth:

```
possibly_stalled = idle >= threshold && child_count == Some(0)
```

where `idle` is the age of the newest activity (log file mtime, worktree mtime, or
falling back to the job start) and `child_count` is the number of live (non-zombie)
descendants of the job PID. Two rules make the definition deterministic and safe:

- A **busy child** is positive evidence of work: any live descendant counts, and it
  is reported in the liveness JSON (`live.childCount`, `live.busyChild`). The
  operator must not treat an idle job with a live child as stalled.
- When `/proc` is unavailable the child count is `None` and the job is **conservatively
  not** stalled.

The worker exposes this evidence in the `live` object of every job it serves
(`job_to_json`/`compute_live_info`), so the operator's poll already receives it.

### 2. The operator's stall state machine

`decideStalledJobState` in `internal/controller/job_state.go` is a pure function that
turns (current stall status + elapsed time + liveness) into the next decision. The
visible `status.stall.phase` cycles through:

| Phase | Meaning |
|-------|---------|
| `Waiting` | a stall was detected; the operator is waiting out the backoff before acting |
| `Restarting` | the backoff elapsed and the stall persisted; the operator stops the run and retries |
| `Recovered` | (not a terminal stall) activity resumed while in `Waiting`/`Restarting`; only the pending backoff is cancelled |
| `Aborted` | `maxRetries` stalls happened; the job is failed |

The machine is driven purely from `status.stall` + the current poll, so a controller
restart neither resets the attempt count nor double-retries: the persisted
`attempt`, `lastStalledAt` and `nextActionAt` survive and the next reconcile simply
continues the same state.

### 3. Stall policy

`spec.stallPolicy` (and the agent's / template's `worker.stallPolicy`, and the
cluster `KubeadpConfig.spec.workerDefaults.stallPolicy`) carry:

| Field | Default | Meaning |
|-------|---------|---------|
| `enabled` | `true` | `false` keeps the historical warning-only behaviour |
| `threshold` | `20m` | inactivity before a job is flagged stalled |
| `maxRetries` | `2` | stalled attempts before abort (`0` = abort on the first stall) |
| `backoff` | `1m` | delay before acting on the first stall; doubles each attempt |
| `backoffMax` | `10m` | cap on the doubled backoff |

Precedence is per-field, first non-`nil` wins: **job `spec.stallPolicy` > agent /
template `worker.stallPolicy` > cluster `workerDefaults.stallPolicy` > built-in
defaults**. When the policy (or `enabled`) is `false`, the operator behaves exactly
as before: warning event only, job keeps running.

### 4. Acting on a stall

When a stall has persisted through its backoff:

1. The operator **stops the run** by calling the worker's `kill` on the job
   (`POST /api/v1/jobs/{id}/kill`), which SIGTERM/SIGKILLs the process group and
   marks the worker job `Killed` — a retryable state.
2. It then **retries** the same worker job with `RetryWithOptions` and a short
   follow-up prompt (`StallFollowUpPrompt`), which relaunches the engine in the
   same worktree and continues the previous conversation.
3. Events and conditions are emitted for each step: `JobStalled` (warning) when a
   stall is first detected, `JobStallRetry` when a retry fires, `JobStallRecovered`
   (normal) when activity cancels a pending backoff, and `JobStalledAborted`
   (warning) when `maxRetries` is exhausted. The `JobStalled` condition's message
   names the attempt and the next action time.

If the `kill` or the retry call fails (e.g. the worker is unreachable), the operator
**does not burn a retry**: it reverts to `Waiting` with a decremented attempt and a
"will retry" message, so the next reconcile tries again.

### 5. Abort

After the last retry, a further stall sets `status.stall.phase=Aborted`, the job's
phase becomes `Failed`, the `Succeeded` condition is set to `False` with reason
`JobStalled`, and a `JobStalledAborted` warning event names the number of attempts.
`status.stall.attempt`/`maxRetries` remain visible for diagnosis.

### 6. Queued retries wait without limit while the Agent is busy (KA-117)

The `actionQueueTimeout` exists only for waits that can never make progress. A
queued retry whose `ActionQueued` condition reason is `WaitingForAgent` (Agent
suspended, or its server persistently not ready) is pointless and is still dropped
after the timeout. A retry waiting because the Agent is only busy — `WaitingForCapacity`,
`WaitingForWorker`, or `WaitingForQuota` — **waits without limit**, exactly like a
Queued Job: it stays visible in the `ActionQueued` condition, remains cancellable by
`kill`/stop, and runs as soon as the slot frees. The stalled-job retry relies on this:
a stall turn that cannot reach the worker must be able to wait in the queue without
being lost.

## Consequences

- Workers report child evidence in the `live` object and keep the stall assessment in
  one place (`core/activity.rs`); the operator consumes it.
- A stuck job eventually fails (with its attempts named) instead of consuming a
  concurrency slot forever; a job that simply took a pause (busy child, or `/proc`
  invisible) is never flagged.
- The machine survives controller restarts because all state is in `status.stall`.
- Recovery only cancels the *pending* backoff; it resets neither the attempt count
  nor `lastStalledAt`, so a later stall continues counting.
- Operators that keep the default `enabled: true` get the new behaviour; setting
  `enabled: false` preserves the historical warning.
- Chart users can configure cluster-wide defaults via
  `kubeadpConfig.workerDefaults.stallPolicy`; jobs and agents still override.
