---
title: Messaging policies
description: "Authorize Agent-to-Agent messages and run-initiated Job actions with default-deny A2APolicy rules and audit logging."
sidebar_position: 14
---

# Messaging policies

Messaging (A2A) between Agents, AgentSessions, and Jobs is **default-deny**: any request without a matching `Allow` rule is refused, and any matching `Deny` rule overrides every `Allow`. Define permissions in namespaced `A2APolicy` resources. If you create no `A2APolicy`, runs cannot send messages to each other or start Jobs via the server API.

## Two common policy examples

### 1. Let a Team's sessions message its Job workers and start Jobs

Use this starter policy so interactive sessions in team `platform` can coordinate with worker Jobs in the same team and launch new Jobs:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: A2APolicy
metadata:
  name: platform-team-messaging
  namespace: platform
spec:
  rules:
    - name: allow-session-to-team-jobs
      effect: Allow
      from:
        team: platform
        principalKind: session
      to:
        team: platform
        role: jobs
      actions: [send, reply, read-task, list]
    - name: allow-session-start-jobs
      effect: Allow
      from:
        team: platform
        principalKind: session
      actions: [jobs:start]
```

### 2. Block cross-team messaging explicitly

Use a `Deny` rule to guarantee that no run in `staging` can message or interrupt Agents in `production`, even if a broader `Allow` exists:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: A2APolicy
metadata:
  name: deny-staging-to-prod
  namespace: staging
spec:
  rules:
    - name: block-staging-to-prod
      effect: Deny
      from:
        team: staging
      to:
        team: production
      actions: [send, reply, read-task, list, interrupt]
```

After applying a policy, verify `kubectl get a2apolicy <name> -o jsonpath='{.status.conditions[?(@.type=="Ready")]}'` shows `status: "True"`.

## Actions and selectors

The table below answers what each `actions` token permits (leaving `actions` empty matches all actions).

| Action | Meaning |
| --- | --- |
| `send`, `reply`, `read-task`, `list` | Send, reply to, read, and list messages in the mesh. |
| `interrupt` | Interrupt a running target. |
| `jobs:start` | Create a new Job through the server API using the run's ServiceAccount token. |
| `jobs:control` | Control existing Jobs over the cluster plane. |

Each `from` or `to` selector must set at least one field: `team`, `agent`, `role` (`jobs` or `sessions`), `principalKind` (`agent`, `session`, or `job`), `labels`, or `spiffe`. Use `when` (CEL expression) to filter on `request.hop`, `request.size`, `request.time`, `request.state`, `sender.*`, and `target.*`, or `ttl` (for example `1h`) to expire temporary rules automatically.

## Enable audit logging

Record who sent or read what and the policy decision (without message content) in `KubeadpConfig/cluster`:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: KubeadpConfig
metadata:
  name: cluster
spec:
  a2a:
    audit:
      enabled: true
```

## Common messaging settings

The table below answers when to change each messaging policy field.

| Setting | Default | Situation to change it |
| --- | --- | --- |
| `A2APolicy.spec.rules[].effect` | Required (`Allow` or `Deny`) | Add an explicit `Deny` when an exception must override broader `Allow` rules. |
| `A2APolicy.spec.rules[].actions` | Empty (all actions) | Restrict a rule to least privilege (for example only `send` and `reply`). |
| `A2APolicy.spec.rules[].when` | Unset | Enforce hop limits, payload size caps, or attribute-based guards. |
| `A2APolicy.spec.rules[].ttl` | Unset | Grant temporary debugging or incident access that expires automatically. |
| `KubeadpConfig.spec.a2a.audit.enabled` | `false` | Log policy decisions and message metadata for security audits. |

## Limits

- `Deny` always wins over `Allow`; no matching `Allow` means denied.
- A Team with `Team.spec.a2a.enabled: false` blocks all messaging for its members regardless of any `A2APolicy` allow rule.
- Runs cannot call their own Agent's HTTP listener directly; mesh calls go through the server with projected `kubeadp-mesh` tokens.

## Related pages

- [Projects and teams](./projects-and-teams.md)
- [Monitoring](./monitoring.md)
- [Messaging](../user-guide/messaging.md)
- [Security model](../concepts/security-model.md)
