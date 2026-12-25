---
sidebar_position: 14
title: Job Session Integration
description: OpenCode session information in Job status
---

# Job Session Integration

Jobs expose OpenCode session information in their status, enabling tracking of token usage, cost, and session details.

Jobs and AgentSessions also support **display names** (`spec.displayName`): a human-readable name, independent of the object Name, changeable at any time without restarting the object. When a create request sends a display name and no explicit name, the server derives the object Name as `<display name as DNS label>-<agent name>` (shortened with a hash suffix past 63 characters); an explicit name is always kept.

## Session Info in Job Status

The controller populates the `status.session` field when the worker reports a session for the Job:

```bash
kubectl get job.kubeadp.io my-job -o jsonpath='{.status.session}'
```

```json
{
  "id": "ses_ff34a1b2...",
  "title": "kubeadp/my-namespace/my-job",
  "summary": {
    "messageCount": 15,
    "tokenUsage": { "input": 41000, "output": 4000, "reasoning": 0, "cache": 0 },
    "cost": "0.23",
    "filesChanged": 3,
    "additions": 120,
    "deletions": 45
  }
}
```

### Session Fields

| Field | Type | Description |
|-------|------|-------------|
| `id` | string | OpenCode session identifier |
| `title` | string | Session title used when creating the session (`kubeadp/<namespace>/<job-name>`) |
| `summary.messageCount` | int | Total messages in the session |
| `summary.tokenUsage` | object | Token consumption: `input`, `output`, `reasoning`, `cache` |
| `summary.cost` | string | Total estimated cost in USD (string for precision) |
| `summary.filesChanged` | int | Number of files modified |
| `summary.additions` | int | Lines added |
| `summary.deletions` | int | Lines removed |

:::info
The `summary` field is populated after the Job completes. It is not available during execution.
:::

## Querying Session Info

### Get session details

```bash
kubectl get job.kubeadp.io my-job -o jsonpath='{.status.session}' | jq
```

### Get token usage

```bash
kubectl get job.kubeadp.io my-job -o jsonpath='{.status.session.summary.tokenUsage}'
```

### Get cost

```bash
kubectl get job.kubeadp.io my-job -o jsonpath='{.status.session.summary.cost}'
```

### List jobs sorted by cost

```bash
kubectl get jobs.kubeadp.io -o custom-columns=NAME:.metadata.name,COST:.status.session.summary.cost
```

## Related

- [Job Timeout](job-timeout.md) — Limit job execution time
- [Job Stop](job-stop.md) — Stop running jobs via annotation
- [Live Agents](live-agents.md) — Persistent agents with session support
- [Architecture](../architecture.md) — Complete API reference