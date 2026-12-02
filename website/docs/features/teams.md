# Teams

A **team** is a named [`peerGroup`](agent-roles.md#orchestrator-and-workers-peergroup) of
Agents in one namespace: one orchestrator plus the worker Agents it delegates to. The
existing peer-group mechanics — the shared `kubeadp-group-<group>` Secret (API token and
jobset root key), mutual authentication between members, and `agent-run --remote` job
delegation — are the foundation. The Teams feature builds the team workflow on top of them:
a dashboard page, adopted jobs with origin labels, team-scoped grants, and secret rotation.

## peerGroup as a team

Setting the same `spec.peerGroup` on one orchestrator and several worker Agents forms the
team:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: lead
spec:
  role: orchestrator
  peerGroup: team
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: builder
spec:
  role: worker
  peerGroup: team
```

Members share the Secret `kubeadp-group-team`; it is created by the first member, owned by
all, and deleted with the last. Joining the group drops the member's own standalone
`<agent>-kubeadp` Secret. The orchestrator's sessions start jobs on team workers with
`agent-run --remote`, authenticating with the shared group token.

## The Teams page

The dashboard gains a **Teams** page that lists the peer groups of a namespace and, per
team, its members and their roles, the shared secret (age, never its contents), and the jobs
running on the team. It is a view over the same data the API already serves — no new source
of truth.

## Adopted jobs and their origin labels

A job an orchestrator starts on a team worker is *adopted* by the team: the Teams page shows
it alongside the worker's own jobs. Each adopted Job carries **origin labels** recording
which orchestrator and which session (or jobset) produced it, so a job started by the team
is distinguishable from a job submitted directly to the worker. The exact label names are
**planned**.

## `grants.team`

Sessions on the orchestrator already receive the group API token via session grants
(`grants.roPaths: [/etc/kubeadp/api-token]` and `grants.env` with
`KUBEADP_API_TOKEN_FILE`). `grants.team` extends grants to **team scope**: one place to
declare what the team's sessions may access on team workers (paths, environment, service
account) instead of repeating it per session. The schema is **planned**.

## Secret rotation

The shared group secret today is generated once and lives until the last member is deleted.
**Secret rotation** (planned) re-issues the `kubeadp-group-<group>` token and jobset root
key without breaking running members: new credentials are staged, members pick them up on
their next reconcile, and the old credentials are retired once every member has rotated.
