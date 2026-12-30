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
  model: opencode/big-pickle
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
- On the operator side, `controller.access.grantAny: false` (default) allows binding only roles listed in `controller.access.grantableRoles` and forbids inline `access.rules`. A refused inline rule names the rule by its content (verbs, resources, namespace) and the safe way to grant it: create a `Role` or `ClusterRole` with that rule, allow it in `controller.access.grantableRoles`, and name it in the run's `access.roles`. `controller.access.grantAny: true` is only the second way, and the message warns that it makes the operator as powerful as a cluster administrator.

| Value | Default | Situation to change it |
| --- | --- | --- |
| `controller.access.grantAny` | `false` | Leave `false`. Set `true` only in isolated single-owner clusters where the operator may act like a cluster administrator. |
| `controller.access.grantableRoles` | `[]` | List approved roles: plain names match `ClusterRole` only; `"namespace/name"` matches a `Role` in that namespace only. |
| `controller.access.apiAudiences` | `[]` | Add your cluster's ServiceAccount issuer URL if it uses a custom audience for projected API tokens. |

> **Warning:** Setting `controller.access.grantAny: true` gives the operator cluster-administrator-equivalent power over RBAC bindings and inline rules.

## Manage grantable roles in the console

Open **Roles** under *System* in the console to manage native Kubernetes `Role` and `ClusterRole` objects without copying them into kubeadp resources. Only roles carrying the label `kubeadp.io/role=true` are shown in the Roles page and offered in the `spec.access` role picker.

What the label does and does not do:

- It controls visibility in the console and the access role picker.
- It gives **no** right by itself. **Available for Access** (`kubeadp.io/role-grant`) and the controller's `bind` checks stay separate and ignore the label.
- Removing the label only hides the role from the console. It does **not** revoke an existing grant or binding, and runs that already reference the role still show it on their Access tab.
- Every role created in the console receives `kubeadp.io/role=true` automatically, and edits in the console keep it.

Set the label in a manifest when managing roles in Git:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: deployment-reader
  namespace: platform
  labels:
    kubeadp.io/role: "true"
rules:
  - apiGroups: ["apps"]
    resources: ["deployments"]
    verbs: ["get", "list"]
```

Or label an existing Role or ClusterRole with `kubectl`:

```bash
kubectl label role deployment-reader -n platform kubeadp.io/role=true
kubectl label clusterrole view kubeadp.io/role=true
```

Toggle **Available for Access** on a role to create a small `kubeadp-grant-<name>` role and binding giving the operator `bind` on that single role.

| Console action | Right you need |
| --- | --- |
| List and view labelled roles | `list` and `get` on `roles` or `clusterroles` in API group `kubeadp.io` (no `rbac.authorization.k8s.io` read rights required) |
| Create, edit, or delete a role | `create`, `update`, or `delete` on `roles` or `clusterroles` in `rbac.authorization.k8s.io` |
| Bind a run via `access.roles` | `bind` on that role in its namespace (or cluster-wide) |
| Toggle **Available for Access** | `bind` on the target role plus permission to create the grant role and binding |
| Declare inline `access.rules` | `escalate` on `roles` or `clusterroles` |

System roles (`system:` prefix or `kubernetes.io/bootstrapping` label) are not shown unless explicitly labelled, and remain read-only.

## Per-run API tokens and revocation

Every run acts as its own ServiceAccount (`kubeadp-job-<name>` or `kubeadp-session-<name>`). The controller issues a short-lived projected token (`3600s` lifetime) with the audience of the kubeadp server and delivers it as `server-token` privately inside the run's sandbox, exporting `KUBEADP_TOKEN_FILE`; `kubeadp-cli` inside the run needs no options and no `auth login`. A second token with the audience of the Kubernetes API is issued only while `AccessGranted` is `True` and delivered as `token`, `ca.crt`, and `kubeconfig`, exporting `KUBECONFIG`. Both tokens are renewed automatically before expiry and never leave the private per-run directory.

The server token is a convenience, not a start condition: if its request fails, a run without `spec.access` starts anyway (condition `AccessToken`, reason `ServerTokenPending`) and receives the token as soon as the request succeeds; a run with `spec.access` waits for its token as before. Failures and states appear on the `AccessToken` condition: `Issued`, `ServerTokenPending`, `AccessRefused` (with the reason the access is refused), `Revoked`, `TokenRequestFailed`, `DeliveryFailed`, or `Unsupported`. The refused and revoked states stay visible until the access is granted again.

The chart's admission policy lets only the operator's controller ServiceAccount request tokens with the single `kubeadp-server` audience, and only for `kubeadp-job-*` and `kubeadp-session-*` ServiceAccounts.

An Agent running a 2026.12.2 image (without the `access.server_token` capability) receives the payload only while `AccessGranted` is `True`, exactly as in 2026.12.2.

Bindings are revoked when removed from `spec.access`, when a Job reaches `Completed` or `Failed`, or when the resource is deleted; a revocation drops the Kubernetes files at once and keeps the server token.

## Limits

- `access.roles` and `access.rules` each accept at most 12 entries.
- Sessions with `sandbox: false` work as the user of the Agent and are not isolated from the files of other runs. Jobs always run in the sandbox.
- Cross-namespace or cluster-wide bindings keep the `kubeadp.io/access` finalizer until all labeled objects are deleted.

## Related pages

- [Configure permissions](./permissions.md)
- [Sandbox and pod security](./sandbox-and-pod-security.md)
- [Conditions and reasons](../reference/conditions-and-reasons.md)
