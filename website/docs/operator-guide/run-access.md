---
title: Run access
description: "Grant Kubernetes API permissions to individual Jobs and AgentSessions safely through their own ServiceAccounts."
---

# Run access

Each Job, AgentSession, and CronJob (through `jobTemplate`) runs under its own ServiceAccount (`kubeadp-job-<name>` or `kubeadp-session-<name>`), separate from the Agent's ServiceAccount (`kubeadp-agent-<name>`). Use `spec.access` when a specific run needs to read or modify Kubernetes objects. If you leave `spec.access` unset, runs receive no extra Kubernetes permissions.

## Declare access on a run

Use `access.roles` to bind an existing `Role` or `ClusterRole` whenever possible. Inline `access.rules` create a dedicated owned role and require `escalate` permissions.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: check-deployments
  namespace: platform
spec:
  agentRef:
    name: dev-agent
  project: web-app
  description: List unhealthy deployments in the platform namespace.
  access:
    roles:
      - kind: Role
        name: deployment-reader
        namespace: platform
```

When the controller grants the binding, `status.access.serviceAccountName` shows the created ServiceAccount, `status.access.bindings` lists each entry as `granted`, and the `AccessGranted` condition becomes `True`.

## Who may grant what

Admission enforces Kubernetes privilege-escalation rules for both `kubectl` and the console:

- For `access.roles`, the caller needs the `bind` verb on the named `Role` or `ClusterRole`.
- For `access.rules`, the caller needs the `escalate` verb on `roles` (in that namespace) or `clusterroles` (cluster-wide).
- On the operator side, `controller.access.grantAny: false` (default) allows binding only roles listed in `controller.access.grantableRoles` and forbids inline `access.rules`.

The table below answers what each Helm value under `controller.access` allows the operator to grant.

| Value | Default | Situation to change it |
| --- | --- | --- |
| `controller.access.grantAny` | `false` | Leave `false`. Set `true` only in isolated single-owner clusters where the operator may act like a cluster administrator. |
| `controller.access.grantableRoles` | `[]` | List approved roles: plain names match `ClusterRole` only; `"namespace/name"` matches a `Role` in that namespace only. |
| `controller.access.apiAudiences` | `[]` | Add your cluster's ServiceAccount issuer URL if it uses a custom audience for projected API tokens. |

> **Warning:** Setting `controller.access.grantAny: true` gives the operator cluster-administrator-equivalent power over RBAC bindings and inline rules.

## Manage grantable roles in the console

Open **Roles** under *System* in the console to manage native Kubernetes `Role` and `ClusterRole` objects without copying them into kubeadp resources. Toggle **Available for Access** on a role to create a small `kubeadp-grant-<name>` role and binding giving the operator `bind` on that single role.

The table below answers which Kubernetes right each console action requires.

| Console action | Right you need |
| --- | --- |
| List and view roles | `list` and `get` on `roles` or `clusterroles` |
| Create, edit, or delete a role | `create`, `update`, or `delete` on `roles` or `clusterroles` |
| Bind a run via `access.roles` | `bind` on that role in its namespace (or cluster-wide) |
| Toggle **Available for Access** | `bind` on the target role plus permission to create the grant role and binding |
| Declare inline `access.rules` | `escalate` on `roles` or `clusterroles` |

System roles (`system:` prefix or `kubernetes.io/bootstrapping` label) stay read-only behind the *System Roles* filter.

## Per-run API tokens and revocation

Once `AccessGranted` is `True`, the controller issues a short-lived projected ServiceAccount token (`3600s` lifetime) and writes `token`, `ca.crt`, and `kubeconfig` into a private tmpfs directory (`0700`/`0600`) inside the run's sandbox, exporting `KUBECONFIG`. Token renewal runs automatically when less than one third of the lifetime remains. Failures appear on the `AccessToken` condition (`TokenRequestFailed`, `DeliveryFailed`, or `Unsupported`).

Bindings are revoked when removed from `spec.access`, when a Job reaches `Completed` or `Failed`, or when the resource is deleted.

## Limits

- `access.roles` and `access.rules` each accept at most 12 entries.
- Sessions with `sandbox: false` work as the user of the Agent and are not isolated from the files of other runs. Jobs always run in the sandbox.
- Cross-namespace or cluster-wide bindings keep the `kubeadp.io/access` finalizer until all labeled objects are deleted.

## Related pages

- [Configure permissions](./permissions.md)
- [Sandbox and pod security](./sandbox-and-pod-security.md)
- [Conditions and reasons](../reference/conditions-and-reasons.md)
