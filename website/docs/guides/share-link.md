---
slug: /features/share-link
sidebar_position: 12
title: Share Link
description: Give anyone a browser terminal into your Agent — no Kubernetes credentials required
---

# Agent Share Link

Share your Agent's web terminal with anyone — no Kubernetes credentials required.

## Why Share Links?

When an Agent developer sets up a coding assistant, they often need to share access with people who don't have (or shouldn't have) direct Kubernetes cluster access:

| Scenario | Description |
|----------|-------------|
| **Developer → QA** | Share a terminal so QA can interact with the agent directly |
| **Demo / Presentation** | Give stakeholders a live terminal URL for a demo |
| **External Collaboration** | Grant temporary access to contractors or partners |
| **Slack / ChatOps** | Post a terminal link in Slack for quick access |

Share links provide a standalone terminal page at `/s/{token}` — no admin UI, no login, just the terminal.

## Quick Start

Enable sharing on any Agent:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: team-agent
spec:
  # ... other fields ...
  share:
    enabled: true
```

Or use the CLI:

```bash
kubeadp-cli agent share team-agent -n default
```

Output:

```
Share link enabled for agent default/team-agent

Agent:  default/team-agent
Active: true
Token:  <generated-token>
Path:   /s/<generated-token>
```

The consumer opens `https://<your-server>/s/<generated-token>` in a browser and gets a full-screen terminal.

## Configuration

### Full Example

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: team-agent
spec:
  share:
    enabled: true
    expiresAt: "2026-05-01T00:00:00Z"   # Link expires at this time
    allowedIPs:                           # Only these IPs can access
      - "10.0.0.0/8"
      - "192.168.1.0/24"
```

### Field Reference

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `enabled` | bool | `false` | Enable/disable the share link |
| `expiresAt` | string | — | RFC3339 timestamp; link becomes invalid after this time |
| `allowedIPs` | []string | — | CIDR ranges allowed to access; empty = all IPs |

## CLI Usage

```bash
# Enable share link
kubeadp-cli agent share <agent-name> -n <namespace>

# Disable share link
kubeadp-cli agent unshare <agent-name> -n <namespace>
```

Options (`expiresAt`, `allowedIPs`) are set on the Agent spec (`spec.share.expiresAt`, `spec.share.allowedIPs`) instead of CLI flags.

## How It Works

1. When `spec.share.enabled` is set to `true`, the **controller** generates a 256-bit cryptographically random token
2. The token is stored in a Kubernetes Secret named `{agent-name}-share` with an OwnerReference to the Agent
3. The **server** exposes three routes outside the auth middleware:
   - `GET /s/{token}` — Standalone terminal HTML page
   - `GET /s/{token}/info` — Agent info (name, namespace)
   - `GET /s/{token}/terminal` — WebSocket terminal connection
4. The terminal connection uses the **server's own ServiceAccount** for pod exec (no user credentials needed)
5. When share is disabled, the Secret is deleted and the token becomes invalid immediately

## Common Scenarios

### Developer → QA Handoff

Set up an Agent with the project codebase, enable sharing with a sprint-bound expiry, and post the link in the team channel. When QA is done, disable the link:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: qa-review-agent
  namespace: qa
spec:
  profile: "QA review agent for feature-xyz"
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  contexts:
    - name: codebase
      type: Git
      git:
        repository: https://example.org/qateam/qa-app.git
        ref: feature/xyz
      mountPath: code
  credentials:
    - name: api-key
      secretRef:
        name: ai-credentials
        key: api-key
      env: OPENCODE_API_KEY
  share:
    enabled: true
    expiresAt: "2026-04-20T00:00:00Z"   # Expire after the sprint
```

```bash
kubeadp-cli agent share qa-review-agent -n qa
# Share link enabled for agent qa/qa-review-agent
```

After QA is done:

```bash
kubeadp-cli agent unshare qa-review-agent -n qa
```

### External Access with IP Restriction

Grant external contractors access while restricting to their office IP range; access from any other IP returns `403 Forbidden`:

```yaml
spec:
  share:
    enabled: true
    allowedIPs:
      - "203.0.113.0/24"    # Contractor office IP range
      - "198.51.100.0/24"   # VPN exit IPs
    expiresAt: "2026-05-01T00:00:00Z"
```

### GitOps-Managed Shared Agent

With GitOps (Argo CD, Flux), the share configuration is declarative and version-controlled. The token is generated automatically and stored in a Secret; the ready-to-use URL is reported in the Agent's status:

```bash
kubeadp-cli get agent team-agent -n platform -o json | jq -r '.status.share.url'
```

## Token Rotation

To rotate a share token, disable and re-enable sharing:

```bash
kubeadp-cli agent unshare team-agent
kubeadp-cli agent share team-agent
```

A new token is generated each time sharing is enabled.

## Status

The Agent status tracks share link state:

```yaml
status:
  share:
    secretName: team-agent-share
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
| `AgentNotReady` | False | Agent is not ready (e.g., deployment unhealthy) |

## Security

| Measure | Detail |
|---------|--------|
| **Token strength** | 256 bits (32 bytes `crypto/rand`), brute-force infeasible |
| **Token storage** | Kubernetes Secret (encrypted at rest in etcd) |
| **Token scope** | Only grants terminal access — no API operations |
| **IP restriction** | Optional CIDR allowlist via `allowedIPs` |
| **Expiry** | Optional time-based expiration via `expiresAt` |
| **Rate limiting** | Server throttles concurrent share requests |
| **Cleanup** | Secret has OwnerReference — deleted when Agent is deleted |
| **Audit** | Terminal access logged via Kubernetes Events on the Agent |

> **Important**: The token in the URL is the sole credential. Anyone with the URL has terminal access. Share it through secure channels, and use `expiresAt` and `allowedIPs` for additional protection.

## Networking

The share URL must be reachable by the consumer — ensure your Ingress, HTTPRoute, or LoadBalancer exposes the kubeadp server. The server port is `2746` by default. For local testing:

```bash
kubectl port-forward -n kubeadp-system svc/kubeadp-server 2746:2746
```

## Monitoring

Share link access is logged as Kubernetes Events on the Agent object:

```bash
kubectl get events --field-selector involvedObject.name=team-agent -n platform
```
