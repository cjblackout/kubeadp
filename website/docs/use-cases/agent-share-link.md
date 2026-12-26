# Sharing Agent Session Terminals

This guide walks through common patterns for sharing AI agent session terminal access with team members, stakeholders, and external collaborators.

## Overview

kubeadp's share link feature generates a unique URL that provides direct terminal access to an `AgentSession` — no Kubernetes credentials, no admin UI, no login. The consumer opens the URL in a browser and gets a full-screen terminal. Links are read-only unless `spec.share.readOnly` is `false`.

This is useful when:

- A platform team manages the cluster but product teams need session access
- A developer wants QA to verify agent behavior interactively
- A manager or stakeholder needs to see a live demo
- External contractors need temporary terminal access

## Scenario 1: Developer → QA Handoff

The developer runs a session on an Agent that hosts sessions, enables sharing, and posts the link in the team's Slack channel.

### Agent and Session Configuration

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: qa-review-agent
  namespace: qa
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  profile: "QA review agent for feature-xyz"
  kubeadpImage: ghcr.io/cjblackout/kubeadp-agent:2026.12.2
  workspaceDir: /workspace
  credentials:
    - name: api-key
      secretRef:
        name: ai-credentials
        key: api-key
      env: OPENCODE_API_KEY
---
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: qa-review-session
  namespace: qa
spec:
  agentRef:
    name: qa-review-agent
  project: web-app
  model: opencode/big-pickle
  share:
    enabled: true
    expiresAt: "2026-04-20T00:00:00Z"   # Expire after the sprint
```

Or enable sharing on an existing session via CLI:

```bash
kubeadp-cli session share qa-review-session -n qa --expires-in 24h
# Output:
# Link:   https://kubeadp.example.com/s/abc123...
# State:  active
# Mode:   read-only
# Expiry: 2026-04-20T00:00:00Z
```

Post in Slack: *"QA review session for feature-xyz is ready: https://kubeadp.example.com/s/abc123..."*

### After QA is done

```bash
kubeadp-cli session unshare qa-review-session -n qa
```

## Scenario 2: External Access with IP Restriction

Grant access to external contractors while restricting to their office IP range:

```yaml
spec:
  share:
    enabled: true
    allowedIPs:
      - "203.0.113.0/24"    # Contractor office IP range
      - "198.51.100.0/24"   # VPN exit IPs
    expiresAt: "2026-05-01T00:00:00Z"
```

Access from any IP outside these ranges returns a `403 Forbidden` error.

## Scenario 3: GitOps-Managed Shared Session

For teams using GitOps (Argo CD, Flux), the share configuration is declarative and version-controlled:

```yaml
# team-session.yaml (in your GitOps repo)
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: team-session
  namespace: platform
spec:
  agentRef:
    name: team-agent
  project: web-app
  model: opencode/big-pickle
  share:
    enabled: true
    # No expiry — always available
    # No IP restriction — internal network only (enforced by Ingress/NetworkPolicy)
```

The share token is generated automatically and stored in the Secret `{session-name}-share`. The ready-to-use URL is reported in the session's status; team members retrieve it with:

```bash
kubeadp-cli get session team-session -n platform -o json | jq -r '.status.share.url'
```

## Tips

### Token Security

- The URL itself is the credential — treat it like a password
- Use `expiresAt` to limit the window of access
- Use `allowedIPs` when sharing with external parties
- Keep links read-only (`readOnly` defaults to `true`) unless the consumer must type; the CLI `--allow-typing` flag switches to read-write
- Rotate tokens by disabling and re-enabling: `kubeadp-cli session unshare <name> && kubeadp-cli session share <name>`

### Networking

- The share URL must be reachable by the consumer — ensure your Ingress, HTTPRoute, or LoadBalancer exposes the kubeadp server
- The server port is `2746` by default
- For local testing: `kubectl port-forward -n kubeadp-system svc/kubeadp-server 2746:2746`

### Monitoring

Share link access is logged in the kubeadp server's logs: the server writes a line with the session, the agent, the mode and the client IP when a shared terminal connection starts, and a line for every denial (expired token, unknown share, IP not allowed). No Kubernetes Events are recorded.

## Related

- [Session Share Link (Feature Reference)](../features/share-link.md) — Field reference and status details
- [Live Agents](../features/live-agents.md) — Agent deployment and lifecycle
- [Persistence & Lifecycle](../features/persistence.md) — Suspend, resume, and standby
