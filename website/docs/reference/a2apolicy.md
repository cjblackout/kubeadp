---
title: "A2A policy"
sidebar_position: 6
slug: /features/a2a-policy
description: Every field of the A2APolicy resource — the policy that authorizes agent-to-agent traffic.
---

# A2A policy

An `A2APolicy` is the only authorization object for agent-to-agent traffic. It is a namespaced resource (`kubeadp.io/v1alpha1`, short name `pol`) whose rules say which principals may send messages, read tasks, interrupt sessions or control jobs, and under which conditions.

## How decisions are made

The mesh is **default deny**: a request is allowed only when at least one rule with the `Allow` effect matches it, and it is refused when no `Allow` matches. An explicit `Deny` rule always wins over any `Allow`, no matter the order. Rules are evaluated in the order you write them, and a request that matches no rule is denied.

A policy whose rules cannot be compiled is not silently ignored — it fails closed. The `Ready` condition reports the problem, and until it is valid the policy contributes nothing to the bundle, so traffic it would have allowed stays denied.

## Actions

Each rule governs one or more actions. An empty `actions` list means the rule governs every action.

| Action | What it permits |
|--------|-----------------|
| `send` | Send a message to another principal |
| `reply` | Reply to a message received from another principal |
| `read-task` | Read the task state of another principal's run |
| `list` | List tasks or directory entries |
| `interrupt` | Interrupt another principal's run |
| `jobs:start` | Start a job on a worker Agent |
| `jobs:control` | Control (pause, resume, kill, message) jobs on a worker Agent |

A *principal* is one of three kinds: an Agent, an AgentSession, or a Job. Selectors and rules match on principals, not on pods.

## Principal selectors

`from` and `to` are selectors that pick the sender and the target side of a rule. A selector with no fields set matches anything; a rule with no `from` matches any sender, and a rule with no `to` matches any target. A selector must set at least one field.

| Field | Matches |
|-------|---------|
| `team` | Principals whose hosting Agent belongs to this Team (the Agent's `spec.teamRef`) |
| `agent` | The hosting Agent by name |
| `role` | The hosting Agent's role (`worker` or `orchestrator`) |
| `principalKind` | The principal kind: `agent`, `session` or `job` |
| `labels` | The hosting Agent's labels |
| `spiffe` | The principal's SPIFFE ID (glob) when the cluster maps ServiceAccounts to SPIFFE identities |

The `labels` map matches the labels of the hosting Agent, such as `kubeadp.io/a2a-lineage` which the operator stamps on a job's or session's lineage.

## Rule fields

A rule declares a decision for an action from one selector to another, optionally gated by a condition and a lifetime.

| Field | Required | Description |
|-------|----------|-------------|
| `name` | yes | Identifies the rule; used in audit records and deny messages |
| `effect` | yes | `Allow` or `Deny` |
| `from` | no | Sender selector; unset matches any sender |
| `to` | no | Target selector; unset matches any target |
| `actions` | no | The actions this rule governs; empty means every action |
| `when` | no | A CEL condition the request and principals must satisfy |
| `ttl` | no | How long the rule stays active, for example `24h` |

## The `when` condition

`when` is a CEL expression. The rule matches only when the expression evaluates to `true`, in addition to the `from` and `to` filters — all three must match. An absent `when` matches always.

The expression may use the comparison operators `==`, `!=`, `<`, `<=`, `>`, `>=`, the logical operators `&&`, `||`, `!`, parentheses, and literals (integers, quoted strings, `true` and `false`). It reads the request and both principals:

| Object | Fields |
|--------|--------|
| `request` | `hop`, `size`, `time` (Unix epoch in seconds), `state` |
| `sender` | `team`, `role`, `principalKind`, `namespace`, `name`, `agent`, `spiffe` |
| `target` | `team`, `role`, `principalKind`, `namespace`, `name`, `agent`, `spiffe` |

Strings compare lexicographically and numbers numerically; a field that is missing evaluates to the empty string or zero. An expression that cannot be compiled fails the rule closed. Anything beyond this subset (for example `in`, `has`, `contains`, `startsWith`, `matches`, `now`) is a compile error.

## Time to live

`ttl` bounds how long a rule is active. The clock starts when the `A2APolicy` is created; once the TTL elapses the rule is dropped from the bundle and stops matching, so you can give a temporary arrangement (for example an emergency access grant) a lifetime without needing to remember to revoke it.

## Status

The controller watches `A2APolicy` objects and keeps their status current:

| Field | Description |
|-------|-------------|
| `conditions` | The `Ready` condition: `True` when every rule is valid, `False` with the reason `InvalidRule` when one is not |
| `observedGeneration` | The most recent spec generation the operator processed |
| `bundleRevision` | The revision of the operator's policy bundle this policy's rules were compiled into |
| `error` | A human-readable summary of the first problem that made the policy not `Ready` |

## Policies the operator writes for you

Two kinds of `A2APolicy` objects are generated and owned by the operator. Do not edit them — they are reconciled back to their source, so your change is lost. To customize their behaviour, copy the rules you need into your own `A2APolicy`.

- **`team-<team>`** — owned by the Team, one per team. It lets members of the same team talk to each other: a `team-mesh` rule allowing `send`, `reply`, `read-task` and `list` between members, plus a `team-orchestrator-jobs-start` rule that lets an orchestrator of the team start jobs on the team's workers.
- **`lineage-<uid>`** — owned by a session or a root job, one per lineage. It lets a job or session talk to its parent and to its children: a `lineage-mesh` rule for the message-plane actions along the lineage, and a `lineage-root-control` rule that authorizes `jobs:control` from the owner of the lineage.

Both carry the label `kubeadp.io/managed: "true"` so you can tell them apart from your own policies.

## A complete example

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: A2APolicy
metadata:
  name: delivery-mesh
  namespace: agents
spec:
  rules:
    - name: team-messages
      effect: Allow
      from:
        team: delivery
        role: worker
      to:
        team: delivery
      actions: [send, reply, read-task, list]
      when: "request.size < 1048576"
      ttl: 720h
```

## Realistic examples

### Team members messaging each other

The simplest policy mirrors what teams enable by default. It allows every member of the `delivery` team to send messages to every other member:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: A2APolicy
metadata:
  name: delivery-messages
  namespace: agents
spec:
  rules:
    - name: delivery-mesh
      effect: Allow
      from: {team: delivery}
      to: {team: delivery}
      actions: [send, reply, read-task, list]
```

### An orchestrator controlling its workers

This policy lets the `lead` orchestrator start jobs on and control the jobs of the `build` team's workers, and nothing else. Note that the `team-<team>` generated policy already grants the start path; write this one explicitly when you need a different team layout or a stricter scope.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: A2APolicy
metadata:
  name: lead-controls-build
  namespace: agents
spec:
  rules:
    - name: lead-starts-build
      effect: Allow
      from: {agent: lead, role: orchestrator}
      to: {team: build, role: worker}
      actions: [jobs:start]
    - name: lead-controls-build
      effect: Allow
      from: {agent: lead, role: orchestrator}
      to: {team: build, role: worker, principalKind: job}
      actions: [jobs:control]
```
