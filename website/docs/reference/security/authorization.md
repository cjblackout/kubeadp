---
sidebar_position: 3
title: Authorization
description: RBAC for the web UI and CLI, the REST API authorization matrix, and controller permissions.
slug: /security/authorization
---

# Authorization

kubeadp follows the principle of least privilege. Every REST API route is protected by a default-deny authorization table (`RouteAuthzTable`) checked via Kubernetes `SubjectAccessReview`, and the controller holds only the permissions it needs.

- [Web UI user permissions](#web-ui-user-permissions)
- [CLI permissions](#cli-permissions)
- [REST API authorization matrix](#rest-api-authorization-matrix)
- [Controller RBAC](#controller-rbac)
- [A2A mesh](#a2a-mesh)

## Web UI user permissions

The Helm chart includes a `<release>-web-user` ClusterRole (for example `kubeadp-web-user`) with all permissions needed to use the web dashboard. Bind it per namespace to grant team access, or enable the chart's example viewer/operator/admin ClusterRoles with `--set rbac.examples.enabled=true`:

| Permission | Resource | Verbs | Used By |
|-----------|----------|-------|---------|
| View resources | `kubeadp.io` `jobs`, `cronjobs`, `agents`, `agenttemplates`, `projects`, `agentsessions`, `registries` | get, list, watch | Dashboard, list/detail views |
| Manage jobs | `kubeadp.io` `jobs` | create, delete, patch | Job creation, stop, delete |
| Manage cronjobs | `kubeadp.io` `cronjobs` | create, update, delete, patch | CronJob management |
| Manage agents | `kubeadp.io` `agents` | create, update, patch, delete | Agent management, suspend/resume, heartbeat |
| Manage templates | `kubeadp.io` `agenttemplates` | create, update, delete | AgentTemplate management |
| Manage sessions | `kubeadp.io` `agentsessions` | create, update, delete, patch | Orchestrator AgentSession management |
| Manage registries | `kubeadp.io` `registries` | create, update, delete | Registry catalog management |
| Cluster config | `kubeadp.io` `kubeadpconfigs` | get, list, watch, update | Cluster config page |
| Inspect jobs | `kubeadp.io` `jobs/logs`, `jobs/session`, `jobs/export`, `jobs/diff`, `jobs/files`, `jobs/events`, `jobs/todo`, `jobs/permissions` | get | Job detail tabs, export |
| Job actions | `kubeadp.io` `jobs/stop`, `jobs/retry`, `jobs/kill`, `jobs/commit`, `jobs/discard`, `jobs/clean`, `jobs/review`, `jobs/message`, `jobs/interrupt`, `jobs/pause`, `jobs/resume`, `jobs/compact`, `jobs/fork`, `jobs/revert`, `jobs/unrevert` | update | Job action bar |
| Trigger cronjobs | `kubeadp.io` `cronjobs/trigger` | create | Manual CronJob trigger |
| Agent share & terminal | `kubeadp.io` `agents/share` (`get`, `update`), `agents/terminal` (`create`) | get, update, create | Share links, web terminal |
| Agent worker proxy | `kubeadp.io` `agents/worker/info`, `capabilities`, `models`, `quota`, `projects`, `jobs`, `auth` (`get`); `auth`, `maintenance`, `jobs` (`update`) | get, update | Agent worker tabs |
| Session logs & input | `kubeadp.io` `agentsessions/logs` (`get`), `agentsessions/input` (`update`) | get, update | AgentSession detail page |
| Session terminal | `kubeadp.io` `agentsessions/terminal` (`get`; read-write attach additionally requires `update`) | get, update | Session terminal cockpit, `kubeadp-cli session attach` |
| Provider quota | `kubeadp.io` `agents/quota` (`get`, `update`), `jobs/quota-override` (`update`) | get, update | Quota panel, quota refresh, quota override |
| Teams | `kubeadp.io` `agents/teams` (`get`, `list`); `teams` (create, update, delete) | get, list, create, update, delete | Teams overview and detail pages, team management |
| A2A policies | `kubeadp.io` `a2apolicies` | get, list, create, update, delete | The Policies view of the A2A Mesh page |
| A2A mesh audit | `kubeadp.io` `agents/a2a/audit` (`get`) | get | A2A audit view (`GET /api/v1/a2a/v1/audit`, off by default via `KubeadpConfig.spec.a2a.audit.enabled: false`); the ingest route (`POST`) is mesh-token only |
| View pods & logs | `""` `pods` (`get`, `list`), `pods/log` (`get`) | get, list | Pod status, log viewer |
| Web terminal exec | `""` `pods/exec` | create | Terminal to agent server pods |

**Example: Grant access to a team in their namespace**

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: team-a-kubeadp-user
  namespace: team-a
subjects:
  - kind: Group
    name: team-a-devs
    apiGroup: rbac.authorization.k8s.io
roleRef:
  kind: ClusterRole
  name: kubeadp-web-user
  apiGroup: rbac.authorization.k8s.io
```

**Restricted access (read-only viewer, no terminal or mutations):**

Create a custom ClusterRole with only read verbs and read subresources (or enable `rbac.examples.enabled=true` in the Helm chart to install pre-built viewer/operator/admin ClusterRoles):

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: kubeadp-viewer
rules:
  - apiGroups: ["kubeadp.io"]
    resources: ["jobs", "cronjobs", "agents", "agenttemplates", "agentsessions", "registries"]
    verbs: ["get", "list", "watch"]
  - apiGroups: ["kubeadp.io"]
    resources: ["jobs/logs", "jobs/diff", "jobs/files", "jobs/events", "jobs/todo", "agentsessions/logs"]
    verbs: ["get"]
  - apiGroups: [""]
    resources: ["pods"]
    verbs: ["get", "list"]
  - apiGroups: [""]
    resources: ["pods/log"]
    verbs: ["get"]
```

> **Note:** The web UI server enforces RBAC by impersonating the authenticated user for all Kubernetes API calls and checking fine-grained subresources via `SubjectAccessReview`. Users will only see resources and actions they have permission for.

## CLI permissions

The `kubeadp-cli` talks to the operator server REST API (with a bearer token) instead of the Kubernetes API directly; the server impersonates the caller and checks each route with a `SubjectAccessReview` against the default-deny route table. The following table shows the minimum RBAC permissions required for each command:

| Command | Resource | Verbs | Notes |
|---------|----------|-------|-------|
| `kubeadp-cli get agents` | `kubeadp.io` agents | get, list | |
| `kubeadp-cli get jobs` | `kubeadp.io` jobs | get, list | |
| `kubeadp-cli get cronjobs` | `kubeadp.io` cronjobs | get, list | |
| `kubeadp-cli get templates` | `kubeadp.io` agenttemplates | get, list | |
| `kubeadp-cli agent attach` | `kubeadp.io` agents/terminal | create | Opens a shell in the agent's server pod via the server's terminal route (SAR-checked) |
| `kubeadp-cli agent suspend/resume` | `kubeadp.io` agents | get, update | |
| `kubeadp-cli agent quota` | `kubeadp.io` agents/quota | get | |
| `kubeadp-cli agent share/unshare` | `kubeadp.io` agents/share | get, update | |
| `kubeadp-cli job stop` | `kubeadp.io` jobs/stop | update | |
| `kubeadp-cli job logs` | `kubeadp.io` jobs/logs | get | |
| `kubeadp-cli session attach` | `kubeadp.io` agentsessions/terminal | get (read-only), update (write) | Attaches through the server's terminal route (SAR-checked) |
| `kubeadp-cli cronjob trigger` | `kubeadp.io` cronjobs/trigger | create | |
| `kubeadp-cli cronjob suspend/resume` | `kubeadp.io` cronjobs | get, update | |

> **Note:** `kubeadp-cli agent attach` and `kubeadp-cli session attach` both attach through the server's terminal routes; the server performs the pod exec with its own ServiceAccount, so the caller only needs the corresponding `kubeadp.io` subresource permission.

> **Note:** The web-user ClusterRole (`<release>-web-user`) included in the Helm chart already covers all CLI permissions. If a user already has the web-user role, no additional role is needed for `kubeadp-cli`.

## REST API authorization matrix

When authentication is enabled, every `/api/v1` endpoint enforces a Kubernetes `SubjectAccessReview` (SAR) in the `kubeadp.io` API group, in the namespace of the request. A route without a rule is refused (default-deny). The table is generated from `internal/server/authz.go` (`RouteAuthzTable`), where each route lists the resource, verb and subresource it needs; grant a capability by granting that RBAC rule. Example ClusterRoles (`viewer`, `operator`, `admin`) are available in the Helm chart when `rbac.examples.enabled=true`.

Two endpoints are exempt from the SAR gate by design: `GET /api/v1/info` and `GET /api/v1/features`. They are authenticated-only metadata endpoints — the auth middleware still rejects unauthenticated callers with `401`, but they require no RBAC rule, so a namespaced user can read them without cluster-scoped `kubeadpconfigs` access.

Job actions (`retry`, `kill`, `message`, `commit`, ...) append `actionRequests`; the server does this with its own client after the per-capability check, so a caller holding only `jobs/kill` can kill without holding `update` on `jobs`. The caller's identity is recorded in the request.

The same pattern covers `jobs/quota-override`: the server patches the `kubeadp.io/quota-override="true"` annotation with its own client after the per-capability check, so a caller can release a quota-held Job without holding `update` on `jobs` itself. The session terminal is a WebSocket proxied to the orchestrator at `/api/v1/namespaces/{namespace}/agentsessions/{name}/terminal`: `get` on `agentsessions/terminal` attaches read-only, `update` attaches with write (one writer per session). Every attach is audited with the `X-Kubeadp-Caller` header, which the proxy sets to the caller's identity. `agents/quota` gates reading the Agent's unified provider quota snapshot.

| Method & Path | Resource | Verb | Subresource |
| :--- | :--- | :--- | :--- |
| `GET /api/v1/info` | — (authenticated only, no SAR) | — | — |
| `GET /api/v1/namespaces` | `jobs` | `list` | — |
| `GET /api/v1/jobs` | `jobs` | `list` | — |
| `GET /api/v1/namespaces/{namespace}/jobs` | `jobs` | `list` | — |
| `POST /api/v1/namespaces/{namespace}/jobs` | `jobs` | `create` | — |
| `GET /api/v1/namespaces/{namespace}/jobs/{name}` | `jobs` | `get` | — |
| `DELETE /api/v1/namespaces/{namespace}/jobs/{name}` | `jobs` | `delete` | — |
| `POST /api/v1/namespaces/{namespace}/jobs/{name}/stop` | `jobs` | `update` | `stop` |
| `GET /api/v1/namespaces/{namespace}/jobs/{name}/logs` | `jobs` | `get` | `logs` |
| `GET /api/v1/namespaces/{namespace}/jobs/{name}/session` | `jobs` | `get` | `session` |
| `GET /api/v1/namespaces/{namespace}/jobs/{name}/session/messages` | `jobs` | `get` | `session` |
| `POST /api/v1/namespaces/{namespace}/jobs/{name}/retry` | `jobs` | `update` | `retry` |
| `POST /api/v1/namespaces/{namespace}/jobs/{name}/kill` | `jobs` | `update` | `kill` |
| `POST /api/v1/namespaces/{namespace}/jobs/{name}/commit` | `jobs` | `update` | `commit` |
| `POST /api/v1/namespaces/{namespace}/jobs/{name}/discard` | `jobs` | `update` | `discard` |
| `POST /api/v1/namespaces/{namespace}/jobs/{name}/clean` | `jobs` | `update` | `clean` |
| `POST /api/v1/namespaces/{namespace}/jobs/{name}/review` | `jobs` | `update` | `review` |
| `POST /api/v1/namespaces/{namespace}/jobs/{name}/message` | `jobs` | `update` | `message` |
| `POST /api/v1/namespaces/{namespace}/jobs/{name}/interrupt` | `jobs` | `update` | `interrupt` |
| `POST /api/v1/namespaces/{namespace}/jobs/{name}/pause` | `jobs` | `update` | `pause` |
| `POST /api/v1/namespaces/{namespace}/jobs/{name}/resume` | `jobs` | `update` | `resume` |
| `POST /api/v1/namespaces/{namespace}/jobs/{name}/unrevert` | `jobs` | `update` | `unrevert` |
| `POST /api/v1/namespaces/{namespace}/jobs/{name}/compact` | `jobs` | `update` | `compact` |
| `POST /api/v1/namespaces/{namespace}/jobs/{name}/fork` | `jobs` | `update` | `fork` |
| `POST /api/v1/namespaces/{namespace}/jobs/{name}/revert` | `jobs` | `update` | `revert` |
| `POST /api/v1/namespaces/{namespace}/jobs/{name}/quota-override` | `jobs` | `update` | `quota-override` |
| `GET /api/v1/namespaces/{namespace}/jobs/{name}/export` | `jobs` | `get` | `export` |
| `GET /api/v1/namespaces/{namespace}/jobs/{name}/diff` | `jobs` | `get` | `diff` |
| `GET /api/v1/namespaces/{namespace}/jobs/{name}/files` | `jobs` | `get` | `files` |
| `GET /api/v1/namespaces/{namespace}/jobs/{name}/cat` | `jobs` | `get` | `files` |
| `GET /api/v1/namespaces/{namespace}/jobs/{name}/job-log` | `jobs` | `get` | `logs` |
| `GET /api/v1/namespaces/{namespace}/jobs/{name}/events` | `jobs` | `get` | `events` |
| `GET /api/v1/namespaces/{namespace}/jobs/{name}/todo` | `jobs` | `get` | `todo` |
| `GET /api/v1/namespaces/{namespace}/jobs/{name}/permissions` | `jobs` | `get` | `permissions` |
| `GET /api/v1/cronjobs` | `cronjobs` | `list` | — |
| `GET /api/v1/namespaces/{namespace}/cronjobs` | `cronjobs` | `list` | — |
| `POST /api/v1/namespaces/{namespace}/cronjobs` | `cronjobs` | `create` | — |
| `GET /api/v1/namespaces/{namespace}/cronjobs/{name}` | `cronjobs` | `get` | — |
| `PUT /api/v1/namespaces/{namespace}/cronjobs/{name}` | `cronjobs` | `update` | — |
| `DELETE /api/v1/namespaces/{namespace}/cronjobs/{name}` | `cronjobs` | `delete` | — |
| `POST /api/v1/namespaces/{namespace}/cronjobs/{name}/suspend` | `cronjobs` | `update` | — |
| `POST /api/v1/namespaces/{namespace}/cronjobs/{name}/resume` | `cronjobs` | `update` | — |
| `POST /api/v1/namespaces/{namespace}/cronjobs/{name}/trigger` | `cronjobs` | `create` | `trigger` |
| `GET /api/v1/namespaces/{namespace}/cronjobs/{name}/history` | `cronjobs` | `get` | — |
| `GET /api/v1/agenttemplates` | `agenttemplates` | `list` | — |
| `GET /api/v1/namespaces/{namespace}/agenttemplates` | `agenttemplates` | `list` | — |
| `POST /api/v1/namespaces/{namespace}/agenttemplates` | `agenttemplates` | `create` | — |
| `GET /api/v1/namespaces/{namespace}/agenttemplates/{name}` | `agenttemplates` | `get` | — |
| `PUT /api/v1/namespaces/{namespace}/agenttemplates/{name}` | `agenttemplates` | `update` | — |
| `DELETE /api/v1/namespaces/{namespace}/agenttemplates/{name}` | `agenttemplates` | `delete` | — |
| `GET /api/v1/agentsessions` | `agentsessions` | `list` | — |
| `GET /api/v1/namespaces/{namespace}/agentsessions` | `agentsessions` | `list` | — |
| `POST /api/v1/namespaces/{namespace}/agentsessions` | `agentsessions` | `create` | — |
| `GET /api/v1/namespaces/{namespace}/agentsessions/{name}` | `agentsessions` | `get` | — |
| `DELETE /api/v1/namespaces/{namespace}/agentsessions/{name}` | `agentsessions` | `delete` | — |
| `POST /api/v1/namespaces/{namespace}/agentsessions/{name}/start` | `agentsessions` | `update` | — |
| `POST /api/v1/namespaces/{namespace}/agentsessions/{name}/stop` | `agentsessions` | `update` | — |
| `POST /api/v1/namespaces/{namespace}/agentsessions/{name}/restart` | `agentsessions` | `update` | — |
| `GET /api/v1/namespaces/{namespace}/agentsessions/{name}/log` | `agentsessions` | `get` | `logs` |
| `POST /api/v1/namespaces/{namespace}/agentsessions/{name}/message` | `agentsessions` | `update` | `input` |
| `GET /api/v1/namespaces/{namespace}/agentsessions/{name}/terminal` (read-only) | `agentsessions` | `get` | `terminal` |
| `GET /api/v1/namespaces/{namespace}/agentsessions/{name}/terminal` (write) | `agentsessions` | `update` | `terminal` |
| `GET /api/v1/config` | `kubeadpconfigs` | `get` | — |
| `PUT /api/v1/config` | `kubeadpconfigs` | `update` | — |
| `GET /api/v1/registries` | `registries` | `list` | — |
| `GET /api/v1/namespaces/{namespace}/registries` | `registries` | `list` | — |
| `POST /api/v1/namespaces/{namespace}/registries` | `registries` | `create` | — |
| `GET /api/v1/namespaces/{namespace}/registries/{name}` | `registries` | `get` | — |
| `PUT /api/v1/namespaces/{namespace}/registries/{name}` | `registries` | `update` | — |
| `DELETE /api/v1/namespaces/{namespace}/registries/{name}` | `registries` | `delete` | — |
| `GET /api/v1/agents` | `agents` | `list` | — |
| `GET /api/v1/namespaces/{namespace}/agents` | `agents` | `list` | — |
| `POST /api/v1/namespaces/{namespace}/agents` | `agents` | `create` | — |
| `GET /api/v1/namespaces/{namespace}/agents/{name}` | `agents` | `get` | — |
| `PUT /api/v1/namespaces/{namespace}/agents/{name}` | `agents` | `update` | — |
| `DELETE /api/v1/namespaces/{namespace}/agents/{name}` | `agents` | `delete` | — |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/suspend` | `agents` | `update` | — |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/resume` | `agents` | `update` | — |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/share` | `agents` | `get` | `share` |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/share` | `agents` | `update` | `share` |
| `DELETE /api/v1/namespaces/{namespace}/agents/{name}/share` | `agents` | `update` | `share` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/terminal` | `agents` | `create` | `terminal` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/quota` | `agents` | `get` | `quota` |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/quota/refresh` | `agents` | `update` | `quota` |
| `GET /api/v1/namespaces/{namespace}/teams/` | `agents` | `list` | `teams` |
| `GET /api/v1/namespaces/{namespace}/teams/{group}` | `agents` | `get` | `teams` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/worker/info` | `agents` | `get` | `worker/info` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/worker/capabilities` | `agents` | `get` | `worker/capabilities` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/worker/models` | `agents` | `get` | `worker/models` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/worker/quota` | `agents` | `get` | `worker/quota` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/worker/projects` | `agents` | `get` | `worker/projects` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/worker/logs` | `agents` | `get` | `worker/logs` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/pods` | `agents` | `get` | `pods` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/pods/{pod}/logs` | `agents` | `get` | `pods/log` |
| `GET /api/v1/namespaces/{namespace}/projects` | `projects` | `list` | — |
| `GET /api/v1/namespaces/{namespace}/projects/{name}` | `projects` | `get` | — |
| `GET /api/v1/namespaces/{namespace}/projects/{name}/repos/{repo}/branches` | `projects` | `get` | — |
| `GET /api/v1/namespaces/{namespace}/serviceaccounts` | `serviceaccounts` | `list` | — |
| `POST /api/v1/namespaces/{namespace}/serviceaccounts` | `serviceaccounts` | `create` | — |
| `GET /api/v1/namespaces/{namespace}/serviceaccounts/{name}` | `serviceaccounts` | `get` | — |
| `DELETE /api/v1/namespaces/{namespace}/serviceaccounts/{name}` | `serviceaccounts` | `delete` | — |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/worker/jobs` | `agents` | `get` | `worker/jobs` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/status` | `agents` | `get` | `worker/auth` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/worker/remote-control/status` | `agents` | `get` | `worker/auth` |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/start` | `agents` | `update` | `worker/auth` |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/code` | `agents` | `update` | `worker/auth` |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/cancel` | `agents` | `update` | `worker/auth` |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/worker/remote-control/enable` | `agents` | `update` | `worker/auth` |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/worker/remote-control/disable` | `agents` | `update` | `worker/auth` |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/worker/gc` | `agents` | `update` | `worker/maintenance` |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/worker/init` | `agents` | `update` | `worker/maintenance` |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/worker/jobs/repair` | `agents` | `update` | `worker/jobs` |
| `GET /api/v1/namespaces/{namespace}/a2apolicies/` | `a2apolicies` | `list` | — |
| `GET /api/v1/namespaces/{namespace}/a2apolicies/{name}` | `a2apolicies` | `get` | — |
| `POST /api/v1/namespaces/{namespace}/a2apolicies` | `a2apolicies` | `create` | — |
| `PUT /api/v1/namespaces/{namespace}/a2apolicies/{name}` | `a2apolicies` | `update` | — |
| `DELETE /api/v1/namespaces/{namespace}/a2apolicies/{name}` | `a2apolicies` | `delete` | — |
| `POST /api/v1/namespaces/{namespace}/teams` | `teams` | `create` | — |
| `PUT /api/v1/namespaces/{namespace}/teams/{name}` | `teams` | `update` | — |
| `DELETE /api/v1/namespaces/{namespace}/teams/{name}` | `teams` | `delete` | — |
| `POST /api/v1/namespaces/{namespace}/teams/{name}/members/{agent}/move` | `teams` | `update` | — |

## Controller RBAC

The controller ClusterRole includes permissions for:

- Jobs, Agents, AgentTemplates, CronJobs, KubeadpConfigs: full CRUD
- Pods, ConfigMaps, Secrets, Services, Deployments: managed by the controller

When adding custom RBAC, ensure the controller has `agents/finalizers` permission to set owner references with `blockOwnerDeletion` (required on OpenShift).

## A2A mesh

Authorization for agent-to-agent traffic is separate from this REST table. Every message and job action between Agents, sessions and Jobs is checked by the operator-generated policy bundle, not by `SubjectAccessReview`. The mesh endpoints (`/api/v1/a2a/v1/policy`, `/api/v1/a2a/v1/directory`, `/api/v1/a2a/v1/audit`) are served outside the user-auth chain: they are protected by mesh tokens, not by the RBAC table above — the only mesh route that takes a user is `GET /api/v1/a2a/v1/audit`, which needs `agents` `get` on the `a2a/audit` subresource.

See [A2A messaging](../../guides/a2a-messaging.md) for how the mesh works, and [A2A policy](../a2apolicy.md) for the policy fields and example YAML. The dashboard **A2A Mesh** page (`/a2a`) shows the same three views — Directory, Policies and Audit — and `kubeadp-cli a2a` exposes them from the terminal:

```bash
kubeadp-cli a2a directory -n default
kubeadp-cli a2a policies list -n default
kubeadp-cli a2a policies get <name> -n default
kubeadp-cli a2a policies delete <name> -n default
kubeadp-cli a2a audit -n default --limit 100
```

