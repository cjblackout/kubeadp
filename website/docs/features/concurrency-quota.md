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

## Provider Quota (Unified)

The start-rate quota above answers "may another Job start now". **Provider quota** answers a
different question: "does this Agent still have provider capacity to spend?" It normalises
provider usage across engines into one snapshot model and enforces it at Job start
(see [ADR 0046](../../../docs/adr/0046-unified-provider-quota.md)). Configure it under
`spec.quota.provider`:

```yaml
spec:
  quota:
    maxJobStarts: 10        # start-rate quota, unchanged and independent
    windowSeconds: 3600
    provider:
      mode: Warn            # Off | Audit | Warn | Strict (Warn is the default)
      minRefreshInterval: 60s
      reserve: 10           # percent of every window held back
```

The **ledger** (opt-in) adds locally enforced budgets:

```yaml
spec:
  quota:
    provider:
      mode: Audit
      ledger:
        budgets:
          - window: weekly
            limit: 50000000 # tokens per week, accounted locally
```

### Modes

| Mode | Behaviour |
|------|-----------|
| `Off` | No provider quota evaluation. |
| `Audit` | Schedules and records quota evaluations (like the agent-run CLI). Nothing is held or failed; decisions are recorded. |
| `Warn` (default) | A violating start is **held**: the Job CR is created with the label `kubeadp.io/quota-warning` and waits. |
| `Strict` | A violating start **fails the Job at once** (reason `QuotaDenied`). |

### How Warn and the override work

1. A Job is created; before it reaches the worker the operator evaluates the provider
   snapshot (refreshing it first, but at most once per `minRefreshInterval`).
2. The evaluation violates a window, so the Job is created with the label
   `kubeadp.io/quota-warning` and waits instead of starting.
3. A human decides:
   - **Override** — patch the override annotation; the Job proceeds:
     ```bash
     kubectl annotate job my-job kubeadp.io/quota-override="true"
     ```
     (In the dashboard this is the override button, which calls the
     `jobs/quota-override` API — see [Security](../security.md).)
   - **Re-apply** — apply the Job again; the new generation is re-evaluated and starts if
     capacity has recovered.
4. If nothing is done, the Job stays held; `kubectl get jobs -l kubeadp.io/quota-warning`
   lists the held Jobs.

In `Strict` mode there is no step 3: a violating start fails immediately with reason
`QuotaDenied`.

### The calculation

Every provider reports usage normalised into **windows** (`five_hour`, `weekly`,
`requests_per_minute`, `tokens_per_minute`, `budget`), each as used/remaining percentages:

- **Weekly pace**: after `n` days of the weekly period, the allowed weekly consumption is
  `allowed_used = min(100, n * 100 / 7)` percent; the **pace headroom** is
  `allowed_used - used`.
- **can-use%**: the minimum remaining percentage **over all windows**, **minus the
  reserve**.
- **Violations**: a window with remaining ≤ 0 is exhausted; the weekly window is also
  violated when used exceeds the pace allowance; `can-use% ≤ 0` means a start may not
  proceed.

Worked example (reserve 10, day 3 of the weekly period):

| Window | Used % | Remaining % | Pace |
|--------|--------|-------------|------|
| `five_hour` | 60 | 40 | — |
| `weekly` | 20 | 80 | `allowed_used = min(100, 3*100/7) = 42.9`; pace headroom `42.9 - 20 = 22.9` |

`can-use% = min(40, 80) - 10 = 30` — positive, so the Job starts. If the `five_hour` window
were used to 95%, `can-use%` would be `min(5, 80) - 10 = -5` and the start would be held
(`Warn`) or denied (`Strict`).

### Refresh, staleness, and the dashboard

- The snapshot refreshes **before every start decision**, at most once per
  `minRefreshInterval`.
- **The dashboard never refreshes by itself**: the quota panel renders the last recorded
  snapshot with its age (`staleAfter`/`onStale` decide when data counts as stale; the exact
  `onStale` options are planned).
- Defence in depth: beyond the operator decision, the worker API independently refuses
  starts with HTTP 429 `provider_quota_denied` when provider quota is exhausted.
