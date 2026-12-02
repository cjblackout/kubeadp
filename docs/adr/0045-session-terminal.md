# ADR 0045: Session Terminal

## Status
Accepted

## Context
Supervised interactive sessions (`AgentSession`s on orchestrators) run headless. Today the
only ways to observe or interact with them are the output ring exposed through the logs
endpoint and message injection (`agentsessions/input`). Orchestrator pods also expose a
pod-level web terminal (ttyd), but that is the *pod*, not a *session*: it gives a shell next
to the sessions rather than the terminal of a specific session, and it exists only for
worker-style Agents.

Users need to attach to the terminal of one specific live session — to watch it work, and
occasionally to type into it — without SSH-ing into the pod and without restarting anything.

## Decision

### 1. Attach WebSocket on the daemon

The daemon serves `GET /api/v1/sessions/{name}/attach` as a WebSocket:

- On connect, the daemon **replays the output ring** (the same ring the log endpoint
  serves), then streams live output.
- Session output travels as **binary frames**; **control and state frames are text JSON**
  (attach acknowledgement, mode changes, session state, peer announcements, errors).
- Frame size is capped at **64 KiB**; the daemon splits larger output chunks across frames.

### 2. Attachment modes and limits

- The default mode is **read-only (`ro`)**: the viewer sees output and session state but its
  input is ignored.
- A client may request **write (`rw`)**; there is **exactly one `rw` writer** per session at
  a time. Additional write requests are refused until the current writer detaches.
- A session allows at most **4 attachments** (readers and the writer combined).
- A connection that is idle for **30 minutes** is dropped (any traffic resets the idle
  timer; a read-only viewer receiving output is not idle).
- Every attach is **audited** with the `X-Kubeadp-Caller` header, which the server sets to
  the impersonated caller identity when proxying the WebSocket.

### 3. Per-engine transport

- **claude** — shared PTY fan-out. The session already runs in a supervised PTY; every
  viewer taps that same PTY, and the single `rw` writer feeds input into it.
- **opencode** — one TUI client per viewer. For each viewer the daemon spawns a sandboxed
  client process:
  `opencode attach http://127.0.0.1:<serve port> --session <id> --dir <workdir>`
  The OpenCode server password is passed to the child process **only via its environment** —
  never on the command line and never to the browser.
- **agy** — a new interactive transport `pty-interactive`. The session runs
  `agy --conversation <id>` as an interactive TUI in the supervised PTY, like claude; the
  existing `stream-json` transport is kept as the fallback (and remains the path used by
  Jobs). Two agy processes never share one conversation: at any time at most one agy
  process owns a conversation, so attaching never spawns a second process on it.

### 4. Dashboard proxy and RBAC

The server proxies the WebSocket at
`/api/v1/namespaces/{ns}/agentsessions/{name}/terminal`. RBAC uses the new
`agentsessions/terminal` subresource:

- `get` on `agentsessions/terminal` authorizes a **read-only** attach;
- `update` on `agentsessions/terminal` authorizes a **write** attach.

The proxy forwards `X-Kubeadp-Caller` so the daemon's audit records the human (or
automation) behind the connection.

The Agent page shell stays for worker Agents only: the session terminal lives on the
AgentSession page, and the existing pod web terminal on the Agent page (`agents/terminal`)
remains the terminal for worker Agents.

## Consequences

- One WebSocket contract covers all three engines; the per-engine differences live entirely
  behind the daemon.
- Ring replay gives a viewer immediate context without scrolling back through logs.
- The single-writer rule means write access must be taken and released deliberately; the UX
  for requesting and stealing the write lock is **planned**.
- The 4-attachment and 30-minute-idle limits keep daemon resource use bounded; a viewer that
  needs longer simply reconnects and gets the ring replayed.
- `pty-interactive` gives agy sessions a real interactive surface while preserving
  `stream-json` for automation; sessions pick the transport explicitly, and switching a
  session's transport restarts that session's process.
