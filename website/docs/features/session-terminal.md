# Session Terminal

The **session terminal** lets you attach to the terminal of one live, supervised
[`AgentSession`](agent-roles.md) — watch it work in real time, and when authorized, type
into it. It is per-session, not per-pod: you see (and can write to) exactly the session you
attach to, through a WebSocket served by the orchestrator's `kubeadp-agent` daemon.

## What it does

- On connect, the daemon **replays the session's output ring** (the same buffered output the
  logs endpoint serves), then streams live output.
- Output arrives as binary frames; control and state information (attach acknowledgement,
  mode, session state, peer announcements) arrives as text JSON frames.
- Frames are capped at **64 KiB**.

## Per engine

| Engine | Transport | What a viewer gets |
|--------|-----------|--------------------|
| Claude Code (`claude-code`) | Shared PTY fan-out | A tap on the session's supervised PTY; the single writer feeds input into the same PTY |
| opencode | One TUI client per viewer | A sandboxed `opencode attach http://127.0.0.1:<serve port> --session <id> --dir <workdir>` client for each viewer; the server password is passed only in the child process environment |
| Antigravity (`antigravity`) | `pty-interactive` | `agy --conversation <id>` running as an interactive TUI in the supervised PTY (like Claude Code); `stream-json` remains the fallback transport. Two Antigravity processes never share one conversation |

## Read-only vs read-write

- Attach is **read-only (`ro`) by default**: you see output and state; your keystrokes are
  ignored.
- Requesting **write (`rw`)** gives you input, but there is **exactly one `rw` writer** per
  session at a time; further write requests are refused until the current writer detaches.
- Write access is an RBAC decision, not just a client preference (see below).

## Limits

| Limit | Value |
|-------|-------|
| Attachments per session | 4 (readers + the writer combined) |
| Idle timeout | 30 minutes (any traffic resets it; a viewer receiving output is not idle) |
| Frame size | 64 KiB (larger output chunks are split by the daemon) |
| Writers per session | 1 |

Reconnecting after an idle drop replays the ring, so you pick up where you left off.

## Dashboard and RBAC

The server proxies the terminal at
`/api/v1/namespaces/{ns}/agentsessions/{name}/terminal`. RBAC uses the
`agentsessions/terminal` subresource:

| Mode | Required permission |
|------|---------------------|
| Read-only attach | `get` on `agentsessions/terminal` |
| Write attach | `update` on `agentsessions/terminal` |

Every attach is audited with the `X-Kubeadp-Caller` header, which the proxy sets to your
identity. The terminal lives inside the session's section on the owning Agent's page (the
**Sessions** tab of an Agent that hosts `sessions`), not as a standalone shell.

## CLI

`kubeadp-cli session attach` attaches to a session through the same server route and honours the
same RBAC:

```bash
kubeadp-cli session attach <session-name> -n <namespace>           # read-only
kubeadp-cli session attach <session-name> -n <namespace> --write   # type into the session
```

- `--write` requires `update` on `agentsessions/terminal`.
- `Ctrl-]` detaches; in a read-only terminal `Ctrl-C` does too.
- The window size of the local terminal is sent with `--write`.
- `https://` servers are verified with the CA bundle of the CLI configuration (`auth login --ca-bundle`) and the public root certificates.
