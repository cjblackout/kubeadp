---
title: "Quota and concurrency"
sidebar_position: 4
slug: /features/concurrency-quota
description: How kubeadp bounds how many jobs run at once and how fast they start, with start-rate and provider-based quota.
---

# Quota and concurrency

kubeadp gives you two levers to control how much work an Agent can do: **concurrency** (how many jobs run at once) and **quota** (how many jobs may start within a window). This page explains both, how their queues behave, and how provider-based quota with enforcement modes changes the picture.

## Table of contents

- [Concurrency control](#concurrency-control)
- [Quota: start-rate limiting](#quota-start-rate-limiting)
- [Retries and the queue](#retries-and-the-queue)
- [Quota vs maxConcurrentJobs](#quota-vs-maxconcurrentjobs)
- [Provider-based quota with enforcement modes](#provider-based-quota-with-enforcement-modes)
- [How Warn mode and overrides work](#how-warn-mode-and-overrides-work)
- [The calculation: pacing, reserve and can-use](#the-calculation-pacing-reserve-and-can-use)
- [Refresh staleness and the dashboard](#refresh-staleness-and-the-dashboard)

## Concurrency control

`spec.maxConcurrentJobs` caps how many Jobs an Agent runs at the same time:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: my-agent
spec:
  maxConcurrentJobs: 3
```

With the limit reached, new Jobs wait in a queue and get the condition `Queued`, running as soon as a slot frees up. The queue is FIFO, ordered by `status.queuedAt`.

## Quota: start-rate limiting

`spec.quota` limits how many Jobs may **start** within a time window, as a pair of fields:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: my-agent
spec:
  quota:
    maxJobStarts: 20
    windowSeconds: 3600
```

Twenty job starts are allowed per hour. While the window is exhausted, further Jobs wait with the condition `Queued`.

## Retries and the queue

A Job that gets queued (initial start or an action such as `retry` while the Agent is busy) shows `ActionQueued` and waits. The condition reasons tell you why:

| Reason | Meaning |
|--------|---------|
| `WaitingForCapacity` | The Agent's `maxConcurrentJobs` is reached |
| `WaitingForQuota` | The quota window is exhausted |
| `WaitingForAgent` | The Agent is suspended, in standby, or not ready |
| `WaitingForWorker` | The worker has not acknowledged yet |

A queued execution-starting action (such as `retry`) times out only after 30 minutes when the wait can never progress — for example when the Agent is suspended or the server is not ready. Killing or stopping the Job cancels the wait.

Keep the worker's parallelism at or above `maxConcurrentJobs` and `maxJobStarts` so the operator's accounting stays the single gate.

## Quota vs maxConcurrentJobs

The two counters are independent and both must pass for a Job to start:

| Setting | What it limits | Queued reason |
|---------|----------------|---------------|
| `maxConcurrentJobs` | Jobs running **at once** | `AgentAtCapacity` |
| `quota.maxJobStarts` / `quota.windowSeconds` | Jobs **starting** per window | `QuotaExceeded` |

## Provider-based quota with enforcement modes

Beyond the built-in start-rate pair, `spec.quota.provider` connects kubeadp to a quota provider that decides whether a job start is allowed. The provider mode is configured on the Agent:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: my-agent
spec:
  quota:
    provider:
      mode: warn
      minRefreshInterval: 10s
      staleAfter: 5m
      onStale: Deny
      windows:
        fiveHour:
          minRemainingPercent: 20
      budgets:
        fiveHour:
          tokens: 1000
        weekly:
          tokens: 5000
```

| Mode | Behavior |
|------|----------|
| `Off` | No provider enforcement; the start-rate pair (if any) still applies |
| `Audit` | Provider decisions are recorded, nothing is refused |
| `Warn` (default) | Starts are allowed but flagged as violations |
| `Strict` | Starts the provider rejects are refused outright |

A job that is refused carries the annotation `kubeadp.io/quota-override: "true"` to bypass the provider decision, when the caller is authorized (see below).

The worker itself enforces the same accounting through its `[quota]` configuration section, so a start the provider denies is refused with HTTP `429 provider_quota_denied`. The worker fetches fresh quota only on demand, subject to `minRefreshInterval`; `staleAfter`/`onStale` control what happens when the cached view is stale. Budget changes roll the Agent so the worker picks them up.

## How Warn mode and overrides work

- **Warn mode**: the start is allowed and the dashboard records it as over the budget. Operators see compliance before switching to `Strict`.
- **Override**: mark a job to bypass the provider:

```bash
kubectl annotate job my-job kubeadp.io/quota-override="true"
```

Only callers holding `update` on the `jobs/quota-override` subresource (the operator and admin roles have it) can start an overridden job. See the [REST authorization](../reference/security/authorization.md) for the subresource matrix.

## The calculation: pacing, reserve and can-use

The provider computes a **can-use** percentage that decides the allowance:

- **Pacing**: the weekly window is paced so usage is spread over the week. After `n` days of a 7-day window, the allowed amount is `min(100, n * 100 / 7)` percent — using 100% on day one consumes the week early.
- **Reserve**: each window keeps a reserve (`reservePercent`, plus the `minRemainingPercent` floor) that the calculation subtracts from what remains.
- **Can-use %**: the smallest fraction of budget that can be used over the windows, minus the reserve, expressed as a percentage.
- **Violation**: a start that would push usage past the can-use allowance is a violation (recorded in `Audit`/`Warn`, refused in `Strict`).

## Refresh staleness and the dashboard

The dashboard quota tab shows the five-hour and weekly bars with the can-use percentage and a pending marker when a refresh is in flight. The view refreshes **only** when you press the refresh button — it does not poll. If a refresh races a start within 5 seconds, the worker can answer `429` with a `Retry-After` header; wait before retrying.

From the CLI, the same view is available as:

```bash
kubeadp-cli agent quota my-agent -n my-namespace
kubeadp-cli agent quota-refresh my-agent
```
