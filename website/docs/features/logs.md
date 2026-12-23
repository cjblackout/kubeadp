# Logs

kubeadp separates what an agent *said* from what the platform *did* while running it. Every
job's log output is classified into two **planes**:

| Plane | Content |
|-------|---------|
| `data` | The engine transcript — what the model saw and produced (assistant messages, tool calls, tool output) |
| `control` | Operational lines — worker lifecycle, provider requests, sandbox setup, quota decisions, process exit |

Classification is allow-list based: a line is `data` only when it belongs to the engine
transcript; everything else is `control`. This keeps prompt/completion content and
operational noise independently accessible.

## Worker log endpoints

Each worker serves two log endpoints:

```
GET /api/v1/jobs/{id}/log?plane=data|control|all&offset=<n>&format=raw|json&follow=1
GET /api/v1/logs?plane=control&job=<id>&level=&since=<dur>&q=<text>&follow=1
```

- The **Transcript** tab of a job shows the session of the engine in readable form,
  for every engine: texts as markdown, one row per tool with its input and output,
  thoughts folded, and the final report below. The icon at its top right shows the
  log as the engine wrote it. The API returns the same with `job-log?format=json`
  (typed entries and the offset to read on from) and `report`.
- The **job log** endpoint defaults to `plane=data` (the transcript). `plane=control`
  returns only the operational lines of that job; `plane=all` returns both, preserving the
  original ordering. `offset` resumes from a line number and `follow=1` streams.
- The **agent-level log** endpoint defaults to `plane=control` and can filter by job,
  level, age (`since`) and a text query (`q`), or stream with `follow=1`.

## Operator REST API

The operator server exposes the worker logs and the raw pod logs:

| Route | Meaning |
|-------|---------|
| `GET /api/v1/namespaces/{ns}/agents/{name}/worker/logs` | Proxies the worker's agent-level log endpoint; `plane` defaults to `control` |
| `GET /api/v1/namespaces/{ns}/jobs/{name}/logs` | Streams the Job's log from the worker of its Agent |
| `GET /api/v1/namespaces/{ns}/agents/{name}/pods` | Lists the Agent's pods and containers |
| `GET /api/v1/namespaces/{ns}/agents/{name}/pods/{pod}/logs` | Streams one pod's logs (`container`, `tail=N`, `follow=true` as SSE) |

The pod log handler falls back to the pod's default container when the named container
does not exist. Both log routes are covered by the
[authorization matrix](../security.md#rest-api-authorization-matrix) (`agents/worker/logs`
and `agents/pods/log`).

## Dashboard

The **Logs** tab on an Agent page shows both sources side by side:

- **Control-plane logs** — the worker log stream with job, level and text filters.
- **Pod logs** — a pod and container selector, a tail window (100/500/1000 lines), a
  follow toggle, and in-stream search. Streaming uses server-sent events, so the view
  updates live and reconnects on drops.

From the CLI, `kubeadp-cli job logs <job>` prints the Job's log from its worker.
