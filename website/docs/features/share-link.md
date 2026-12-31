# Session Share Link

Share an AgentSession's terminal with anyone — no Kubernetes credentials required.

## Why Share Links?

| Scenario | Description |
|----------|-------------|
| **Developer → QA** | Share a terminal so QA can interact with the session directly |
| **Demo / Presentation** | Give stakeholders a live terminal URL for a demo |
| **External Collaboration** | Grant temporary access to contractors or partners |
| **Slack / ChatOps** | Post a terminal link in Slack for quick access |

A share link provides a standalone terminal page at `/s/{token}` — no admin UI,
no login, just the terminal.

## Quick Start

Enable sharing on an AgentSession:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: team-session
spec:
  agentRef:
    name: team-agent
  project: web-app
  model: opencode/big-pickle
  share:
    enabled: true
```

Or use the CLI:

```bash
kubeadp-cli session share team-session -n default --expires-in 24h
```

The consumer opens `https://<your-server>/s/<generated-token>` in a browser and
gets a full-screen terminal.

## Configuration

### Full Example

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: team-session
spec:
  agentRef:
    name: team-agent
  project: web-app
  model: opencode/big-pickle
  share:
    enabled: true
    expiresAt: "2026-05-01T00:00:00Z"   # Link expires at this time
    allowedIPs:                          # Only these IPs can access
      - "10.0.0.0/8"
      - "192.168.1.0/24"
    readOnly: true                       # Read-only terminal (default)
```

### Field Reference

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `enabled` | bool | `false` | Enable/disable the share link |
| `expiresAt` | string | — | RFC3339 timestamp; link becomes invalid after this time |
| `allowedIPs` | []string | — | CIDR ranges allowed to access; empty = all IPs |
| `readOnly` | bool | `true` | Read-only terminal (**true** drops all input; **false** allows typing) |

## CLI Usage

```bash
# Enable share link
kubeadp-cli session share <session-name> -n <namespace>

# Disable share link
kubeadp-cli session unshare <session-name> -n <namespace>
```

Options (`expiresAt`, `allowedIPs`, `readOnly`) are set on the AgentSession spec
(`spec.share.*`) instead of CLI flags.

## How It Works

1. When `spec.share.enabled` is set to `true`, the **controller** generates a
   256-bit cryptographically random token.
2. The token is stored in a Kubernetes Secret named `{session-name}-share` with
   an OwnerReference to the AgentSession.
3. The **server** exposes routes outside the auth middleware:
   - `GET /s/{token}` — Standalone terminal HTML page
   - `GET /s/{token}/info` — Session info (name, namespace)
   - `GET /s/{token}/terminal` — WebSocket terminal connection
4. The terminal is bridged directly to the session's orchestrator
   (`/api/v1/sessions/{name}/attach`). It is read-only by default: binary and
   resize input is dropped unless `readOnly: false`.
5. When sharing is disabled, the Secret is deleted and the token becomes
   invalid immediately.

## Token Rotation

To rotate a share token, disable and re-enable sharing:

```bash
kubeadp-cli session unshare team-session
kubeadp-cli session share team-session
```

A new token is generated each time sharing is enabled.

## Status

The AgentSession status tracks share link state:

```yaml
status:
  share:
    secretName: team-session-share
    url: /s/<generated-token>
    active: true
  conditions:
    - type: ShareReady
      status: "True"
      reason: Active
      message: "Share link is active"
```

The `ShareReady` condition reflects the current state:

| Reason | Status | Description |
|--------|--------|-------------|
| `Active` | True | Share link is active and accessible |
| `Expired` | False | Share link has passed its `expiresAt` time |
| `NotReady` | False | The session is not ready |

## Security

| Measure | Detail |
|---------|--------|
| **Token strength** | 256 bits (32 bytes `crypto/rand`), brute-force infeasible |
| **Token storage** | Kubernetes Secret (encrypted at rest in etcd) |
| **Token scope** | Only grants terminal access — no API operations |
| **Read only** | Read-only by default; typing requires `readOnly: false` |
| **IP restriction** | Optional CIDR allowlist via `allowedIPs` |
| **Expiry** | Optional time-based expiration via `expiresAt` |
| **Cleanup** | Secret has an OwnerReference — deleted when the session is deleted |
| **Audit** | The server writes a log line (session, agent, mode, client IP) when a shared terminal connection starts, and a line for every denial; nothing is recorded as a Kubernetes Event |

> **Important**: The token in the URL is the sole credential. Anyone with the
> URL has terminal access. Share it through secure channels, and use
> `expiresAt`, `allowedIPs` and `readOnly` for additional protection.
