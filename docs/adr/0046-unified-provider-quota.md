# ADR 0046: Unified Provider Quota

## Status
Accepted

## Context
`Agent.spec.quota` today is a **start-rate** limiter (`maxJobStarts` /
`windowSeconds`): it limits how often jobs may start, not how much provider
capacity they consume. Each engine reports usage in its own native shape
(the worker's `GET /api/v1/quota` buckets), but the platform cannot reason
across engines about whether a job *should* start — the operator cannot ask
"does this Agent have provider headroom right now?" in a uniform way.

The `agent-run` CLI already schedules and records quota evaluations against
engines. The platform needs one model that the operator, the worker, the
dashboard, and the CLI all share.

## Decision

### 1. Normalised snapshot model

All provider usage is normalised into a single **snapshot** shape, regardless
of engine:

- `source` — where the data comes from: `native` (reported by the
  provider/engine itself), `ledger` (tracked locally by kubeadp), or `none`
  (no data available).
- `via` — how it was obtained: `probe` (a deliberate API call measured the
  provider), `passive` (observed from run output/events), or `ledger`
  (accounted locally).
- `windows` — one entry per applicable window out of
  `five_hour`, `weekly`, `requests_per_minute`, `tokens_per_minute`,
  `budget`, each carrying used/remaining as a percentage.

Snapshots are timestamped; consumers decide from the age of the snapshot
(see `staleAfter`/`onStale` below).

### 2. Providers

- **agy** — agy's own quota, **per group**.
- **claude** — `rate_limit_event` utilization from **every stream-json run**
  is folded into the unified windows (`five_hour`; claude's seven-day window
  maps to `weekly`). A **probe** is a one-turn call that measures the
  provider directly.
- **opencode** — a **loopback header tap** (spend/rate-limit headers observed
  on the loopback proxy) plus a **`max_tokens=1` probe** plus **provider
  endpoints** where available; **no budgets needed**. When opencode runs
  behind **LiteLLM**, the spend headers are the only facts available.
- **ledger** with budgets — **opt-in**: the platform's own usage ledger can
  enforce locally configured budgets, accounting usage as runs happen.

### 3. The calculation

Per window, used/remaining are percentages. From the windows:

- **Weekly pace**: after `n` days of the weekly period, the allowed weekly
  consumption is `allowed_used = min(100, n * 100 / 7)` percent. The
  **pace headroom** is `allowed_used - used` for the weekly window.
- **can-use%**: the minimum remaining percentage **over all windows**,
  **minus the reserve** (a configured percentage held back).
- **Violation rules**: a window with remaining ≤ 0 is exhausted; the weekly
  window is additionally violated when used exceeds the pace allowance
  (negative pace headroom); `can-use% ≤ 0` means a start may not proceed.

### 4. Modes: Off / Audit / Warn / Strict

Exactly four modes; **Warn is the default**:

| Mode | Behaviour |
|------|-----------|
| `Off` | No provider quota evaluation. |
| `Audit` | Schedules and records quota evaluations (like the agent-run CLI). Nothing is held or failed; decisions are recorded. |
| `Warn` (default) | A start that would violate is **held**: the Job CR is created with the label `kubeadp.io/quota-warning` and waits. It proceeds when patched with the annotation `kubeadp.io/quota-override="true"`, or when the Job is re-applied (a new generation re-evaluates). |
| `Strict` | A violating start **fails the Job at once** (reason `QuotaDenied`). |

### 5. Refresh, staleness, and the dashboard

- The snapshot is **refreshed before every start decision**, but **at most
  once per `minRefreshInterval`**.
- **The dashboard never refreshes by itself** — it renders the last recorded
  snapshot and its age; refreshes happen only as part of operator decisions
  (or explicit operator/CLI requests).
- `staleAfter` bounds the age of a snapshot a decision may rely on;
  `onStale` selects the behaviour when data is older. The exact
  `onStale` option set is **planned**.

### 6. Defence in depth

Quota is enforced at two independent layers:

1. **Operator admission** — the start decision (hold / fail / proceed)
   happens in the controller before a job reaches the worker.
2. **Worker API** — the daemon independently refuses starts when provider
   quota is exhausted, returning **HTTP 429 `provider_quota_denied`**.

A path that bypasses the operator therefore still cannot overspend.

### 7. Metrics

- `kubeadp_quota_remaining_percent`
- `kubeadp_quota_can_use_percent`
- `kubeadp_quota_decisions_total`

## Consequences

- The existing start-rate quota (`maxJobStarts`/`windowSeconds`) is
  unchanged and additive; provider quota answers a different question
  ("may this consume provider capacity") than the old one ("may another
  job start now").
- Probe-based refresh costs one minimal provider call per refresh window,
  bounded by `minRefreshInterval`.
- Warn as the default means clusters that configure provider quotas get a
  hold-and-review workflow rather than hard failures; `Off` remains
  available, and clusters that never set `spec.quota.provider` see no
  change in behaviour.
- Engine-specific quota facts (agy groups, claude rate-limit events,
  opencode/LiteLLM headers) are hidden behind the snapshot model, so the
  operator, worker, dashboard, and CLI all consume one shape.
