# Concurrency & Quota

## Concurrency Control

Limit concurrent jobs per Agent when using rate-limited AI services:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: rate-limited-agent
spec:
  teamRef: {name: platform}
  projects: [{name: web-app}]
  profile: "Rate-limited agent for API-quota-constrained backends"
  kubeadpImage: ghcr.io/cjblackout/kubeadp-agent:latest
  workspaceDir: /workspace
  maxConcurrentJobs: 3  # Only 3 Jobs can run at once
```

When the limit is reached:
- New Jobs enter `Queued` phase instead of `Running`
- Queued Jobs automatically transition to `Running` when capacity becomes available
- Jobs are processed in FIFO order by the time they started to wait (`status.queuedAt`, stable for the whole wait); Jobs that started to wait in the same second are ordered by creation time, then by name

## Quota (Rate Limiting)

In addition to `maxConcurrentJobs` (which limits simultaneous running Jobs), you can configure `quota` to limit the rate at which Jobs can start using a sliding time window:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: rate-limited-agent
spec:
  teamRef: {name: platform}
  projects: [{name: web-app}]
  profile: "Rate-limited agent with sliding window quota"
  kubeadpImage: ghcr.io/cjblackout/kubeadp-agent:latest
  workspaceDir: /workspace
  quota:
    maxJobStarts: 10     # Maximum 10 job starts
    windowSeconds: 3600   # Per hour (sliding window)
```

The start-rate window needs **both** `maxJobStarts` and `windowSeconds`; they must be
set together or not at all. A `quota` that sets only `provider` (no
`maxJobStarts`/`windowSeconds`) configures the provider quota without any start-rate
limit, so an Agent can be provider-enforced without a sliding window.

## Retries and the queue

A `retry` of a finished Job starts execution again, so it needs a slot like a new Job. New Jobs and retries share one queue per Agent:

- A Job (new, or a finished Job with a retry) starts only when the running Jobs plus the Jobs that have waited longer are fewer than `maxConcurrentJobs`. A younger Job never overtakes an older one, and a free slot is not left unused behind a waiter.
- A retry also waits for the Agent's start quota (and counts as a start once it runs), for a suspended Agent to resume (a waiting retry counts as work for `standby`) and for the worker's own `max_parallel` (a worker that answers `parallel_limit` is a wait, not a failure).
- A waiting retry stays in `spec.actionRequests` without a `status.actions` entry; the Job shows the condition `ActionQueued=True` with the reason (`WaitingForCapacity`, `WaitingForQuota`, `WaitingForAgent`, `WaitingForWorker`) and is not cleaned up while it waits. It runs in the order it was requested. As long as the wait can still progress — the Agent is merely busy — it lasts without a time limit and can be cancelled; only a wait that can never progress (a suspended Agent or a server that is not ready) is recorded as failed after 30 minutes.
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

## Provider enforcement modes

On top of the start-rate `quota` above, an Agent can carry provider-side usage limits (five-hour and weekly token windows, requests/tokens per minute, budget). These are tracked per provider window and enforced through `Agent.spec.quota.provider.enforcement`:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: rate-limited-agent
spec:
  teamRef: {name: platform}
  projects: [{name: web-app}]
  quota:
    maxJobStarts: 10
    windowSeconds: 3600
    provider:
      enforcement: Warn   # Off | Audit | Warn (default) | Strict
```

| Mode | Behavior when a provider limit is exceeded |
|------|--------------------------------------------|
| `Off` | No provider enforcement; usage is not acted on |
| `Audit` | Jobs start; a would-be denial is recorded for later review |
| `Warn` (default) | The Job is held (labelled) and will not start until it is overridden or re-applied |
| `Strict` | The Job is refused at creation, or failed before it starts |

Under `Warn`, a held Job can be started anyway by overriding it: `POST /api/v1/namespaces/{ns}/jobs/{name}/quota-override` (or the **Start Anyway** button in the dashboard, which is only shown for a held Job the caller may override), which records `kubeadp.io/quota-override` on the Job. The override works in `Warn` mode only: the annotation has no effect under `Strict`, where a denied Job cannot be started. This requires `update` on the `jobs/quota-override` subresource, which the `operator` and `admin` cluster roles have (the `viewer` and `web-user` roles do not).

## Dashboard

The agent **Quota** tab and the agent detail header show provider quota usage:

- **Windows** — `five_hour` and `weekly` are horizontal bars with the used percentage, a can-use marker (what may still be used now) and, for the weekly window, a pace marker. The `requests_per_minute`, `tokens_per_minute` and `budget` windows are listed under *Provider limits*.
- **Source & age** — each snapshot is labelled by source (native / ledger / not measurable, plus via passive / probe) and shows *as of \<time\> (\<age\>)*. A warning appears when the snapshot is older than 6 hours.
- **Enforcement** — a badge for the mode with a one-line explanation, plus the last decision and the counters (audit would-deny, held, denied).
- **Refresh** — the panel loads once and only updates after the **Refresh** button is clicked (a `POST .../quota/refresh`). It never polls or refetches on window focus. Repeated refreshes within 5 s return `429` with a `Retry-After`.

Related surfaces:

- **Job detail** shows a banner when a Job is held (`kubeadp.io/quota-warning` label, with a **Start Anyway** button) or denied (`QuotaDenied=True`); the Jobs list shows a small held/denied badge.
- **Create pages** (Job, CronJob, Session) show a warning before submit when the selected Agent's quota will deny, hold, or merely record the new Job.
- **Agent list** cards show a compact can-use % chip when quota data is present.

From the CLI, `kubeadp-cli agent quota <name> -n <ns>` prints the start-rate window (used / limit / remaining / used %); refresh it with `kubeadp-cli agent quota-refresh <name>`. Provider windows are shown in the dashboard or via the REST API.

## Provider Quota (Unified)

The start-rate quota above answers "may another Job start now". **Provider quota** answers a
different question: "does this Agent still have provider capacity to spend?" It normalises
provider usage across engines into one snapshot model and enforces it at Job start. Configure it under
`spec.quota.provider`:

```yaml
spec:
  quota:
    maxJobStarts: 10        # start-rate quota, unchanged and independent
    windowSeconds: 3600
    provider:
      enforcement: Warn     # Off | Audit | Warn | Strict (Warn is the default)
      minRefreshInterval: 60s
      staleAfter: 6h
      windows:
        fiveHour:
          minRemainingPercent: 10
          reservePercent: 10
        weekly:
          minRemainingPercent: 5
          pacing: true
          reservePercent: 10
