---
title: Capacity and quota
description: "Combine concurrency caps, start-rate limits, and provider quota windows to keep Agents responsive and within budget."
sidebar_position: 10
---

# Capacity and quota

kubeadp protects Agent pods and model accounts with three independent gates evaluated in order before a Job runs. If you leave all three unset, an Agent can start as many concurrent Jobs as arrive and quickly exhaust pod memory or hit provider rate limits.

## How the three layers work together

1. **Parallel capacity (`spec.maxConcurrentJobs`):** caps how many Jobs run simultaneously in the Agent pod. Extra Jobs stay `Queued` until a running Job finishes.
2. **Start-rate limit (`spec.quota.maxJobStarts` / `windowSeconds`):** caps how many Jobs may *start* within a rolling window, smoothing bursts even when Jobs finish quickly.
3. **Provider quota (`spec.quota.provider`):** checks remaining allowance reported by the model provider across rolling windows (`fiveHour`, `weekly`) at admission time and before starting queued Jobs.

**Worked example:** Suppose an Agent has `maxConcurrentJobs: 2`, `maxJobStarts: 4` with `windowSeconds: 300`, and `provider.windows.fiveHour.minRemainingPercent: 10` (`enforcement: Warn`). If 6 Jobs are submitted at `10:00`:

- Jobs 1 and 2 start immediately (`running = 2`, starts in window = `2/4`).
- Jobs 3–6 wait in `Queued` because `maxConcurrentJobs` is full.
- At `10:02`, Jobs 1 and 2 finish, so Jobs 3 and 4 start (`starts in window = 4/4`).
- At `10:03`, Job 3 finishes, but Jobs 5 and 6 stay `Queued` until `10:05` when the 5-minute window opens.
- If the provider reports only `8%` left in the five-hour window at `10:05`, Jobs 5 and 6 are held (`Pending`, reason `HeldForQuota`) instead of starting.

**Recommended starting point:** Set `maxConcurrentJobs: 2`–`4` based on pod CPU/memory, leave `maxJobStarts` unset until you see bursty CronJobs or webhook triggers, and start provider quota in `Warn` (or `Audit` while measuring usage) with `fiveHour.minRemainingPercent: 10`.

## Configure concurrency and start rate

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: limited-agent
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  maxConcurrentJobs: 4
  quota:
    maxJobStarts: 10
    windowSeconds: 60
```

Apply the manifest and watch `kubeadp_agent_capacity` and `kubeadp_agent_queue_length` metrics (or `kubectl get jobs.kubeadp.io`) to confirm Jobs queue when all 4 slots are busy.

## Configure provider quota enforcement

Enable `spec.quota.provider` so the admission webhook and controller evaluate the worker's normalized quota snapshot.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: budgeted-agent
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  quota:
    provider:
      enforcement: Warn
      staleAfter: 6h
      minRefreshInterval: 60s
      windows:
        fiveHour:
          minRemainingPercent: 10
          pacing: true
        weekly:
          minRemainingPercent: 5
```

The table below answers what each enforcement mode does when quota is exhausted or unreadable.

| Mode | Behavior | Situation to use it |
| --- | --- | --- |
| `Off` | No provider quota check; Jobs and sessions are admitted. | Self-hosted or unlimited local model endpoints. |
| `Audit` | Records a would-deny annotation and event, then schedules the Job anyway. | Measuring real consumption before enforcing limits. |
| `Warn` (default) | Accepts the Job with a warning and holds it (`Pending`, reason `HeldForQuota`). | Shared team accounts where bursts should pause rather than fail. |
| `Strict` | Refuses Job creation at admission and fails queued Jobs with `QuotaDenied`. | Hard cost or SLA boundaries where over-quota runs must fail fast. |

If the controller itself is unreachable during admission, the webhook uses `failurePolicy: Ignore` so Job creation is not blocked.

## Common capacity and quota settings

The table below answers when to change each capacity and quota field.

| Setting | Default | Situation to change it |
| --- | --- | --- |
| `spec.maxConcurrentJobs` | Unset (bounds `1`–`64`) | Agent pods OOM or run slowly under concurrent builds. |
| `spec.quota.maxJobStarts` | Unset | Webhooks or CronJobs launch rapid bursts of short Jobs. |
| `spec.quota.windowSeconds` | Unset | Pair with `maxJobStarts` to set the rolling window length. |
| `spec.quota.provider.enforcement` | `Warn` | Switch to `Audit` while tuning thresholds, or `Strict` for hard stops. |
| `spec.quota.provider.accountKey` | Empty (worker default) | Multiple Agents share one engine across different billing accounts. |
| `spec.quota.provider.staleAfter` | `6h` | Mark stale snapshots unreliable sooner on fast-moving accounts. |
| `spec.quota.provider.minRefreshInterval` | `60s` | Reduce refresh calls if the provider throttles status probes. |
| `controller.quotaHeldRefreshInterval` (Helm) | `10m` | Recheck held Jobs more or less frequently after a window resets. |

## Check quota status

```bash
kubectl get agent budgeted-agent -o jsonpath='{.status.conditions[?(@.type=="QuotaOK")]}'
```

You see `status: "True"` when quota is healthy and within configured thresholds.

## Limits

- `spec.maxConcurrentJobs` must be between `1` and `64`.
- `spec.quota` merges field by field with the Agent's template (Agent wins).
- Quota overrides (`kubeadp.io/quota-override`) are enforced by the chart's `quota-override` `ValidatingAdmissionPolicy`.

## Related pages

- [Templates and defaults](./templates-and-defaults.md)
- [Monitoring](./monitoring.md)
- [Conditions and reasons](../reference/conditions-and-reasons.md)
