# Teams

A **Team** is a named Kubernetes resource (`kubeadp.io/v1alpha1`, short name `tm`) that
gives a group of Agents in one namespace a stable identity: a display name, an optional
description, declared defaults and A2A policy, and a controller-maintained status. The
actual mesh mechanics between members — the shared `kubeadp-group-<group>` Secret (API
token and jobset root key), mutual authentication, and job delegation — are and remain
driven by the Agents' [`spec.peerGroup`](agent-roles.md#orchestrator-and-workers-peergroup).

Every Agent belongs to a team: `spec.teamRef.name` is required unless the Agent is created
from an `AgentTemplate` (`spec.templateRef`).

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
  role: orchestrator
  teamRef: {name: platform}
  peerGroup: platform
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: builder
spec:
  role: worker
  teamRef: {name: platform}
  peerGroup: platform
```

## Team spec

| Field | Meaning |
|-------|---------|
| `spec.displayName` | Human-readable name shown in the dashboard |
| `spec.description` | Free-form description |
| `spec.a2a.enabled` | Whether agent-to-agent communication is enabled within the team (default `true`) |
| `spec.a2a.maxMessageBytes` | Cap on A2A message size inside the team |
| `spec.a2a.rateLimit` | `requestsPerMinute` and `burst` for A2A traffic |
| `spec.defaults` | Default `templateRef`, `projects`, `engine`, `sandbox`, `maxConcurrentJobs` and `quota` for members |
| `spec.suspend` | Marks the team suspended |

The Team controller maintains **status only**: it does not rewrite member Agents. The
effective runtime behavior of the mesh (shared credentials, A2A authentication, jobset
keys) follows each Agent's `spec.peerGroup`; declaring `spec.a2a` or `spec.defaults` on
the Team records the intent but is not enforced on members by the controller.

## Team status

The controller computes the status from the Agents whose `spec.teamRef` points at the
Team:

```yaml
status:
  members:
    - {agent: lead, role: orchestrator, ready: true, activeJobs: 0, sessions: 1}
    - {agent: builder, role: worker, ready: true, activeJobs: 2}
  orchestrators: 1
  conditions:
    - {type: Ready, status: "True"}
    - {type: MembersReady, status: "True", reason: AllMembersReady}
    - {type: A2AReady, status: "True", reason: Enabled}
    - {type: QuotaOK, status: "True", reason: WithinQuota}
```

| Condition | Meaning |
|-----------|---------|
| `Ready` | The team is usable (`Suspended` when `spec.suspend` is set, `MembersNotReady` when members are not ready) |
| `MembersReady` | `AllMembersReady`, `NoMembers` or `MembersNotReady` |
| `A2AReady` | `Enabled` or `Disabled` (from `spec.a2a.enabled`) |
| `QuotaOK` | `WithinQuota` (a quota is declared and within bounds) |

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
`spec.peerGroup`. Agents that should share credentials must keep the same `peerGroup`
(see [peer groups](agent-roles.md#orchestrator-and-workers-peergroup)).

## The Teams page

The dashboard **Teams** page lists the teams of a namespace and each team's detail page
renders the computed topology: orchestrators with their sessions, the workers with their
readiness and active jobs, and the jobs running on the team with their origin. See
[Agent Roles and Sessions](agent-roles.md#teams) for the adopted-job labels and the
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

## Migrating peer-group-only setups

Agents created before Teams existed have only a `spec.peerGroup`. The one-shot migration
helper (`MigratePeerGroups` in `internal/controller/team_controller.go`) creates one Team
per distinct `peerGroup` in a namespace (a `default` Team for Agents without a group) and
sets `spec.teamRef` on every Agent, so existing namespaces can be brought under Team
management without touching each Agent by hand.