```

The **ledger** (opt-in) adds locally accounted budgets:

```yaml
spec:
  quota:
    provider:
      enforcement: Audit
      budgets:
        fiveHour:
          tokens: 2000000    # tokens per 5-hour window, accounted locally
          costUSD: "50"      # optional per-window cost cap
        weekly:
          tokens: 50000000   # tokens per week, accounted locally
          costUSD: "500"     # optional per-window cost cap
        costUSD: "500"       # informational total; not itself enforced
```

### How budgets are enforced

Unlike the native `five_hour`/`weekly` windows (which come from a provider
response), a **budget** is enforced locally against the worker's usage ledger —
the per-job/per-session token and cost accounting the worker already records.
When at least one budget is set:

- The operator passes the budget (and the rest of the provider configuration:
  enforcement, windows, `accountKey`, `minRefreshInterval`, `staleAfter`) to
  the worker through the rendered worker config (`[quota]` section). Changing a
  budget changes the worker-config hash and rolls the
  Agent so the new budget takes effect.
- The worker computes the engine's quota snapshot **from the ledger** (source
  `ledger`) and surfaces it as the `five_hour` / `weekly` window — used/
  remaining percentages, with `provider_status: rejected` once the budget is
  exhausted. The used percentage is the larger of the token and the cost
  percentage against the budget, so a per-window `costUSD` cap is enforced as
  well as the token cap.
- The operator's provider-quota gate then treats that window like any other
  provider window and enforces it per mode (below). A held/denied Job's
  condition and the dashboard name the `five_hour` / `weekly` window and the
  numbers.

The top-level `budgets.costUSD` has no per-window counterpart on the worker and
is informational only; use the per-window `costUSD` for an actual cost cap.

### Modes

| Mode | Behaviour |
|------|-----------|
| `Off` | No provider quota evaluation. |
| `Audit` | Schedules and records quota evaluations (like the kubeadp-cli CLI). Nothing is held or failed; decisions are recorded. |
| `Warn` (default) | A violating start is **held**: the Job CR is created with the label `kubeadp.io/quota-warning` and waits. |
| `Strict` | A violating Job is **refused at creation**; one that was created already **fails before it starts** (condition `QuotaDenied`). |

### How Warn and the override work

1. A Job is created; before it reaches the worker the operator evaluates the provider
   snapshot (refreshing it first, but at most once per `minRefreshInterval`).
2. The evaluation violates a window, so the Job is created with the label
   `kubeadp.io/quota-warning` and waits instead of starting.
3. A human decides:
   - **Override** — patch the override annotation; the Job proceeds:
     ```bash
     kubectl annotate job.kubeadp.io my-job kubeadp.io/quota-override="true"
     ```
     (In the dashboard this is the override button, which calls the
     `jobs/quota-override` API — see [Security](../security.md).)
   - **Re-apply** — apply the Job again; the new generation is re-evaluated and starts if
     capacity has recovered.

   The override is a `Warn`-mode escape hatch: under `Strict` a denied Job is failed
   and the annotation does not start it.
4. If nothing is done, the Job stays held; `kubectl get jobs.kubeadp.io -l kubeadp.io/quota-warning`
   lists the held Jobs.

The provider quota is read again for held Jobs at most every 10 minutes per provider account
(chart value `controller.quotaHeldRefreshInterval`); `status.quotaNextCheck` shows the next reading.

In `Strict` mode there is no step 3. The admission webhook (`webhook.enabled`, on by default)
refuses the Job with a message that names the window and its reset time, and no Job is created.
Without the webhook, or when the quota runs out after the creation, the Job fails before it
starts with the condition `QuotaDenied`.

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
- **A snapshot past its window reset is stale**: its usage values describe a
  finished period. The worker API reports the snapshot time (`fetched_at`) and
  marks such windows and snapshots `stale`; the operator mirrors them into
  `status.quota` and `status.worker.quota` and never uses such a window for
  pacing or admission; windows that are still running keep counting. A stale
  or unreadable provider quota never starts a Job: `Warn` holds the Job and
  starts it by itself when a refresh brings the current period and the quota
  allows it, and `Strict` refuses the start; `Off` and `Audit` never block.
  The dashboard and `quota show`
  display such data with a `Stale` marker instead of presenting it as current.
- **The dashboard never refreshes by itself**: the quota panel renders the last recorded
  snapshot with its age (`staleAfter` decides when data counts as stale).

> A stale or unreadable provider quota never starts a Job: `Warn` holds the Job
> and starts it by itself when a refresh brings the current period and the quota
> allows it, and `Strict` refuses the start.
- Defence in depth: beyond the operator decision, the worker API independently refuses
  starts with HTTP 429 `provider_quota_denied` when provider quota is exhausted.
