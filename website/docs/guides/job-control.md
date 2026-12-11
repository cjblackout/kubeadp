---
slug: /features/job-actions
sidebar_position: 8
title: Job Control
description: Start, attach, retry, stop, time out, and clean up Jobs — the full lifecycle from one page
---

# Job Actions & Worker Parity

A `Job` offers, declaratively, everything the `kubeadp-agent` worker job API (and its `kubeadp-cli` client) offers: every start option as a spec field, and every control as an action request.

## `kubeadp-cli` / Worker API Parity Table

| `kubeadp-cli` / Worker Option | `Job.spec` Field | Worker `POST /api/v1/jobs` Field |
| --- | --- | --- |
| `--project` | `spec.project` | `project` |
| `--ref` | `spec.gitRef` | `git_ref` |
| `--model` | `spec.model` | `model` |
| `--effort` | `spec.effort` (`low\|medium\|high\|max`) | `effort` |
| `--sandbox` | `spec.sandbox` | `sandbox` |
| `--add-dir` | `spec.addDirs` | `add_dirs` |
| `--plan` | `spec.plan` | `plan` |
| `--print-timeout` | `spec.printTimeout` | `print_timeout` |
| `--proxy` | `spec.proxy` | `proxy` |
| `--jobset` | `spec.jobset` | `jobset_id` |
| `--hindsight` | `spec.hindsight.enabled` | `hindsight` |
| `--hindsight-bank` | `spec.hindsight.bank` | `hindsight_bank` |
| `--hindsight-query` | `spec.hindsight.query` | `hindsight_query` |
| `--from-worktree` | `spec.fromWorktree` | `from_worktree` |
| `--from-patch` | `spec.fromPatch` | `from_patch_content` |
| `--max-runtime` | `spec.maxRuntime` (or `spec.timeout`) | `max_runtime` |

> **Note:** `engine` is selectable **only** on `Agent` / `AgentTemplate`, never per `Job`.

## A Job is one worker job

A `Job` custom resource is bound one to one to a job on the Agent's `kubeadp-agent` worker and the two share one lifecycle:

- **Start.** Creating a Job starts a worker job; the worker's job id is stored in `status.jobId` (shown by `kubectl get jobs` as `JOB ID`), and the worker's state is mirrored in `status.worker`.
- **Attach.** `spec.attach.jobId` binds the Job to a job that already exists on the worker instead of starting one (it needs `agentRef`, and cannot be changed afterwards):

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata: {name: adopt-existing, namespace: agents}
spec:
  agentRef: {name: my-agent}
  attach: {jobId: a1b2c3d4}
```

- **Fork.** The `fork` action creates a new worker job and a new Job (`<name>-fork-<id>`, label `kubeadp.io/forked-from`) bound to it.
- **Delete.** Deleting the Job kills the worker job if it is running and cleans it (finalizer `kubeadp.io/worker-job`). Set the annotation `kubeadp.io/retain-worker-job: "true"` to keep the worker job. A worker that is down does not block the deletion; a warning event is recorded.
- **Lost.** If the worker no longer knows the job (for example its pod restarted without persistence), the Job fails with worker status `lost`.

## Job Phase Transitions

- `Pending` -> `Queued` (when the Agent's `maxConcurrentJobs` is reached, or the Agent is suspended or not ready) or `Running` (the submit pod is created, or, for `spec.attach`, immediately).
- `Queued` -> `Running` when Agent capacity becomes available.
- `Running` -> `Completed` when the worker job ends. The `Succeeded` condition tells how: `True` for worker status `done`; `False` with the reason `Failed`, `Incomplete` or `QuotaExhausted` for the worker statuses `failed`, `incomplete` and `quota-exhausted`; a `Stopped` condition with the reason `Killed` or `SelfTerminated` for `killed` and `self-terminated`, and for a stop through `kubeadp.io/stop=true` or a `timeout`.
- `Running` -> `Failed` when the Job cannot run (Agent or template error, submit pod failure) or the worker no longer knows the job (worker status `lost`).
- `Completed` / `Failed` -> `Running` when a `retry` action request (or `kubeadp.io/retry=<nonce>`) is executed: the same worker job continues in its worktree and conversation.
- `timeout` vs `maxRuntime`: `spec.timeout` is enforced by the controller (it deletes the Pod, so the Job stops); `spec.maxRuntime` (if unset, `spec.timeout`) is also sent to the worker as `max_runtime`.

## Stopping a Job

Stop a running Job with an annotation. This is the recommended way to terminate a Job — prefer it over `kubectl delete job`.

```bash
kubectl annotate job my-job kubeadp.io/stop=true
```

The annotation stops the Job's worker job as well as its submit Pod (the worker job is killed, its worktree is kept until the Job is deleted). When the annotation is detected:

- The controller deletes the Pod (with the graceful termination period)
- Job status is set to `Phase=Completed` with a `Stopped` condition
- The `Stopped` condition has reason `UserStopped`

Jobs attached to an existing worker job via `spec.attach` also honor the `kubeadp.io/stop=true` annotation and `spec.timeout`. When stopped or timed out, the attached worker job is killed and the Job transitions to `Phase=Completed` with condition `Stopped`.

### Checking Stopped Job Status

```bash
# Check the job phase
kubectl get job my-job -o jsonpath='{.status.phase}'
# Output: Completed

