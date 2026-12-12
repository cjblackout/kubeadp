---
slug: /features/teams
sidebar_position: 7
title: Teams
description: Group Agents that work together and share a trust boundary
---

A **Team** is a namespaced record of a group of Agents that trust each other. It connects Agents that should work together — an orchestrator with its workers — and drives the mesh between them.

## What a Team is

Agents of the same namespace that reference the same `spec.teamRef` become members of one team. Membership is what puts them on the same trust boundary: being in a team names your principal and gives you a defined relationship with the other members, and the operator generates the policy that lets members talk to each other.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Team
metadata:
  name: delivery
  namespace: agents
spec:
  displayName: Delivery Agents
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata: {name: orchestrator, namespace: agents}
spec:
  role: orchestrator
  teamRef: {name: delivery}
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata: {name: worker, namespace: agents}
spec:
  teamRef: {name: delivery}
```

An Agent must name a team (`spec.teamRef` is mandatory). A team can also carry defaults — a template reference, projects, engine, sandbox, concurrency and quota — that apply to its members when the member does not set them itself.

## What the operator does

- The controller computes the members from the namespace's `Agent.spec.teamRef` references and reports them in `status.members` and `status.orchestrators`, with each member's role, readiness, suspension and active jobs and sessions.
- It creates and reconciles an `A2APolicy` named `team-<name>`, owned by the Team, that lets the team's members talk to each other: a `team-mesh` rule allowing the message-plane actions (`send`, `reply`, `read-task`, `list`) between members, plus a `team-orchestrator-jobs-start` rule that lets the team's orchestrators start jobs on the team's workers.
- You can switch the team's mesh off with `spec.a2a.enabled: false` (default is on). The policy object is generated — never edit it by hand; copy its rules into your own `A2APolicy` to customize them.

## Controller-maintained status

The controller keeps the Team's status up to date but does not create or gate the Agents:

- `MembersReady` — all referenced Agent members exist and are ready;
- `A2AReady` — the team's A2A policy is in place and the members are wired into the mesh;
- `QuotaOK` — total member spots used stay within the quota;
- `Ready` — the aggregate condition.

## Deleting a Team

A finalizer blocks deletion while members exist: you must delete (or repoint) the member Agents first. Deleting the Team removes the generated `team-<name>` policy along with it.

See [Agent roles](agent-roles.md) for how teams drive agent-to-agent messaging and [Sessions](sessions.md) for how orchestrators use them. The messaging model itself is on [A2A messaging](../guides/a2a-messaging.md).
