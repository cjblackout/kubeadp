---
title: Configure permissions
description: "Control console and CLI access with Kubernetes RBAC and see how each built-in role maps to kubeadp actions."
sidebar_position: 4
---

# Configure permissions

Every REST route in the kubeadp server is authorized by a default-deny table evaluated with Kubernetes `SubjectAccessReview`. Grant users only the permissions they need by binding a role to their user, group, or ServiceAccount. For permissions granted to individual Jobs and AgentSessions themselves, see [Run access](./run-access.md).

## Built-in example roles

Enable `rbac.examples.enabled: true` in Helm to install three starter `ClusterRole`s:

| ClusterRole | Allowed actions | Situation to assign it |
| --- | --- | --- |
| `<release>-viewer` | Read-only access to kubeadp resources, status, transcripts, and logs. | Auditors, observers, and developers who only follow runs. |
| `<release>-operator` | Create and manage Jobs, AgentSessions, and CronJobs, and run job actions (retry, message, stop). | Developers and teams running daily work on existing Agents. |
| `<release>-admin` | Full control over Agents, Templates, Projects, Teams, `A2APolicy`, and run configuration. | Platform operators who manage infrastructure and policies. |

Bind a `ClusterRole` to a group or user (include the `oidc:` prefix for OIDC logins):

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: kubeadp-admins
subjects:
  - kind: Group
    name: oidc:admins
    apiGroup: rbac.authorization.k8s.io
roleRef:
  kind: ClusterRole
  name: kubeadp-admin
  apiGroup: rbac.authorization.k8s.io
```

Apply the manifest with `kubectl apply -f`. You see `clusterrolebinding.rbac.authorization.k8s.io/kubeadp-admins created`.

## Check effective access

Test whether a user or group may call a specific capability before reporting a permission error:

```bash
kubectl auth can-i --as=oidc:alice --as-group=oidc:devs create jobs.kubeadp.io/kill -n platform
```

The command prints `yes` or `no`. For the exact resource, verb, and subresource required by each HTTP route, see the generated [REST API reference](../reference/rest-api.md).

## Admission policies

The Helm chart installs six `ValidatingAdmissionPolicy` objects to enforce privilege boundaries for both `kubectl` and the console. They prevent:

- Minting projected A2A mesh tokens for pods or identities that do not belong to a kubeadp Agent.
- Creating `spec.access` role bindings or inline rules that exceed the caller's own `bind`/`escalate` rights.
- Writing a `Job` or `AgentSession` targeting a `Project` that is not permitted by policy.
- Overriding a `Warn`-mode provider quota hold on a `Job` or creating a `CronJob` override without permission.
- Referencing unauthorized Secrets in per-run `spec.credentials`.

To allow a Job or AgentSession to reach the Kubernetes API through its own ServiceAccount, see [Run access](./run-access.md).

## Limits

- Routes missing from the server authorization table are denied by default.
- Every Agent uses its own `<agent>-kubeadp` bearer-token Secret for operator-to-daemon calls; run tokens are never accepted on the Agent HTTP listener.
- If you enable OIDC, the server's ServiceAccount needs `impersonate` on `users` and `groups` (configured automatically by the chart).

## Related pages

- [Configure sign-in](./sign-in.md)
- [Run access](./run-access.md)
- [REST API reference](../reference/rest-api.md)
- [Security model](../concepts/security-model.md)
