---
slug: /features/a2a-messaging
sidebar_position: 15
title: A2A messaging
description: How Agents, sessions and Jobs talk to each other, who authenticates them, and what the mesh allows
---

# A2A messaging

Agents, sessions and Jobs talk to each other over the **mesh**: agent-to-agent (A2A) messages, task reads, session interrupts and job control. Every principal is authenticated with a mesh token and every request is checked against a policy bundle, so one Agent never talks to another by accident.

## Who talks to whom

There are three kinds of principal in the mesh:

- an **Agent** — the persistent service, identified by its own ServiceAccount;
- an **AgentSession** — an interactive session on an orchestrator, identified by a per-session ServiceAccount (`kubeadp-session-<name>`);
- a **Job** — a run on a worker, identified by a per-job ServiceAccount (`kubeadp-job-<name>`).

An orchestrator supervises sessions and talks to its workers; a worker runs jobs and answers the orchestrator; a job talks to its parent session or job and to its peers in the same lineage. The [A2A policy](../reference/a2apolicy.md) decides which of these conversations are allowed.

## Identity and trust

Every principal carries a **mesh token** — a short-lived Kubernetes bearer token with the audience `kubeadp-mesh`. Outgoing A2A requests carry it, including requests to in-cluster Service URLs. Because tokens are bound to a ServiceAccount, the receiving side knows exactly who is calling.

Tokens are verified **offline**: the operator mirrors the cluster's ServiceAccount issuer and its key set into a configuration map, embeds them in the policy bundle, and every principal verifies tokens against that bundle. A principal never needs Kubernetes API access to trust another.

:::note Plain HTTP inside the cluster
In-cluster A2A traffic is plain HTTP by design: there is no TLS between services inside the cluster, and the mesh token is what authenticates the caller. This is deliberate, not a gap.
:::

## Where the policy comes from

Every Agent pulls a fresh policy bundle from the operator (`GET /api/v1/a2a/v1/policy`) and checks each incoming request against it. The bundle holds:

- the policy revision and the principals known to the mesh, each mapped to its ServiceAccount subject;
- the rules, starting with the built-in team defaults, then every `A2APolicy` object of the cluster;
- the set of revoked ServiceAccount subjects, so a revoked identity stops working even before its token expires.

A request is allowed only when at least one `Allow` rule matches it, an explicit `Deny` wins over any `Allow`, and a request that matches nothing is denied. See [A2A policy](../reference/a2apolicy.md) for the rules, selectors, conditions and examples.

## What happens when a job or session starts

When you create a `Job` or `AgentSession`, the operator does the following:

1. It stamps the object with the lineage label `kubeadp.io/a2a-lineage: <uid>`, where `<uid>` is the lineage root — the session or job the object belongs to, or its creator.
2. It creates a per-principal ServiceAccount (`kubeadp-job-<name>` or `kubeadp-session-<name>`) and a bound Secret that holds a short-lived TokenRequest, both owned by the job or session.
3. It creates the `lineage-<uid>` policy that lets the lineage talk to itself, and bumps the bundle revision.
4. The principal fetches its token through the Service Account TokenRequest and pulls the bundle.

When the job or session ends, its ServiceAccount and bound Secret are deleted with it. That revokes the identity **online** for anyone verifying against the cluster; for the **offline** window (until the next bundle refresh, at most the bundle's staleness bound) the revoked subject appears in the bundle's revocation list, so the token stops working there too.

## Directory and discovery

Principals find each other through the operator's **directory** (`GET /api/v1/a2a/v1/directory`, watchable with `?watch=1`). A mesh caller sees its own namespace plus entries that share its team; a user caller needs RBAC `list` on Agents. The dashboard's **A2A Mesh** page shows the directory, the policies and the audit view.

## Job control over the mesh

Starting a job from a session or another job is an attested, policy-checked operation. The starter calls the worker's job API; the worker and the starter present their mesh tokens, the operator verifies both (the worker must be the Agent running the job), checks that the policy allows `jobs:start`, and stamps the child job with its lineage. The same path covers `jobs:control` for pausing, resuming, killing or messaging jobs once they run.

A job can read the task of its own peers only by exact job id — the `read-task` and `list` actions, where the policy allows them, still require naming the specific peer.

## Audit

A2A audit is **off by default**. To record message metadata for the mesh, enable it in the cluster config:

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

When enabled, every principal streams metadata-only rows to the operator's audit sink (`POST /api/v1/a2a/v1/audit`): timestamps, the sender and recipient Agent ids, the message id and size, the channel, and the outcome (`queued`, `injected`, `expired`, `dropped` or `rejected`) with a reason such as `policy_denied`, `unknown_principal` or `token_revoked`. Row content is never uploaded — only metadata. Denials also surface as `A2ADenied` and `A2ARevoked` Kubernetes Events on the sending Agent, plus mesh metrics. Users with RBAC `get` on the `agents/a2a/audit` subresource read the audit through the REST API or the dashboard's audit view.

## Example: an orchestrator messaging its worker

With a `delivery` team in place (see [Teams](../concepts/teams.md)), the orchestrator `lead` talks to the worker `build` because the team policy allows messages between members:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata: {name: lead, namespace: agents}
spec:
  role: orchestrator
  teamRef: {name: delivery}
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata: {name: build, namespace: agents}
spec:
  role: worker
  teamRef: {name: delivery}
```

A session on `lead` can then start a job on `build` through the worker plane — allowed by the team's generated policy — and the job runs inside `build`'s sandbox with its own identity and lineage.
