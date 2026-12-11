---
slug: /features/teams
sidebar_position: 7
title: Teams
description: Group Agents that work together and share a trust boundary
---

A **Team** is a namespaced record of a group of Agents that trust each other. It connects Agents that should work together — an orchestrator with its workers — and gives the mesh between them a shared credential.

## What a Team is

Agents of the same namespace that reference the same `spec.teamRef` become members of one team and **share a Secret** `kubeadp-group-<team>` (an API token and a jobset root key). With a shared credential, an orchestrator can call its workers and the two sides verify one another across the group.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Team
metadata:
  name: delivery
  namespace: agents
spec:
  displayName: Delivery Agents
  annotations:
    a2a.kubeadp.io/policy: allow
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

Every member can authenticate to every other member, so only group Agents that trust each other.

## Controller-maintained status

The controller keeps the Team's status up to date but does not create or gate the Agents:

- `MembersReady` — all referenced Agent members exist and are ready;
- `A2AReady` — each member advertises the same A2A policy;
- `QuotaOK` — total member spots used stay within the quota;
- `Ready` — the aggregate condition.

Members and orchestrators are listed in `status.members` and `status.orchestrators`, computed from the `Agent.spec.teamRef` of the namespace's Agents.

## Deleting a Team

A finalizer blocks deletion while members exist: you must delete (or repoint) the member Agents first. Deleting the last member of a team removes the shared Secret `kubeadp-group-<team>` as well.

## Rotating the shared credential

The members of a team share one API token and one jobset root key. Rotating the team credential is a coordinated operation that the controller performs for the whole group at once: see [Credentials](../reference/security/credentials.md).

See [Agent roles](agent-roles.md) for how teams drive agent-to-agent messaging and [Sessions](sessions.md) for how orchestrators use them.
