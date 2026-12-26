---
sidebar_position: 19
title: Task Tracker Bridge
---

# Task Tracker Bridge

The `tracker-bridge` subcommand connects an external task tracker (currently **Vikunja**) to kubeadp Jobs. It keeps no database or state of its own: everything is reconstructed from Job annotations after a restart.

## How It Works

- **Link annotations:** Every Job created by or linked to the bridge carries:
  - `kubeadp.io/tracker-task` — the task ID in the tracker
  - `kubeadp.io/tracker-url` — the HTTP(S) URL of the task (rendered in the console as a **Tracker Task** link when the scheme is `http` or `https`)
  - `kubeadp.io/tracker-reported` — the last state reported back to the tracker
- **Assignment (`task.assignee.created`):** When an allowed author assigns a task to a configured bot user and no Job exists yet for that task and agent, the bridge fetches the task details and creates a Job with a deterministic name derived from the task ID and agent name. Repeated webhooks are idempotent. The task title and body are converted to plain text and framed as external data.
- **Comments (`task.comment.created`):** When an allowed author comments on a linked task, the bridge appends an entry to `spec.actionRequests` with an ID derived from the comment ID so it is delivered at most once:
  - `message` while the Job is running or pending
  - `retry` (with the comment as prompt) when the Job is finished (`Completed` or `Failed`)
  - Events written by any configured bot user are dropped to prevent loops.
- **Write-back:** A controller-runtime reconciler watches linked Jobs and posts a comment plus swaps the configured label on transitions to `Running`, `Completed`, `Failed`, and `Stalled`. For finished jobs, the final report is truncated to 4 KiB (UTF-8 safe). The bridge never closes tasks. Errors from the tracker are retried with backoff without blocking other tasks.

## Security and Limits

- Webhook payloads are verified with HMAC-SHA256 in the `X-Vikunja-Signature` header (`401` on invalid or missing signature, `204` on unknown event names).
- Webhook bodies are limited to 1 MiB (`413` if exceeded).
- Outbound HTTP requests enforce timeouts and refuse redirects to different hosts.
- Tokens and the webhook signing secret are read from files and never logged.

## Configuration Example

```yaml
tracker:
  type: vikunja
  url: https://tasks.example.com
allowedAuthors:
  - alice
  - bob
agents:
  - user: bot-worker
    namespace: team-a
    agent: worker-1
    project: workspace
    model: opencode/big-pickle
    tokenFile: /etc/kubeadp-tracker/secrets/bot-worker-token
labels:
  inProgress: in-progress
  review: review
  failed: failed
webhookSecretFile: /etc/kubeadp-tracker/secrets/webhook-secret
```

The configuration is strictly decoded: unknown keys fail startup with a clear error.

## Helm Example

Create a Secret containing the webhook signing secret and each agent's API token:

```bash
kubectl create secret generic kubeadp-tracker-secrets \
  --from-literal=webhook-secret='change-me' \
  --from-literal=bot-worker-token='tk_...'
```

Enable the bridge in `values.yaml`:

```yaml
tracker:
  enabled: true
  secretName: kubeadp-tracker-secrets
  webhookSecretKey: webhook-secret
  config:
    tracker:
      type: vikunja
      url: https://tasks.example.com
    allowedAuthors:
      - alice
    agents:
      - user: bot-worker
        namespace: team-a
        agent: worker-1
        project: workspace
        model: opencode/big-pickle
        tokenKey: bot-worker-token
    labels:
      inProgress: in-progress
      review: review
      failed: failed
```

The chart creates a single-replica Deployment (`replicas: 1`, `strategy: Recreate` so two instances never double-post comments), Service, ConfigMap, ServiceAccount, and one namespaced Role/RoleBinding per configured agent namespace granting only `get`, `list`, `watch`, `create`, `update`, and `patch` on `jobs.kubeadp.io`. It reuses the controller image (`kubeadp.controller.image`) and rolls automatically on ConfigMap changes via a `checksum/config` pod annotation. If you rotate a token or the webhook secret in the Secret, restart the `tracker-bridge` Deployment so it reloads the updated files.

## Running Manually

```bash
kubeadp tracker-bridge \
  --config=/etc/kubeadp-tracker/config/config.yaml \
  --address=:8090 \
  --http-timeout=15s \
  --health-probe-bind-address=:8081
```
