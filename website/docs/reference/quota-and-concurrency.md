---
title: "Quota and concurrency"
sidebar_position: 4
slug: /features/concurrency-quota
description: How kubeadp bounds how many jobs run at once and how fast they start, with start-rate, concurrency and per-engine provider quota.
---

# Quota and concurrency

kubeadp gives you two levers to control how much work an Agent can do: **concurrency** (how many Jobs run at once) and **quota** (how many Jobs may start within a window). A third mechanism, **provider quota**, reads the usage limits your model provider reports and refuses or flags work when those limits are near their cap. Each engine (Antigravity, Claude Code, OpenCode) reports its own provider quota.

## Table of contents

- [Concurrency control](#concurrency-control)
- [Start-rate quota](#start-rate-quota)
- [Why a Job waits](#why-a-job-waits)
- [Provider-based quota](#provider-based-quota)
- [How the worker enforces provider quota](#how-the-worker-enforces-provider-quota)
- [Provider quota per engine](#provider-quota-per-engine)
- [The can-use calculation](#the-can-use-calculation)
- [Refresh, staleness and overrides](#refresh-staleness-and-overrides)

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

While the limit is reached, new Jobs wait in a FIFO queue (ordered by `status.queuedAt`) and get the `Queued` condition. They start as soon as a slot frees up. Keep the worker's parallelism at or above `maxConcurrentJobs` so the operator's accounting stays the single gate.

## Start-rate quota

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

Twenty job starts are allowed per hour. A `retry` counts as a start, so retrying a finished Job also consumes quota. While the window is exhausted, further Jobs wait with the `Queued` condition.

## Why a Job waits

Two different conditions report queuing, and their reasons differ:

- **`Queued`** reports a Job waiting for its **first start**. Uses the reasons `AgentAtCapacity` (the Agent's `maxConcurrentJobs` is reached), `QuotaExceeded` (the start-rate window is exhausted), or `AgentServerNotReady`.
- **`ActionQueued`** reports an **execution-starting action** (such as `retry` while the Agent is busy) that passed the admission checks and is waiting to run. Uses the reasons `WaitingForCapacity`, `WaitingForQuota`, `WaitingForAgent` (the Agent is suspended, in standby or not ready) and `WaitingForWorker` (the worker has not acknowledged yet).

A queued execution-starting action times out only after 30 minutes when the wait can never progress — for example when the Agent is suspended or the server is not ready. Killing or stopping the Job cancels the wait.

## Provider-based quota

Beyond the built-in start-rate pair, `spec.quota.provider` connects the Agent to the usage limits its model provider reports. The provider mode is configured on the Agent:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: my-agent
spec:
  engine: claude-code
  quota:
    provider:
      mode: warn
      minRefreshInterval: 10s
      staleAfter: 5m
      onStale: Deny
      accountKey: my-claude-account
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
| `Warn` (default) | Starts that exceed the allowance are **held** (phase `Pending`) until released |
| `Strict` | Starts the provider rejects are refused outright |

- **Audit**: a would-deny is stamped on the Job (`kubeadp.io/quota-audit` annotation) and an event, but the Job starts.
- **Warn**: the Job stays `Pending` with the `QuotaWarning` condition and reason `HeldForQuota`, rechecked every 10 minutes.
- **Strict**: the Job fails with the `QuotaDenied` condition and reason `ProviderQuotaDenied`.

`accountKey` identifies the provider account (for example an API key name or project id); when empty, the worker uses its default account.

## How the worker enforces provider quota

The operator and the worker share the same accounting. The operator makes the admission decision; the worker enforces the same provider settings through its own `[quota]` configuration, so a start the provider denies is refused with HTTP `429 provider_quota_denied`. Changing the provider settings (for example the budgets) re-renders that configuration and rolls the Agent so the worker picks them up.

The worker fetches fresh quota only on demand, subject to `minRefreshInterval` (default 60 s). `staleAfter` (default 6 h) decides when the cached snapshot counts as stale, and `onStale` (default `Allow`) decides whether a Job is admitted when no fresh snapshot could be obtained. A refresh that races a start within the worker's refresh rate limit answers `429` with a `Retry-After` header; wait before retrying.

## Provider quota per engine

Each engine reports the usage its own way; kubeadp normalises it into the same window shapes (`five_hour`, `weekly`, `requests_per_minute`, `tokens_per_minute`, `budget`). Snapshots are kept per engine and account.

| Engine | How quota is read | Windows you get |
|--------|-------------------|-----------------|
| Antigravity | Native probe (`antigravity -p "/usage"`); buckets are grouped by model class (for example "Gemini Models", "Claude and GPT models") | `five_hour`, `weekly` per group, enforced |
| Claude Code | A minimal probe reads the `rate_limit_event` from the `claude` binary's stream-json output | `five_hour`, `weekly` (7-day reported as weekly) for the account |
| OpenCode | The configured providers in the OpenCode config are probed; limits come from response headers (`anthropic-ratelimit-*`, `x-ratelimit-*`, `x-litellm-*`) or the OpenRouter key endpoint | `five_hour`/`weekly` for Anthropic, `requests_per_minute`/`tokens_per_minute` for OpenAI-compatible, `budget` for LiteLLM and OpenRouter |

The operator's decision considers the `five_hour` and `weekly` windows with your thresholds; the per-minute and budget windows are reported alongside and help you see why a burst was limited.

## The can-use calculation

For the two decision windows, the provider computes a **can-use** percentage that decides the allowance:

- **Minimum remaining**: a window counts as exhausted when its remaining percentage drops below `minRemainingPercent` (default 10 for `five_hour`, 5 for `weekly`).
- **Reserve**: `reservePercent` is subtracted from what remains, keeping headroom for interactive use.
- **Pacing (weekly only)**: with `pacing: true`, the weekly window is only usable when the used amount is at or below the pace for the week elapsed — after `n` of 7 days the allowance is `min(100, n * 100 / 7)` percent, so using everything on day one consumes the week early.
- **Can-use %**: the smallest usable fraction across the windows, expressed as a percentage. A start that would push usage past it is the violation that `Audit` records, `Warn` holds and `Strict` refuses.

## Refresh, staleness and overrides

The dashboard quota tab shows the `five_hour` and `weekly` bars with the can-use percentage and a pending marker when a refresh is in flight. The view refreshes **only** when you press the refresh button — it does not poll.

A Job held in `Warn` mode carries the label and condition marking the hold; releasing it happens in three ways:

- add the override annotation, which releases the hold so the Job proceeds through normal admission once;
- remove the warning label or re-apply the Job;
- wait for the 10-minute recheck to admit the Job once quota frees up.

```bash
kubectl annotate job my-job kubeadp.io/quota-override="true"
```

The override annotation only has an effect in `Warn` mode. Callers can start an overridden Job only when they hold `update` on the `jobs/quota-override` subresource (the operator and admin roles have it). See the [REST authorization](../reference/security/authorization.md) for the subresource matrix.

From the CLI, the same view is available as:

```bash
kubeadp-cli agent quota my-agent -n my-namespace
kubeadp-cli agent quota-refresh my-agent
```
