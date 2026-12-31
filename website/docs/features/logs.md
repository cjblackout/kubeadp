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

## Worker log endpoint

Each worker serves the log of a job:

```
GET /api/v1/jobs/{id}/log?plane=data|control|all&offset=<n>&format=raw|json&follow=1
```

- The **Transcript** tab of a job shows the session of the engine in readable form,
  for every engine: texts as markdown, one row per tool with its input and output,
  thoughts folded, and the final report below. The icon at its top right shows the
  log as the engine wrote it. The API returns the same with `job-log?format=json`
  (typed entries and the offset to read on from) and `report`.
- The **job log** endpoint defaults to `plane=data` (the transcript). `plane=control`
  returns only the operational lines of that job; `plane=all` returns both, preserving the
  original ordering. `offset` resumes from a line number and `follow=1` streams.

## Operator REST API

The operator server exposes the job logs and the raw pod logs:

| Route | Meaning |
|-------|---------|
| `GET /api/v1/namespaces/{ns}/jobs/{name}/logs` | Streams the Job's log from the worker of its Agent |
| `GET /api/v1/namespaces/{ns}/agents/{name}/pods` | Lists the Agent's pods and containers |
| `GET /api/v1/namespaces/{ns}/agents/{name}/pods/{pod}/logs` | Streams one pod's logs (`container`, `tail=N`, `previous=true`, `sinceSeconds=N`, `follow=true` as SSE) |
| `GET /api/v1/system/logs` | Lists the control-plane sources of this release |
| `GET /api/v1/system/logs/{pod}` | Streams one pod's logs of this release with the same parameters |

The pod log handler falls back to the pod's default container when the named container
does not exist. `sinceSeconds` bounds the read to that many seconds before now; an
absent or invalid value is ignored and a value beyond seven days is capped.
`follow=false` answers the lines as text, `follow=true` streams them as server-sent
events. The pod routes are covered by the
[authorization matrix](../security.md#rest-api-authorization-matrix)
(`agents/pods` and `agents/pods/log`); the system log routes require
`kubeadpconfigs/logs` get and are for administrators.

## System logs page (console)

The console has a **Logs** page (`/logs`, System section of the sidebar) for the
control plane of the running release and the control-plane log of the agents:

- **Sources** — the source selector has two groups. **Control Plane** lists the
  control-plane pods of this release: Controller, Server and Tracker (the pods of
  the release the server itself runs in), readable by administrators only
  (`kubeadpconfigs/logs` get, see the
  [authorization matrix](../security.md#rest-api-authorization-matrix)). **Agents**
  (only with one namespace selected) lists all agents of the namespace together as
  one source (**All Agents**) or a single agent; it uses the caller's existing right
  to read the agents and their pod logs (`agents/pods/log` get). The default
  selection is all control-plane sources. The sidebar entry is shown when the caller
  may read at least one source; a caller that may read none sees a Not Permitted
  notice.
- **Screen** — the selected sources are shown in one read-only terminal screen as
  one log in a single time order across all sources: lines without a time stay at
  the front, and unstructured lines (stack traces, init output) keep the time and
  level of the entry that started them. Reconnecting a stream never shows a line
  twice. The screen offers in-screen search, **Follow** (keeps the screen at the
  end of the log; scrolling up pauses the view and new lines arrive without moving
  it, **Jump to End** resumes following), **Copy** and **Download** of the shown
  lines, and links for the Jobs and Sessions the lines carry. A counter shows how
  many of the loaded lines match the filters. These lines carry no message contents
  and no tokens. An agent that does not answer contributes a single warning while
  the rest keeps working.
- **Filters** — the filters combine with AND and are kept in the page link:
  **Source** (multi-select), **Level** (minimum; Debug shows everything),
  **Object**, **Job**, **Session**, **Time Range** (mapped to `sinceSeconds` on the
  server), **Text** (plain or regular expression; an invalid expression is marked)
  and **Field** (key=value). Active filters show as removable chips, and
  **Clear Filters** removes them all. A **Previous Container** toggle appears when
  a single pod source that has restarted is selected.

## Dashboard

The **Logs** tab on an Agent page shows the pod log of the agent in the same shared
terminal screen: the screen, in-screen search, Follow, links, Copy and Download, and
the level, job, session, time, text and field filters (kept in the link). The
control-plane log events of the worker are on the **Logs** page (Agents source).

From the CLI, `kubeadp-cli job logs <job>` prints the Job's log from its worker.
