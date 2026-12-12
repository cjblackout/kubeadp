---
slug: /features/session-terminal
sidebar_position: 9
title: Sessions
description: Interactive agent sessions on orchestrator Agents, and how to attach to their terminal
---

An **AgentSession** (alpha) declares one supervised, interactive session on an [orchestrator Agent](agent-roles.md). It is not a Job: a session is a long-lived engine conversation with a live terminal, engine links and a dashboard cockpit. This page describes what a session is, how its terminal attach works, and the session information Jobs expose in their status.

## What a session is

A session is served by the orchestrator's `kubeadp-agent` process. The controller applies it live through its API when the orchestrator advertises `sessions.apply` in `Agent.status.worker.features` (older orchestrators fall back to a ConfigMap; the pod rolls only for `repo` or `instructions` changes). The Agent's page shows a **session cockpit**: create a new session, see the running ones, and open their terminals.

A session always runs with the **engine of the Agent it references** — there is no per-session engine override. Sessions exist on orchestrator Agents only; a session on a worker Agent is refused.

## The session terminal

Attach to the terminal of one live session — watch it work in real time and, when authorized, type into it. Attach is **per-session, not per-pod**: you see exactly the session you attach to, through a WebSocket served by the orchestrator's `kubeadp-agent` process.

On connect, the orchestrator **replays the session's output ring** (the same buffered output the logs endpoint serves), then streams live output. Output arrives as binary frames; control and state information (attach acknowledgement, mode, session state, peer announcements) arrives as text JSON frames. Frames are capped at 64 KiB.

### Per engine

| Engine | Transport | What a viewer gets |
|--------|-----------|--------------------|
| Claude Code (`claude-code`) | Shared PTY fan-out | A tap on the session's supervised PTY; the single writer feeds input into the same PTY |
| OpenCode | One TUI client per viewer | A sandboxed `opencode attach http://127.0.0.1:<serve port> --session <id> --dir <workdir>` client for each viewer; the server password is passed only in the child process environment |
| Antigravity (`antigravity`) | `pty-interactive` | `agy --conversation <id>` running as an interactive TUI in the supervised PTY (like Claude Code); `stream-json` remains the fallback transport. Two Antigravity processes never share one conversation |

### Read-only vs read-write

- Attach is **read-only (`ro`) by default**: you see output and state; your keystrokes are ignored.
- Requesting **write (`rw`)** gives you input, but there is **exactly one `rw` writer** per session at a time; further write requests are refused until the current writer detaches.
- Write access is an RBAC decision, not just a client preference.

### Limits

| Limit | Value |
|-------|-------|
| Attachments per session | 4 (readers + the writer combined) |
| Idle timeout | 30 minutes (any traffic resets it; a viewer receiving output is not idle) |
| Frame size | 64 KiB (larger output chunks are split by the orchestrator) |
| Writers per session | 1 |

Reconnecting after an idle drop replays the ring, so you pick up where you left off.

### Terminal attach from the dashboard and CLI

The server proxies the terminal at `/api/v1/namespaces/{ns}/agentsessions/{name}/terminal`. RBAC uses the `agentsessions/terminal` subresource:

| Mode | Required permission |
|------|---------------------|
| Read-only attach | `get` on `agentsessions/terminal` |
| Write attach | `update` on `agentsessions/terminal` |

Every attach is audited with the `X-Kubeadp-Caller` header, which the proxy sets to your identity. The session terminal lives inside the session's section on the owning Agent's page.

`kubeadp-cli session attach` attaches through the same server route and honours the same RBAC:

```bash
kubeadp-cli session attach <session-name> -n <namespace>
```

The connection is read-only by default; it becomes read-write when the caller also has `update` permission on `agentsessions/terminal`.

## Session info in Job status

Jobs that reference an Agent (`agentRef`) expose session information in their status, enabling tracking of token usage, cost and session details. When the Job runs, the controller populates `status.session`:

```bash
kubectl get job my-job -o jsonpath='{.status.session}'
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

The `summary` is populated **after the Job completes**; it is not available during execution. Template Jobs (an AgentTemplate `templateRef`) do **not** have session info — the `session` field is populated for `agentRef` Jobs only.

| Field | Description |
|-------|-------------|
| `id` | Session identifier |
| `title` | Session title used when creating the session (`kubeadp/<namespace>/<job-name>`) |
| `summary.messageCount` | Total messages in the session |
| `summary.tokenUsage` | Token consumption: `input`, `output`, `reasoning`, `cache` |
| `summary.cost` | Total estimated cost in USD (string for precision) |
| `summary.filesChanged` | Number of files modified |
| `summary.additions` / `deletions` | Lines added / removed |

### Querying session info

```bash
kubectl get job my-job -o jsonpath='{.status.session}' | jq
kubectl get job my-job -o jsonpath='{.status.session.summary.tokenUsage}'
kubectl get job my-job -o jsonpath='{.status.session.summary.cost}'
kubectl get jobs -o custom-columns=NAME:.metadata.name,COST:.status.session.summary.cost
```

See [Jobs](job-model.md) for the Job model, [Agent roles](agent-roles.md) for sessions on orchestrators, and [Observability](../guides/observability.md) for logs and cost tracking.
