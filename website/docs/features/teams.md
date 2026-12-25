# Teams

A **Team** is a named Kubernetes resource (`kubeadp.io/v1alpha1`, short name `tm`) that
gives a group of Agents in one namespace a stable identity: a display name, an optional
description, a declared A2A policy, and a controller-maintained status. The
actual mesh mechanics between members — mutual authentication and job
delegation — use the Agents' `spec.teamRef`; the A2A mesh authenticates through
the kubeadp server as the central authority, and every Agent has its own API
token Secret (`<name>-kubeadp`) read only by the controller, the server and that
Agent. There is no shared team Secret.

Every Agent belongs to a team: `spec.teamRef.name` is required on every Agent, also when it is
created from an `AgentTemplate` (`spec.templateRef`). An Agent never inherits a team from its template.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Team
metadata:
  name: platform
spec:
  displayName: Platform Team
  description: Orchestrator and worker agents for platform work
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: lead
spec:
  hosts: [sessions]
  teamRef: {name: platform}
  teamRef:
    name: platform
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: builder
spec:
  hosts: [jobs]
  teamRef: {name: platform}
  teamRef:
    name: platform
```

## Team spec

| Field | Meaning |
|-------|---------|
| `spec.displayName` | Human-readable name shown in the dashboard |
| `spec.description` | Free-form description |
| `spec.a2a.enabled` | Whether agent-to-agent communication is enabled within the team (default `true`). When `false`, members of the team cannot message, reply to or see each other in the directory, regardless of any allow rule |

The Team controller maintains **status only**: it does not rewrite member Agents. The
effective runtime behavior of the mesh (shared credentials, A2A authentication, jobset
keys) follows each Agent's `spec.teamRef`. `spec.a2a.enabled: false` is enforced by the
operator when it compiles the policy bundle: it yields built-in deny rules for the team
that stop members from messaging, replying to or reading each other's tasks, even when a
custom allow rule covers the same team.

## Team status

The controller computes the status from the Agents whose `spec.teamRef` points at the
Team:

```yaml
status:
  members:
    - {agent: lead, hosts: [sessions], ready: true, activeJobs: 0, sessions: 1}
    - {agent: builder, hosts: [jobs], ready: true, activeJobs: 2}
  orchestrators: 1
  conditions:
    - {type: Ready, status: "True"}
    - {type: MembersReady, status: "True", reason: AllMembersReady}
    - {type: A2AReady, status: "True", reason: Enabled}
```

| Condition | Meaning |
|-----------|---------|
| `Ready` | The team is usable (`MembersNotReady` when members are not ready, `AllMembersSuspended` when all are suspended). A suspended member does not count |
| `MembersReady` | `AllMembersReady`, `NoAgents`, `MembersNotReady` or `AllMembersSuspended` |
| `A2AReady` | `Enabled` or `Disabled` (from `spec.a2a.enabled`) |

## Deleting a Team

A Team with members cannot be deleted: a finalizer (`kubeadp.io/team-members`) keeps the
object and the `Ready` condition flips to `False` with reason `MembersExist` while any
Agent still references it. Move or delete the member Agents first (see below), then the
Team deletes normally.

## Moving an Agent between teams

The REST API can rewrite an Agent's `spec.teamRef` to another Team:

```
POST /api/v1/namespaces/{ns}/teams/{team}/members/{agent}/move   # body: {"targetTeam": "..."}
```

The move updates only the Team membership record; it does not change the Agent's
`spec.teamRef`. Agents that should share credentials must keep the same `teamRef`
(see [peer groups](agent-roles.md#orchestrator-and-workers-peergroup)).

## The Teams page

The dashboard **Teams** page lists the teams of a namespace and each team's detail page
renders the computed topology: orchestrators with their sessions, the workers with their
readiness and active jobs, and the jobs running on the team with their origin. See
[Agent Roles and Sessions](agent-roles.md#teams) for the origin labels and the
per-team view details.

## REST API

Team reads are computed views over Agents, sessions and jobs (the `agents` subresource
`teams`); Team CRUD writes the `Team` resource:

| Route | Authz | Meaning |
|-------|-------|---------|
| `GET /api/v1/namespaces/{ns}/teams` | `agents/teams` `list` | Computed team views of the namespace |
| `GET /api/v1/namespaces/{ns}/teams/{group}` | `agents/teams` `get` | One computed team view |
| `POST /api/v1/namespaces/{ns}/teams` | `teams` `create` | Create a Team |
| `PUT /api/v1/namespaces/{ns}/teams/{group}` | `teams` `update` | Update a Team spec |
| `DELETE /api/v1/namespaces/{ns}/teams/{group}` | `teams` `delete` | Delete a Team (refused `409 team_has_members` while members exist) |
| `POST /api/v1/namespaces/{ns}/teams/{team}/members/{agent}/move` | `teams` `update` | Move an Agent to another Team |

From the CLI:

```
kubeadp-cli team ls [-n ns]                 # list teams
kubeadp-cli team describe <group> [-n ns]   # members, sessions, jobs and health of one team
```

## Upgrading from `spec.peerGroup`

> **Breaking change:** `Agent.spec.peerGroup` has been removed and `Agent.spec.teamRef` is now mandatory. Before upgrading, create the corresponding `Team` resource in the namespace and set `spec.teamRef.name` on each `Agent`.