# Check the stopped condition
kubectl get job my-job -o jsonpath='{.status.conditions[?(@.type=="Stopped")]}'
```

:::warning Logs are lost when a Job is stopped
When a Job is stopped, the underlying Pod is deleted. Pod logs are no longer accessible via `kubectl logs`. For log persistence, use an external log aggregation system (Fluentd, Loki, etc.).
:::

:::tip Prefer `kubectl annotate job` over `kubectl delete job`
Using the stop annotation preserves the Job object for status inspection and auditing. Deleting the Job removes it entirely.
:::

## Job Timeout

Jobs support an optional `timeout` field that limits execution duration. When the timeout is exceeded, the controller automatically stops the Job.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: fix-bug
spec:
  agentRef:
    name: my-agent
  description: "Fix the null pointer exception in auth module"
  timeout: 30m
```

The `timeout` field accepts Go duration strings: `"30m"`, `"1h"`, `"2h30m"`, etc.

Behavior:

- **Clock starts at Running phase**: The timeout is measured from `status.startTime`, not creation time. Queue time (Pending/Queued phases) is excluded; the submit Pod and Agent cold start are included, so leave room for them. A retry starts the clock again.
- **When timeout is exceeded**: The controller deletes the Pod (SIGTERM), and the Job transitions to `Completed` with condition `Stopped`, reason `Timeout`.
- **Attached Jobs**: Jobs attached via `spec.attach` honor `spec.timeout` in the same way.
- **No timeout by default**: If `timeout` is not set, the Job runs indefinitely (backward compatible).

A timed-out Job shows:

```
Status:
  Phase: Completed
  Conditions:
    Type:    Stopped
    Status:  True
    Reason:  Timeout
    Message: Job timed out after 30m0s
```

The `timeout` field works naturally with CronJob since `JobSpec` is embedded in the job template:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: CronJob
metadata:
  name: daily-review
spec:
  schedule: "0 9 * * *"
  jobTemplate:
    spec:
      agentRef:
        name: code-reviewer
      description: "Review yesterday's PRs"
      timeout: 1h
```

## Job Cleanup

KubeadpConfig provides cluster-wide Job cleanup policies to prevent finished Jobs from accumulating indefinitely, configured via the `KubeadpConfig` resource (cluster-scoped singleton named `cluster`):

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: KubeadpConfig
metadata:
  name: cluster
spec:
  cleanup:
    ttlSecondsAfterFinished: 3600   # Delete finished Jobs after 1 hour
    maxRetainedJobs: 100            # Keep at most 100 per namespace
```

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `cleanup.ttlSecondsAfterFinished` | *int32 | nil (disabled) | TTL for finished Jobs. nil = disabled |
| `cleanup.maxRetainedJobs` | *int32 | nil (unlimited) | Max completed Jobs per namespace. nil = unlimited |

Behavior:

- **TTL-based cleanup**: Jobs are deleted after `ttlSecondsAfterFinished` seconds from completion. The TTL clock starts when the Job enters a terminal phase (`Completed` or `Failed`).
- **Retention-based cleanup**: Only the most recent `maxRetainedJobs` completed Jobs are retained per namespace; older completed Jobs are deleted.
- **Combined**: TTL is checked first (Jobs older than the TTL are deleted), then retention (if more than `maxRetainedJobs` completed Jobs remain, the oldest are deleted).
- **Cascading deletion**: Deleting a Job automatically deletes its associated Pod and ConfigMap (via OwnerReferences).
- **Default**: Cleanup is **disabled by default**. Without a `KubeadpConfig` resource (or without the `cleanup` section), finished Jobs persist indefinitely.

