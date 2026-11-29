# Concurrency & Quota

## Concurrency Control

Limit concurrent jobs per Agent when using rate-limited AI services:

```yaml
apiVersion: kubeopencode.io/v1alpha1
kind: Agent
metadata:
  name: rate-limited-agent
spec:
  profile: "Rate-limited agent for API-quota-constrained backends"
  executorImage: ghcr.io/kubeopencode/kubeopencode-agent-devbox:latest
  workspaceDir: /workspace
  serviceAccountName: kubeopencode-agent
  maxConcurrentJobs: 3  # Only 3 Jobs can run at once
```

When the limit is reached:
- New Jobs enter `Queued` phase instead of `Running`
- Queued Jobs automatically transition to `Running` when capacity becomes available
- Jobs are processed in approximate FIFO order

## Quota (Rate Limiting)

In addition to `maxConcurrentJobs` (which limits simultaneous running Jobs), you can configure `quota` to limit the rate at which Jobs can start using a sliding time window:

```yaml
apiVersion: kubeopencode.io/v1alpha1
kind: Agent
metadata:
  name: rate-limited-agent
spec:
  profile: "Rate-limited agent with sliding window quota"
  executorImage: ghcr.io/kubeopencode/kubeopencode-agent-devbox:latest
  workspaceDir: /workspace
  serviceAccountName: kubeopencode-agent
  quota:
    maxJobStarts: 10     # Maximum 10 job starts
    windowSeconds: 3600   # Per hour (sliding window)
```

## Quota vs MaxConcurrentJobs

| Feature | `maxConcurrentJobs` | `quota` |
|---------|----------------------|---------|
| What it limits | Simultaneous running Jobs | Rate of new Job starts |
| Time component | No (instant check) | Yes (sliding window) |
| Queued Reason | `AgentAtCapacity` | `QuotaExceeded` |
| Use case | Limit resource usage | API rate limiting |

Both can be used together for comprehensive control. When quota is exceeded, new Jobs enter `Queued` phase with reason `QuotaExceeded`.