:::tip
For production clusters, set `maxRetainedJobs` to prevent namespace clutter. For development, you may want a shorter TTL (e.g., `ttlSecondsAfterFinished: 3600`).
:::

### CronJob Interaction

CronJob has its own `maxRetainedJobs` field that blocks creation of new Jobs when the limit is reached. This is separate from the global cleanup policy:

- **CronJob `maxRetainedJobs`**: Blocks creation, does NOT delete old Jobs
- **KubeadpConfig `cleanup.maxRetainedJobs`**: Deletes old completed Jobs

Both can be used together — CronJob prevents over-creation, while global cleanup removes old Jobs.

## Declarative Job Actions (`spec.actionRequests`)

Each item in `spec.actionRequests` has a unique `id` and is executed **at most once** by the controller, with the result recorded in `status.actions`:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: example-actions
spec:
  agentRef:
    name: devbox
  actionRequests:
    - id: act-1
      type: message
      prompt: "Focus on unit tests first."
    - id: act-2
      type: pause
    - id: act-3
      type: resume                     # un-pause
    - id: act-4
      type: interrupt
    - id: act-5
      type: compact
    - id: act-6
      type: fork                       # creates a new worker job record (finished idle, forked_from = this job) and a new Job bound to it
    - id: act-7
      type: review
      model: anthropic/claude-3-7-sonnet
    - id: act-8
      type: commit
      prompt: "feat: add unit tests"
      only: ["internal/"]
      exclude: ["*.tmp"]
    - id: act-9
      type: revert
      prompt: "<checkpoint>"           # the target checkpoint (the worker's revert argument)
    - id: act-10
      type: unrevert                   # undo the last revert
    - id: act-11
      type: discard
      files: ["scratch.txt"]
    - id: act-12
      type: retry
      prompt: "Re-run with updated instructions"
    - id: act-13
      type: kill
    - id: act-14
      type: clean
```

Shortcut annotations:
- `kubeadp.io/stop: "true"` — stops a running Job.
- `kubeadp.io/retry: "<nonce>"` (with optional `kubeadp.io/retry-prompt`) — triggers a one-time `retry` action. Each nonce runs once: use a new value for the next retry. A job that finished successfully is only retried with a prompt; without one the worker refuses, and the refusal shows in `status.actions` (`error`) and as an `ActionFailed` event.

A retry that the worker accepts starts a new run of the same worker job: the Job goes back to `Running` and `status.worker` (result, usage, cost, diff, finish time, outcome conditions) is cleared until the new run reports. A refused retry leaves the finished run untouched.

## Stalled jobs: automatic retry, backoff, and abort

A running job whose worker stops reporting activity for a while is considered **stalled**. The controller detects the stall (no progress, no live child process), retries the job automatically, and aborts it when the retries are exhausted.

Each level configures the same fields (`spec.stallPolicy` on the Job, `spec.worker.stallPolicy` on the Agent or AgentTemplate, and `workerDefaults.stallPolicy` in the KubeadpConfig; the most specific wins, and unspecified fields fall through to the built-in defaults):

| Field | Default | Meaning |
|-------|---------|---------|
| `enabled` | `true` | Set `false` to only flag a stalled job (the stale condition) without retrying or aborting. |
| `threshold` | `20m` | How long a job must be inactive before it counts as stalled. A job with a busy child process is never stalled. |
| `maxRetries` | `2` | How many times a stalled job is retried. `0` aborts on the first stall. |
| `backoff` | `1m` | Delay before the first retry; it doubles after every retry. |
| `backoffMax` | `10m` | Upper bound for the doubled backoff. |

After `maxRetries` stalled attempts the job is aborted and marked `Failed` with reason `JobStalled`. A job is also aborted this way at once when the worker refuses its retry for good (a 4xx answer, for example because the run never reported a conversation id to resume); temporary errors keep being retried. The worker records the conversation id of every engine while the run is live, so a stalled run can be resumed. Progress (current phase, attempt number, next action time) is kept in `status.stall` and survives a controller restart, so a job that was already stalling continues its schedule after an upgrade. The Agent reports the raw staleness of its jobs with the `WorkerSyncStale` condition on the job.

## Answers of the REST endpoints

An action endpoint (`POST .../jobs/{name}/retry`, `.../kill`, ...) appends the request and waits a few seconds for the controller to execute it. It answers `200` with the result, maps worker errors to corresponding HTTP 4xx statuses (`409 Conflict` for state conflicts or refusals, for example a retry of a job that finished successfully without a follow-up prompt, `400 Bad Request` for invalid parameters, `404 Not Found` for missing targets) with the worker's own message, and `202` (`"status": "queued"`) when the result is not recorded yet (a retry of a finished Job also answers `202` while it waits for a free slot, see [Concurrency and quota](../reference/quota-and-concurrency.md)); it then appears in `status.actions`. In `status.actions`, `result` is left empty when an action encounters an error.

## Action reference

| `type` | Fields | Worker call |
|--------|--------|-------------|
| `retry` | `prompt` (optional follow-up), `model`, `hindsight` (`on`/`off`), `hindsightQuery` | `POST /jobs/{id}/retry` |
| `kill` | — | `POST /jobs/{id}/kill` |
| `interrupt` | — | `POST /jobs/{id}/interrupt` |
| `pause` / `resume` | — | `POST /jobs/{id}/pause` with `paused: true` / `false` |
| `message` | `prompt` (the text) | `POST /jobs/{id}/message` |
| `compact` | — | `POST /jobs/{id}/compact` |
| `fork` | — | `POST /jobs/{id}/fork` |
| `revert` / `unrevert` | `commit` (checkpoint; an empty value un-reverts). `prompt` is accepted as a deprecated fallback for manifests that predate `commit`. | `POST /jobs/{id}/revert` |
| `commit` | `prompt` (message), `only`, `exclude` | `POST /jobs/{id}/commit` |
| `discard` | `files` | `POST /jobs/{id}/discard` |
| `review` | `model` (reviewer) | `POST /jobs/{id}/review` |
| `clean` | `force`, `purgeLog` | `POST /jobs/{id}/clean` |

The `retry` action carries the same hindsight controls as a start: set `hindsight: "on"` (or `"off"` to force hindsight off even when the worker has it enabled) and optionally `hindsightQuery` for the follow-up run. `clean` mirrors the worker's delete endpoint: `force: true` cleans a job that is still running and `purgeLog: true` also purges its log. The worker refuses `hindsightQuery` together with `hindsight: "off"`.

Which actions a worker supports depends on its engine (native, emulated or unsupported); see the Agent's Capabilities tab. An unsupported action fails with its error recorded in `status.actions`. The REST API and the UI write these same requests (`POST /api/v1/namespaces/{ns}/jobs/{name}/{action}`), authorized per action (`jobs/<action>`), and record the caller in `by`.

## Status

```yaml
status:
  jobId: a1b2c3d4              # the worker job
  worker:
    status: done               # running | done | failed | self-terminated | killed | incomplete | quota-exhausted | lost
    engine: opencode
    startedAt: ...
    finishedAt: ...
    result: "final response text (size-capped)"
    commits: [...]
    usage: {input: ..., output: ...}
  actions:
    - {id: act-1, type: message, by: alice, result: sent}
```

## Hindsight Per-Turn Sync

When Hindsight is enabled, per-turn memory sync (off by default unless enabled per agent, session, or job) provides:
- **Queued, idempotent retain**: Turn documents are keyed per session turn so resends replace, `<recalled-context>` blocks are stripped, secrets are redacted, and unsent turns are persisted and rate-limited (10 requests/minute).
- **Per-turn recall deduplication**: Tracks injected memory IDs per session so only new memories are injected; cleared on compaction.
- **Revert & fork**: Reverting deletes reverted turn documents; forking starts the child session from the parent's turn cursor.
- **Persistence**: Enable Agent persistence so the Hindsight turn cursor and retain queue survive pod restarts.
- **Toggle**: `spec.worker.hindsight.turnSync` (`AGENT_RUN_HINDSIGHT_TURN_SYNC`) is off by default, independent of `autoRecall` and `autoRetain`.
