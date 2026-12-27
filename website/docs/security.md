---
sidebar_position: 5
title: Security
description: RBAC, credential management, pod security, and best practices
---

# Security

This document covers security considerations and best practices for kubeadp.

## RBAC

kubeadp follows the principle of least privilege:

- **Controller**: ClusterRole with the permissions it needs for its reconciles (Jobs, Agents, Pods, ConfigMaps, Secrets, Events, ...)
- **Agent ServiceAccount**: the operator creates one ServiceAccount per Agent (`kubeadp-agent-<name>`) and runs the Agent pod with it, with token automount disabled. kubeadp binds nothing to it; grant extra rights by binding a Role to it yourself

### Web UI User Permissions

Every REST API route is protected by a default-deny authorization table (`RouteAuthzTable`) checked via Kubernetes `SubjectAccessReview`. The Helm chart includes a `<release>-web-user` ClusterRole (for example `kubeadp-web-user`) with all permissions needed to use the web dashboard. Bind it per namespace to grant team access, or enable the chart's example viewer/operator/admin ClusterRoles with `--set rbac.examples.enabled=true`:

| Permission | Resource | Verbs | Used By |
|-----------|----------|-------|---------|
| View resources | `kubeadp.io` `jobs`, `cronjobs`, `agents`, `agenttemplates`, `projects`, `agentsessions`, `teams`, `a2apolicies` | get, list, watch | Dashboard, list/detail views |
| Manage jobs | `kubeadp.io` `jobs` | create, update, delete, patch | Job creation, actions, delete |
| Manage cronjobs | `kubeadp.io` `cronjobs` | create, update, delete, patch | CronJob management, suspend/resume |
| Manage agents | `kubeadp.io` `agents` | create, update, patch, delete | Agent management, suspend/resume |
| Manage teams | `kubeadp.io` `teams` | create, update, delete | Teams page, moving members |
| Manage A2A policies | `kubeadp.io` `a2apolicies` | create, update, delete | Messaging page rules |
| Manage templates | `kubeadp.io` `agenttemplates` | create, update, delete | AgentTemplate management |
| Manage sessions | `kubeadp.io` `agentsessions` | create, update, delete, patch | Interactive AgentSession management, start/stop, message |
| Cluster config | `kubeadp.io` `kubeadpconfigs` | get | Cluster config page (read-only) |
| List grantable roles | `kubeadp.io` `access/roles`, `access/discovery` | list | Access sections of a Job, session or Cron Job |
| Manage roles | `kubeadp.io` `roles`, `clusterroles` | get, list, create, update, delete | Console Roles page |
| Role availability switch | `kubeadp.io` `roles/available`, `clusterroles/available` | update | **Available for Access** switch on the Roles page |
| Inspect jobs | `kubeadp.io` `jobs/logs`, `jobs/session`, `jobs/export`, `jobs/diff`, `jobs/files`, `jobs/events`, `jobs/todo`, `jobs/permissions` | get | Job detail tabs, export |
| Job actions | `kubeadp.io` `jobs/stop`, `jobs/retry`, `jobs/kill`, `jobs/commit`, `jobs/discard`, `jobs/clean`, `jobs/review`, `jobs/message`, `jobs/interrupt`, `jobs/pause`, `jobs/resume`, `jobs/compact`, `jobs/fork`, `jobs/revert`, `jobs/unrevert`, `jobs/quota-override` | update | Job action bar, quota override |
| Trigger cronjobs | `kubeadp.io` `cronjobs/trigger` | create | Manual CronJob trigger |
| Session share | `kubeadp.io` `agentsessions/share` | get, update | Share links |
| Agent terminal | `kubeadp.io` `agents/terminal` | create | Web terminal to the agent pod |
| Contexts | `kubeadp.io` `agents/contexts`, `agenttemplates/contexts`, `projects/contexts` | get | Context sources and content on agent, template and project pages; the referenced ConfigMap is read as the caller |
| Agent worker proxy | `kubeadp.io` `agents/worker/info`, `worker/capabilities`, `worker/models`, `worker/quota`, `worker/projects`, `worker/jobs`, `worker/auth`, `agents/pods`, `agents/pods/log` (get); `agents/worker/auth`, `agents/worker/maintenance`, `agents/worker/jobs`, `agents/quota` (update) | get, update | Agent worker tabs, pod and log view |
| Provider quota | `kubeadp.io` `agents/quota` | get, update | Quota panel, quota refresh |
| Session logs & input | `kubeadp.io` `agentsessions/logs`, `agentsessions/files` (get), `agentsessions/input` (update) | get, update | AgentSession detail page |
| Session terminal | `kubeadp.io` `agentsessions/terminal` (get; read-write attach additionally requires update) | get, update | Session terminal cockpit, `kubeadp-cli session attach` |
| Teams overview | `kubeadp.io` `agents/teams` | get, list | Teams overview and detail pages |
| A2A mesh audit | `kubeadp.io` `agents/a2a/audit` | get | A2A audit view (`GET /api/v1/a2a/v1/audit`, off by default via `KubeadpConfig.spec.a2a.audit.enabled: false`); the ingest route (`POST`) is mesh-token only |
| View pods & logs | `""` `pods` (get, list), `pods/log` (get) | get, list | Pod status, log viewer |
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
    resources: ["jobs", "cronjobs", "agents", "agenttemplates", "agentsessions"]
    verbs: ["get", "list", "watch"]
  - apiGroups: ["kubeadp.io"]
    resources: ["jobs/logs", "jobs/diff", "jobs/files", "jobs/events", "jobs/todo", "agentsessions/logs", "agentsessions/files"]
    verbs: ["get"]
  - apiGroups: [""]
    resources: ["pods"]
    verbs: ["get", "list"]
  - apiGroups: [""]
    resources: ["pods/log"]
    verbs: ["get"]
```

> **Note:** The web UI server enforces RBAC by impersonating the authenticated user for all Kubernetes API calls and checking fine-grained subresources via `SubjectAccessReview`. Users will only see resources and actions they have permission for.

### CLI (`kubeadp-cli`) Permissions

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
| `kubeadp-cli session share/unshare` | `kubeadp.io` agentsessions/share | get, update | Read-only by default (`--allow-typing` prompts for confirmation). |
| `kubeadp-cli job stop` | `kubeadp.io` jobs/stop | update | |
| `kubeadp-cli job logs` | `kubeadp.io` jobs/logs | get | |
| `kubeadp-cli session attach` | `kubeadp.io` agentsessions/terminal | get (read-only), update (write) | Attaches through the server's terminal route (SAR-checked) |
| `kubeadp-cli cronjob trigger` | `kubeadp.io` cronjobs/trigger | create | |
| `kubeadp-cli cronjob suspend/resume` | `kubeadp.io` cronjobs | get, update | |

> **Note:** `kubeadp-cli agent attach` and `kubeadp-cli session attach` both attach through the server's terminal routes; the server performs the pod exec with its own ServiceAccount, so the caller only needs the corresponding `kubeadp.io` subresource permission.

> **Note:** The web-user ClusterRole (`<release>-web-user`) included in the Helm chart already covers all CLI permissions. If a user already has the web-user role, no additional role is needed for `kubeadp-cli`.

## Run Access (spec.access)

Every Job, AgentSession and CronJob (through `jobTemplate`) can declare the Kubernetes access its run needs, through its own ServiceAccount. The operator creates one ServiceAccount per run (`kubeadp-session-<name>` for a session, `kubeadp-job-<name>` for a Job) and grants it the requested roles and own rules. The Agent pod runs with its own ServiceAccount `kubeadp-agent-<name>`, but kubeadp binds nothing to it. The rights belong to the run, not to the Agent.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: read-configmaps
  namespace: team-a
spec:
  agentRef: {name: dev-agent}
  project: web-app
  model: opencode/big-pickle
  access:
    # Bind existing roles to the run's ServiceAccount.
    roles:
      - kind: Role
        name: configmap-reader      # a namespaced Role in team-a
        namespace: team-a           # required for a Role
      - kind: ClusterRole
        name: view
        # no namespace: bound cluster-wide
    # Or declare own permissions. The operator creates the Role/ClusterRole.
    rules:
      - namespace: team-a
        apiGroups: [""]
        resources: ["secrets"]
        verbs: ["get", "list"]
```

### Who may grant what

The person who creates or changes an object may only give what they themselves have, exactly like Kubernetes does for roles:

- for `access.roles` they need the `bind` verb on the named Role/ClusterRole (in the binding's namespace, or cluster-wide when `namespace` is omitted);
- for `access.rules` they need the `escalate` verb on `roles` (in the rule's namespace) or `clusterroles` (cluster-wide); without `escalate`, name an existing role in `access.roles` for which you hold `bind`.

Both `access.roles` and `access.rules` accept at most 12 entries each. This is enforced by the `ValidatingAdmissionPolicy` `*-access-policy` (`failurePolicy: Fail`) in the Helm chart for `CREATE` and `UPDATE` of `agentsessions`, `jobs`, and `cronjobs` (`jobTemplate`), with one validation expression per list position so each expression stays within Kubernetes' CEL authorizer cost budget. It holds for `kubectl` and the console alike. Unchanged `spec.access` on update is not re-checked, and Jobs created by the CronJob controller are exempt because the CronJob itself was already checked.

What the *operator* may grant is configured by the chart value `controller.access`:

| Value | Default | Meaning |
|-------|---------|---------|
| `controller.access.grantAny` | `false` | `true` lets the operator bind and escalate any Role/ClusterRole and own any rule — the operator becomes as powerful as a cluster administrator. |
| `controller.access.grantableRoles` | `[]` | When `grantAny` is `false`, plain names allow binding only matching `ClusterRole`s (`bind` on those `resourceNames` in the controller ClusterRole), and `namespace/name` entries allow binding only matching `Role`s in that namespace (via a namespaced `Role`/`RoleBinding`). Own rules are never allowed. |
| `controller.access.apiAudiences` | `[]` | Further audiences of the Kubernetes API server. A cluster with its own service account issuer lists the issuer here, otherwise the admission policy refuses the access tokens of runs. |

A requested entry the operator is not allowed to grant is recorded in `status.access.bindings` with `state: refused` and a reason, and the `AccessGranted` condition becomes `False` (`AccessRefused`). A permanently refused entry fails a Job immediately with reason `AccessRefused` instead of waiting indefinitely.

### Status and effects

- `status.access.serviceAccountName` is the ServiceAccount created for the run.
- `status.access.bindings` lists every requested role binding and own rule with `state: granted`, `pending` or `refused` and a reason.
- A Job with access starts only after its bindings exist. The `AccessGranted` condition is `True` only when every entry is granted (`False` with `AccessPending` when any entry is pending, `False` with `AccessRefused` when any entry is refused).
- Bindings and owned roles are named deterministically from owner kind, namespace, name, and entry content (so reordering does not recreate them), carry owner kind and UID labels (`kubeadp.io/access-owner-kind`, `kubeadp.io/access-owner-uid`), and store owner namespace and name in annotations so names longer than 63 characters remain valid. Existing objects without the owner's labels are never modified and are reported as `refused`. When a binding's `roleRef` changes, it is deleted and recreated.
- Bindings are revoked on every reconcile when removed from `spec.access` (or when `spec.access` is cleared), on deletion, and immediately when a Job reaches `Completed` or `Failed`. A finalizer (`kubeadp.io/access`) is set whenever any entry lives outside the owner's namespace (other namespace or cluster-wide) and is removed only after all labeled objects are deleted.
- TokenRequest admission (`*-a2a-tokenrequest`) allows the server to request only the `kubeadp-mesh` audience and allows the controller to request only `kubeadp-mesh` or the Kubernetes API server audience, with an explicit lifetime of at most 3600 seconds.
- When the `AccessGranted` condition is `True`, the controller requests a bound ServiceAccount token (Kubernetes API server audience, 3600 s) for the run's own ServiceAccount and hands it to the agent daemon, which places it in the run's private directory. The run reaches the cluster with `kubectl`, `curl` or any client library through `KUBECONFIG`; see the next section.

Use `GET /api/v1/namespaces/{namespace}/access/roles` to list the roles you may grant (those the operator may grant *and* you may `bind`), each with its rules.

### Roles in the console

Roles are native Kubernetes `Role` and `ClusterRole` objects. The console manages them under **Roles** (sidebar, *System*) without copying them into kubeadp resources, and every read and write runs as you: the server only asks the API server on your behalf, so a right you do not have is shown as its own refusal message.

A role is offered in the *Access* section of a Job, Agent Session or Cron Job only when the operator may bind it *and* you may. The **Available for Access** switch marks exactly that. Turning it on creates, as you, a small `kubeadp-grant-<name>` `Role`/`ClusterRole` that grants `bind` on this one role to the controller's Service Account, plus the matching binding; turning it off, or deleting the role, removes them again. Roles marked this way are the ones the console lists as grantable.

What each console action needs:

| Action | Right you need |
|--------|----------------|
| List and view roles | `list` and `get` on `roles` / `clusterroles` (in the namespace, or cluster-wide) |
| Create, edit or delete a role | `create`, `update` or `delete` on `roles` / `clusterroles` |
| Bind a run to a role (`access.roles`) | `bind` on that role (in its namespace, or cluster-wide) |
| Turn **Available for Access** on | `bind` on the target role, plus the right to create the grant `Role`/`RoleBinding` for the operator — that is, to give the operator `bind` on that role |
| Declare own rules (`access.rules`) | `escalate` on `roles` (in the namespace) or `clusterroles` (cluster-wide) |
| Let runs read Secrets cluster-wide | a cluster role granting `get`/`list`/`watch` on `secrets` — the console warns before saving it |

System roles (label `kubernetes.io/bootstrapping`, or the name prefix `system:`) are shown read-only behind the *System Roles* filter and cannot be edited or deleted from the console. The Helm chart ships example administrator roles under `charts/kubeadp/templates/rbac/example-clusterroles.yaml` (enable with `rbac.examples.enabled`).

### Per-run API tokens

A run with granted access gets its own short-lived Kubernetes API token. The controller issues it with a `TokenRequest` (the API server's own audience, 3600 s; a cluster with its own service account issuer lists it in `controller.access.apiAudiences`) for the run's own ServiceAccount and delivers it to the agent daemon — inside the job start request and the session apply request, so the files exist before the run's process starts — and renews it over the daemon's `PUT /api/v1/jobs/{id}/access-token` and `PUT /api/v1/sessions/{name}/access-token` routes when less than a third of the lifetime is left, or at once when the daemon's boot id changes. When access is refused or removed, the same routes delete the token. Delivery failure sets the `AccessToken` condition to `False` on the run (`TokenRequestFailed`, `DeliveryFailed`); a daemon without the `access.token` capability never receives a token and the condition reads `False` (`Unsupported`), fail-closed.

The daemon writes the payload into a private per-run directory on a tmpfs (`/run/kubeadp-agent/…`, directory `0700`, files `0600`, never the workspace): `token`, `ca.crt` and a `kubeconfig` whose user entry uses `tokenFile`, so a renewed token is picked up by `kubectl` and every client library without restarting the run. The sandbox hides the access directories of all runs, shows a run only its own one (read-only) and sets `KUBECONFIG`. Runs with `sandbox: false` share the user of the agent and are not separated from each other. A run sees only its own directory — never the Agent's token, another run's token, and the token value never appears in logs, conditions, events, API responses or the state database. Files are replaced by rename inside the directory and removed when the run ends, on delete, on revocation, and for unknown runs at daemon start.

### Files of a run

| | Own folder | `contexts/` of the Projects | Jobs and sessions of others | Repository of repo-sync |
| --- | --- | --- | --- | --- |
| Job | read and write | read | no access | objects read-only |
| Session | read and write, its own Git repository | read | no access | objects read-only |

Commits of a session stay in its folder until it pushes them; those of a job stay in the job store, where other jobs cannot read them as files. New commits are passed on to a session inside its own sandbox, without network and credentials, so a manipulated repository gains nothing. Runs with `sandbox: false` are not separated.

## Credential Management

- Secrets mounted with restrictive file permissions (default `0600`)
- Supports both environment variable and file-based credential mounting
- Git authentication via SecretRef (HTTPS)

### Git Authentication for Private Repositories

When a Git context references a private repository, use `secretRef` to provide credentials.
The Secret is referenced by the `git.secretRef.name` field in the context spec.

#### HTTPS Token Authentication (Recommended)

For most Git providers, create a Secret with `username` and `password` keys.
The `password` field should contain a Personal Access Token (PAT), not your actual password.

**GitHub:**

```bash
kubectl create secret generic github-git-credentials \
  --from-literal=username=x-access-token \
  --from-literal=password=ghp_YourGitHubPAT
```

**GitLab:**

```bash
kubectl create secret generic gitlab-git-credentials \
  --from-literal=username=oauth2 \
  --from-literal=password=glpat-YourGitLabPAT
```

**Bitbucket:**

```bash
kubectl create secret generic bitbucket-git-credentials \
  --from-literal=username=x-token-auth \
  --from-literal=password=YourBitbucketAppPassword
```

**Azure DevOps:**

```bash
kubectl create secret generic azdo-git-credentials \
  --from-literal=username=pat \
  --from-literal=password=YourAzureDevOpsPAT
```

Then reference the Secret in your Git context:

```yaml
contexts:
  - name: private-source
    type: Git
    git:
      repository: https://github.com/org/private-repo.git
      ref: main
      secretRef:
        name: github-git-credentials
    mountPath: source
```

#### Provider Username Reference

| Git Provider | Username | Token Type |
|-------------|----------|------------|
| GitHub | `x-access-token` | Personal Access Token (PAT) |
| GitLab | `oauth2` | Personal/Project/Group Access Token |
| Bitbucket | `x-token-auth` | App Password |
| Azure DevOps | (any non-empty string) | Personal Access Token (PAT) |

### Credential Mounting Options

```yaml
# Environment variable
credentials:
  - name: api-key
    secretRef:
      name: my-secrets
      key: api-key
    env: API_KEY

# File mount with restricted permissions
credentials:
  - name: ssh-key
    secretRef:
      name: ssh-keys
      key: id_rsa
    mountPath: /home/agent/.ssh/id_rsa
    fileMode: 0400
```

## TLS and CA Certificate Management

When Jobs need to access private Git servers or internal HTTPS services that use self-signed or private CA certificates, use the Agent's `caBundle` field to provide custom CA certificates.

### Recommended: Custom CA Bundle

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: internal-agent
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  kubeadpImage: ghcr.io/cjblackout/kubeadp-agent:2026.12.2
  workspaceDir: /workspace
  caBundle:
    configMapRef:
      name: corporate-ca-bundle
      key: ca-bundle.crt
```

The CA certificate is mounted into all containers (init containers and worker container) at `/etc/ssl/certs/custom-ca/tls.crt` and `CUSTOM_CA_CERT_PATH` is set in all containers. The `repo-sync` container trusts the custom CA for `git clone`, and the `url-fetch` container appends it to the system certificate pool.

This approach is compatible with [cert-manager trust-manager](https://cert-manager.io/docs/trust/trust-manager/), which can automatically distribute CA bundles as ConfigMaps across namespaces.

### Avoid: Disabling TLS Verification

Do not use `InsecureSkipTLSVerify` or `GIT_SSL_NO_VERIFY=true` to work around certificate issues. Disabling TLS verification exposes the agent to man-in-the-middle attacks. Always configure the correct CA bundle instead.

See [Custom CA Certificates](features/enterprise.md#custom-ca-certificates) for detailed configuration examples.

### Optional TLS between agents and the kubeadp server

By default the HTTP API server listens on plain HTTP in-cluster and the agents reach it over the Service with a ServiceAccount token. You can turn on TLS for that traffic with the Helm chart:

```yaml
server:
  tls:
    secretName: kubeadp-server-tls   # Secret of type kubernetes.io/tls (tls.crt, tls.key)
    # caSecretName: kubeadp-server-ca # Optional separate CA Secret, defaults to caKey of secretName
    # caKey: ca.crt                   # Key holding the CA cert, default ca.crt
```

The certificate must cover the server's Service DNS name, both `<release>-server.<namespace>.svc` and its fully-qualified variant `<release>-server.<namespace>.svc.cluster.local` (an agent may reach the server over either form, and TLS verification fails if the certificate does not name the host actually used). Use cert-manager (or any issuer) to get one — the chart only consumes a Secret and creates no certificate itself.

When a certificate is configured:

- The server terminates TLS on the same port (min TLS 1.2) and the certificate is reloaded in place when the Secret is updated, so rotation does not require a restart.
- The controller passes the operator URL to every agent as `https://`, mounts the CA certificate into every agent pod (`<agent>-server-ca` ConfigMap) and sets `KUBEADP_SERVER_CA_FILE` so the agent trusts that CA in addition to the system roots when talking to the server. A changed CA rolls the agent pod (the template is annotated with a checksum of the CA object) so the new trust is picked up.
- Only the CA certificate is mounted into agent pods — never the private key.
- Without `secretName` (the default) nothing changes: the server listens on plain HTTP and no extra objects are created.
- When the server is exposed through an Ingress or a Gateway, that entry point must speak TLS to the backend — for example `nginx.ingress.kubernetes.io/backend-protocol: HTTPS` on the `kubeadp-server` Service, or a `BackendTLSPolicy` on the Gateway API route. Otherwise the front ends and the server would disagree on the scheme.

## Controller Pod Security

The controller runs with hardened security settings:

- `runAsNonRoot: true`
- `allowPrivilegeEscalation: false`
- All Linux capabilities dropped

## Agent Pod Security

### Default Security Context

kubeadp applies a restricted security context by default to all agent containers (init containers and the worker container). When no custom `securityContext` is specified in `podSpec`, the following defaults are applied:

- `allowPrivilegeEscalation: false` - prevents containers from gaining additional privileges
- `capabilities: drop: ["ALL"]` - drops all Linux capabilities
- `seccompProfile: type: RuntimeDefault` - enables the default seccomp profile

These defaults align with the Kubernetes [Restricted Pod Security Standard](https://kubernetes.io/docs/concepts/security/pod-security-standards/#restricted) and are suitable for most workloads.

You can override these defaults or add stricter settings using `podSpec.securityContext` (container-level) and `podSpec.podSecurityContext` (pod-level). See [Pod Security](features/pod-configuration.md#pod-security) for details.

### Runtime Isolation

The job and session sandbox isolates the filesystem, the process tree and (on some backends) Unix-socket access, but it does **not** isolate the network by default: a run shares the Agent pod's network namespace, so its egress is whatever the cluster allows. To restrict an Agent's network access, apply Kubernetes **NetworkPolicies** — the sandbox provides no default network isolation (the opt-in `net: relay` mode is the exception).

Every job and session also works in a home directory of its own, separate from the Agent's home and from the other runs: nothing a run leaves there (shell files, engine hooks, plugins, tool configuration) is visible to another run or to the Agent, and the Agent's home is readable by a run but writable by none of them. The small configuration files of the Agent's home are copied into the run's home, the known engine folders are linked read-only, and a few shared caches and the session transcripts the Agent needs to continue and retry a session stay writable for all runs. A sign-in an engine renews inside a run goes back to the Agent's home. A job's home lives with the job (kept for its retries) and a session's home until the session is deleted; a session that sets `HOME` in its environment works in that directory instead. See the `kubeadp-agent` SPEC (§6.5a) for the full list.

For production deployments, consider additional isolation measures:

- Configuring Pod Security Standards (PSS) at the namespace level
- Using `spec.podSpec.runtimeClassName` for gVisor or Kata Containers isolation
- Applying NetworkPolicies to restrict Agent Pod network access
- Setting resource limits via LimitRange or ResourceQuota

### System calls and limits of a run

The programs of a job or session cannot mount, create namespaces, trace other processes or use `bpf`, `io_uring`, kernel keys and kernel modules. They have no capabilities, at most 4096 processes and threads per user and 65536 open files per process. Debuggers, `strace` and programs that build their own sandbox (`unshare`, `bwrap`, rootless containers) therefore do not work inside a run.

### gVisor and seccomp

Every job and session runs in a sandbox inside the Agent pod, and on gVisor that sandbox needs user namespaces. When gVisor applies the seccomp profile of the container itself (runsc with OCI seccomp enabled), `RuntimeDefault` blocks them and no job can start: the Agent reports `SandboxReady=False` and its jobs wait. Turn the profile off for Agents on such nodes; gVisor already keeps the system calls of the container away from the host kernel:

```yaml
spec:
  podSpec:
    runtimeClassName: gvisor
    securityContext:
      allowPrivilegeEscalation: false
      capabilities:
        drop: ["ALL"]
      seccompProfile:
        type: Unconfined
```

`securityContext` replaces the default as a whole, so repeat the other two settings.

### Example: Enhanced Isolation

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: secure-agent
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  kubeadpImage: ghcr.io/cjblackout/kubeadp-agent:2026.12.2
  workspaceDir: /workspace
  podSpec:
    # Enhanced isolation with gVisor
    runtimeClassName: gvisor
    # Labels for NetworkPolicy targeting
    labels:
      network-policy: agent-restricted
    # Tighter container security
    securityContext:
      runAsNonRoot: true
      allowPrivilegeEscalation: false
      readOnlyRootFilesystem: true
      capabilities:
        drop:
          - ALL
    # Pod-level security
    podSecurityContext:
      runAsUser: 1000
      runAsGroup: 1000
      fsGroup: 1000
```

## Private Registry Authentication

When agent images are hosted in private registries that require authentication, configure `imagePullSecrets` on the Agent. The referenced Secrets must be of type `kubernetes.io/dockerconfigjson` and exist in the same namespace as the Agent.

See [Private Registry Authentication](features/enterprise.md#private-registry-authentication) for configuration examples.

## Network Proxy Configuration

Enterprise environments often require outbound traffic to pass through a corporate proxy. kubeadp supports proxy configuration at both the Agent level and the cluster level via `KubeadpConfig`. Agent-level settings override cluster-level settings.

See [HTTP/HTTPS Proxy Configuration](features/enterprise.md#httphttps-proxy-configuration) for configuration examples.

## Best Practices

- **Never commit secrets to Git** - use Kubernetes Secrets, External Secrets Operator, or HashiCorp Vault
- **Apply NetworkPolicies** to limit Agent Pod egress to required endpoints only
- **Enable Kubernetes audit logging** to track Job creation and execution

## Share Link Security

When [Session Share Links](features/share-link.md) are enabled on an `AgentSession` (`spec.share.enabled: true`), the controller generates a cryptographic token stored in a Secret:

- **Token**: 32-byte random value, base64url-encoded (no padding)
- **Storage**: Secret `{session-name}-share` in the session's namespace
- **Authentication**: Token-based, no Kubernetes credentials required
- **Authorization**: Optional CIDR allowlist (`allowedIPs`) and expiry (`expiresAt`). The client IP is the direct peer address; behind a reverse proxy or gateway set `server.trustedProxyCIDRs` (chart) / `--trusted-proxy-cidrs` to the proxy addresses so `X-Forwarded-For` is honoured for requests from them (otherwise every client appears with the proxy address and a forged header is never trusted)
- **Read-only**: shared links are read-only unless `spec.share.readOnly` is `false`
- **Audit**: All share link access is logged in the server access log
- **Cleanup**: the Secret is removed when the session is deleted or `spec.share.enabled` is set to `false`

> **Security note**: Share links bypass Kubernetes RBAC by design. Use `allowedIPs` to restrict access to trusted networks, and set `expiresAt` to limit the lifetime of the token. See [Share Link](features/share-link.md) for full security details.

## System Containers and Extra Environment Variables

The `podSpec` field supports adding system containers and extra environment variables to Agent pods. This is commonly used for:

- **OpenShift SCC compatibility**: Add sidecar containers that satisfy Security Context Constraints
- **Private npm registries**: Inject authentication tokens via environment variables
- **Corporate CA bundles**: Mount CA certificates from ConfigMaps

See [Pod Configuration](features/pod-configuration.md) for detailed examples.

## Controller RBAC

The controller ClusterRole includes permissions for:

- Jobs, Agents, AgentTemplates, CronJobs, KubeadpConfigs: full CRUD
- Pods, ConfigMaps, Secrets, Services, Deployments: managed by the controller

When adding custom RBAC, ensure the controller has `agents/finalizers` permission to set owner references with `blockOwnerDeletion` (required on OpenShift).

## Next Steps

- [Getting Started](getting-started.md) - Installation and basic usage
- [Features](features/index.md) - Context system, concurrency, and more
- [Setting Up an Agent](setting-up-agent.md) - Agent configuration, images, and features
- [Architecture](architecture.md) - System design and API reference

## Agent API credentials

The controller creates one Secret per Agent, `<agent>-kubeadp`, owned by the Agent, with a single random key `api-token` (the bearer token of that Agent's `/api/v1` API). The Secret is generated once and never rotated or overwritten by reconcile; it is read only by the controller, the kubeadp server and that Agent. There is no shared team or peer-group Secret.

| Caller | Target | Credential | Allowed Endpoints |
|---|---|---|---|
| Controller / kubeadp server | Agent `/api/v1/*` and `/api/v1/a2a/deliver` | That Agent's own `<agent>-kubeadp` `api-token` | All operator routes on that Agent only (`401` for any other Agent's token or a `kubeadp-server`/`kubeadp-mesh` JWT) |
| Run (session or job) | kubeadp server `POST /api/v1/namespaces/{ns}/jobs` | The run's own access token (`spec.access`), or a pod-bound `kubeadp-mesh` token of its ServiceAccount | Create jobs in its own namespace, impersonating the run SA (`jobs:start` policy + `create` on `jobs`; restricted options/contexts checked against starter or ConfigMap SAR) |
| Run (session or job) | kubeadp server `/api/v1/a2a/v1/{directory,messages,read,audit}` | Agent's pod-bound `kubeadp-mesh` token | A2A mesh routes authorized by `A2APolicy` |
| Run (session or job) | Own Agent HTTP listener (`127.0.0.1`) | None | No route: a run token is not accepted (`401`). Hooks and MCP tools of a run use the Unix delivery socket |
| User / `kubeadp-cli` | kubeadp server `/api/v1/*` | Kubernetes bearer token or OIDC session cookie + CSRF header | Routes authorized by `SubjectAccessReview` (`RouteAuthzTable`) |
| Probes | Agent `/healthz`, `/readyz` | None | Liveness and readiness only |

- The Agent pod mounts the Secret read-only at `/etc/kubeadp` and exports the path as `KUBEADP_API_TOKEN_FILE`. A Job is one job on the daemon, so the `api-token` is only ever held by the Agent pod.
- **Jobset peer file reads**: members of the same jobset may read-only inspect each other's job worktrees via `GET /api/v1/jobs/{job_id}/files`, `/cat`, and `/diff` (or the `peer_files` / `peer_cat` MCP tools). Cross-jobset requests are refused (`403 jobset_route_forbidden`), path traversal is rejected, responses are size-capped and secret-masked, every read is audit-logged without content, and the sandbox continues to deny direct disk access to sibling worktrees.
- The controller and the kubeadp server read the token from the Secret to query job results and to proxy requests to the worker. The server adds the bearer header itself; the token is never forwarded to the browser, written to logs, events or status.
- Agents get no Kubernetes API rights, as before.
- The sandbox of a worker job only passes through environment variables on its allow-list (`default_env_allow`: for example `PATH`, `HOME`, `A2A_*`, `KUBEADP_JOBSET_ID`, `KUBEADP_JOBSET_CREDENTIALS_FILE`, `KUBEADP_SANDBOX_HOME`; the operator adds `OPENCODE_*`, the Agent's credential `env` names, the proxy variables when `proxy` is set, and the `podSpec.extraEnv` names). The operator secret variables (`KUBEADP_API_TOKEN*`, `KUBEADP_JOBSET_ROOT_KEY*`, `KUBEADP_GIT_*`, `*_TOKEN_FILE`, `*_ROOT_KEY_FILE`, and any variable whose value is the path of the token or root key file) are hard-denied regardless of wildcard patterns or extra entries. Git host credentials (`KUBEADP_GIT_TOKEN_<n>`, `KUBEADP_GIT_USERNAME_<n>`, `KUBEADP_GIT_CREDENTIALS`) therefore never reach a job; they exist once per Git host in the worker and repo-sync only. Before the fork release that introduced the deny-list the wildcard `KUBEADP_*` passed them to jobs: rotate any Git token an Agent held at that time.
- A secret file that the policy hides (the API token and the jobset root key) is replaced inside the job's sandbox by `/dev/null` (gVisor and Kata/runc backends alike): `ls` shows a character device (1, 3), `test -r` says readable, and a read returns 0 bytes. That is the masking working, not an exposure; check the size or read the content to tell. Right before the job process starts, the sandbox verifies that no hidden file still returns data and refuses to start (exit 125) otherwise, so an unsupported runtime fails closed instead of running unprotected.

## REST API Authorization Matrix

When authentication is enabled, every `/api/v1` endpoint enforces a Kubernetes `SubjectAccessReview` (SAR) in the `kubeadp.io` API group, in the namespace of the request. A route without a rule is refused (default-deny). The table is generated from `internal/server/authz.go` (`RouteAuthzTable`), where each route lists the resource, verb and subresource it needs; grant a capability by granting that RBAC rule. Example ClusterRoles (`viewer`, `operator`, `admin`) are available in the Helm chart when `rbac.examples.enabled=true`.

Two endpoints are exempt from the SAR gate by design: `GET /api/v1/info` and `GET /api/v1/features`. They are authenticated-only metadata endpoints — the auth middleware still rejects unauthenticated callers with `401`, but they require no RBAC rule, so a namespaced user can read them without cluster-scoped `kubeadpconfigs` access.

Job actions (`retry`, `kill`, `message`, `commit`, ...) append `actionRequests`; the server does this with its own client after the per-capability check, so a caller holding only `jobs/kill` can kill without holding `update` on `jobs`. The caller's identity is recorded in the request.

The same pattern covers `jobs/quota-override`: the server patches the `kubeadp.io/quota-override="true"` annotation with its own client after the per-capability check, so a caller can release a quota-held Job without holding `update` on `jobs` itself. The session terminal is a WebSocket proxied to the session's Agent daemon at `/api/v1/namespaces/{namespace}/agentsessions/{name}/terminal`: `get` on `agentsessions/terminal` attaches read-only, `update` attaches with write (one writer per session). Every attach is audited with the `X-Kubeadp-Caller` header, which the proxy sets to the caller's identity. `agents/quota` gates reading the Agent's unified provider quota snapshot.

The system control-plane log endpoints (`GET /api/v1/system/logs`, `GET /api/v1/system/logs/{pod}`) are cluster-scoped and require `get` on the `kubeadpconfigs/logs` subresource, so they are for administrators only (the example `admin` ClusterRole grants it; the web-user role does not). The server reads the release's controller/server/tracker pods with its own ServiceAccount, limited to its own namespace and this release; a pod that is not one of them is refused with `404`. The server additionally holds a namespaced `Role` (`<release>-server-logs`) in its own namespace for `pods` (`get`, `list`) and `pods/log` (`get`).

| Method & Path | Resource | Verb | Subresource |
| :--- | :--- | :--- | :--- |
| `GET /api/v1/info` | — (authenticated only, no SAR) | — | — |
| `GET /api/v1/features` | — (authenticated only, no SAR) | — | — |
| `GET /api/v1/namespaces` | `jobs` | `list` | — |
| `GET /api/v1/jobs` | `jobs` | `list` | — |
| `GET /api/v1/namespaces/{namespace}/jobs` | `jobs` | `list` | — |
| `POST /api/v1/namespaces/{namespace}/jobs` | `jobs` | `create` | — |
| `POST /api/v1/namespaces/{namespace}/jobs/name-preview` | `jobs` | `create` | — |
| `GET /api/v1/namespaces/{namespace}/jobs/{name}` | `jobs` | `get` | — |
| `PATCH /api/v1/namespaces/{namespace}/jobs/{name}` | `jobs` | `update` | — |
| `PUT /api/v1/namespaces/{namespace}/jobs/{name}/access` | `jobs` | `update` | — |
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
| `GET /api/v1/namespaces/{namespace}/jobs/{name}/quota-override/right` | `jobs` | `get` | — |
| `GET /api/v1/namespaces/{namespace}/jobs/{name}/export` | `jobs` | `get` | `export` |
| `GET /api/v1/namespaces/{namespace}/jobs/{name}/diff` | `jobs` | `get` | `diff` |
| `GET /api/v1/namespaces/{namespace}/jobs/{name}/files` | `jobs` | `get` | `files` |
| `GET /api/v1/namespaces/{namespace}/jobs/{name}/cat` | `jobs` | `get` | `files` |
| `GET /api/v1/namespaces/{namespace}/jobs/{name}/job-log` | `jobs` | `get` | `logs` |
| `GET /api/v1/namespaces/{namespace}/jobs/{name}/report` | `jobs` | `get` | `logs` |
| `GET /api/v1/namespaces/{namespace}/jobs/{name}/events` | `jobs` | `get` | `events` |
| `GET /api/v1/namespaces/{namespace}/jobs/{name}/todo` | `jobs` | `get` | `todo` |
| `GET /api/v1/namespaces/{namespace}/jobs/{name}/permissions` | `jobs` | `get` | `permissions` |
| `GET /api/v1/cronjobs` | `cronjobs` | `list` | — |
| `GET /api/v1/namespaces/{namespace}/cronjobs` | `cronjobs` | `list` | — |
| `POST /api/v1/namespaces/{namespace}/cronjobs` | `cronjobs` | `create` | — |
| `GET /api/v1/namespaces/{namespace}/cronjobs/{name}` | `cronjobs` | `get` | — |
| `PUT /api/v1/namespaces/{namespace}/cronjobs/{name}` | `cronjobs` | `update` | — |
| `PATCH /api/v1/namespaces/{namespace}/cronjobs/{name}` | `cronjobs` | `update` | — |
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
| `PATCH /api/v1/namespaces/{namespace}/agenttemplates/{name}` | `agenttemplates` | `update` | — |
| `DELETE /api/v1/namespaces/{namespace}/agenttemplates/{name}` | `agenttemplates` | `delete` | — |
| `GET /api/v1/agentsessions` | `agentsessions` | `list` | — |
| `GET /api/v1/namespaces/{namespace}/agentsessions` | `agentsessions` | `list` | — |
| `POST /api/v1/namespaces/{namespace}/agentsessions` | `agentsessions` | `create` | — |
| `POST /api/v1/namespaces/{namespace}/agentsessions/name-preview` | `agentsessions` | `create` | — |
| `GET /api/v1/namespaces/{namespace}/agentsessions/{name}` | `agentsessions` | `get` | — |
| `PATCH /api/v1/namespaces/{namespace}/agentsessions/{name}` | `agentsessions` | `update` | — |
| `PUT /api/v1/namespaces/{namespace}/agentsessions/{name}/access` | `agentsessions` | `update` | — |
| `DELETE /api/v1/namespaces/{namespace}/agentsessions/{name}` | `agentsessions` | `delete` | — |
| `POST /api/v1/namespaces/{namespace}/agentsessions/{name}/start` | `agentsessions` | `update` | — |
| `POST /api/v1/namespaces/{namespace}/agentsessions/{name}/stop` | `agentsessions` | `update` | — |
| `POST /api/v1/namespaces/{namespace}/agentsessions/{name}/restart` | `agentsessions` | `update` | — |
| `GET /api/v1/namespaces/{namespace}/agentsessions/{name}/log` | `agentsessions` | `get` | `logs` |
| `GET /api/v1/namespaces/{namespace}/agentsessions/{name}/files` | `agentsessions` | `get` | `files` |
| `GET /api/v1/namespaces/{namespace}/agentsessions/{name}/cat` | `agentsessions` | `get` | `files` |
| `POST /api/v1/namespaces/{namespace}/agentsessions/{name}/message` | `agentsessions` | `update` | `input` |
| `GET /api/v1/namespaces/{namespace}/agentsessions/{name}/terminal` | `agentsessions` | `get` | `terminal` |
| `GET /api/v1/namespaces/{namespace}/teams` | `agents` | `list` | `teams` |
| `GET /api/v1/namespaces/{namespace}/teams/{group}` | `agents` | `get` | `teams` |
| `GET /api/v1/config` | `kubeadpconfigs` | `get` | — |
| `PUT /api/v1/config` | `kubeadpconfigs` | `update` | — |
| `PATCH /api/v1/config` | `kubeadpconfigs` | `update` | — |
| `GET /api/v1/system/logs` | `kubeadpconfigs` | `get` | `logs` |
| `GET /api/v1/system/logs/{pod}` | `kubeadpconfigs` | `get` | `logs` |
| `GET /api/v1/agents` | `agents` | `list` | — |
| `GET /api/v1/namespaces/{namespace}/agents` | `agents` | `list` | — |
| `POST /api/v1/namespaces/{namespace}/agents` | `agents` | `create` | — |
| `GET /api/v1/namespaces/{namespace}/agents/{name}` | `agents` | `get` | — |
| `PUT /api/v1/namespaces/{namespace}/agents/{name}` | `agents` | `update` | — |
| `PATCH /api/v1/namespaces/{namespace}/agents/{name}` | `agents` | `update` | — |
| `DELETE /api/v1/namespaces/{namespace}/agents/{name}` | `agents` | `delete` | — |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/suspend` | `agents` | `update` | — |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/resume` | `agents` | `update` | — |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/update-now` | `agents` | `update` | — |
| `GET /api/v1/namespaces/{namespace}/agentsessions/{name}/share` | `agentsessions` | `get` | `share` |
| `POST /api/v1/namespaces/{namespace}/agentsessions/{name}/share` | `agentsessions` | `update` | `share` |
| `DELETE /api/v1/namespaces/{namespace}/agentsessions/{name}/share` | `agentsessions` | `update` | `share` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/terminal` | `agents` | `create` | `terminal` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/quota` | `agents` | `get` | `quota` |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/quota/refresh` | `agents` | `update` | `quota` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/worker/info` | `agents` | `get` | `worker/info` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/worker/capabilities` | `agents` | `get` | `worker/capabilities` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/worker/models` | `agents` | `get` | `worker/models` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/worker/quota` | `agents` | `get` | `worker/quota` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/worker/projects` | `agents` | `get` | `worker/projects` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/pods` | `agents` | `get` | `pods` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/pods/{pod}/logs` | `agents` | `get` | `pods/log` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/worker/jobs` | `agents` | `get` | `worker/jobs` |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/worker/jobs` | `agents` | `update` | `worker/jobs` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/status` | `agents` | `get` | `worker/auth` |
| `GET /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/methods` | `agents` | `get` | `worker/auth` |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/start` | `agents` | `update` | `worker/auth` |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/code` | `agents` | `update` | `worker/auth` |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/cancel` | `agents` | `update` | `worker/auth` |
| `PUT /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/credentials` | `agents` | `update` | `worker/auth` |
| `DELETE /api/v1/namespaces/{namespace}/agents/{name}/worker/auth/credentials/{provider}` | `agents` | `update` | `worker/auth` |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/worker/gc` | `agents` | `update` | `worker/maintenance` |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/worker/init` | `agents` | `update` | `worker/maintenance` |
| `POST /api/v1/namespaces/{namespace}/agents/{name}/worker/jobs/repair` | `agents` | `update` | `worker/jobs` |
| `GET /api/v1/namespaces/{namespace}/projects` | `projects` | `list` | — |
| `POST /api/v1/namespaces/{namespace}/projects` | `projects` | `create` | — |
| `GET /api/v1/namespaces/{namespace}/projects/{name}` | `projects` | `get` | — |
| `PUT /api/v1/namespaces/{namespace}/projects/{name}` | `projects` | `update` | — |
| `PATCH /api/v1/namespaces/{namespace}/projects/{name}` | `projects` | `update` | — |
| `DELETE /api/v1/namespaces/{namespace}/projects/{name}` | `projects` | `delete` | — |
| `GET /api/v1/namespaces/{namespace}/projects/{name}/repos/{repo}/branches` | `projects` | `get` | — |
| `GET /api/v1/namespaces/{namespace}/projects/{name}/contexts/{context}` | `projects` | `get` | `contexts` |
| `POST /api/v1/namespaces/{namespace}/teams` | `teams` | `create` | — |
| `PUT /api/v1/namespaces/{namespace}/teams/{group}` | `teams` | `update` | — |
| `DELETE /api/v1/namespaces/{namespace}/teams/{group}` | `teams` | `delete` | — |
| `POST /api/v1/namespaces/{namespace}/teams/{group}/members/{agent}/move` | `teams` | `update` | — |
| `GET /api/v1/schemas/{kind}` | `agents` | `list` | — |
| `GET /api/v1/namespaces/{namespace}/references/{kind}` | `agents` | `list` | — |
| `GET /api/v1/namespaces/{namespace}/references/{kind}/{name}/keys` | `agents` | `list` | the caller also needs `get` on the Secret or ConfigMap; only key names are returned |
| `GET /api/v1/namespaces/{namespace}/storageclasses` | `agents` | `create` | — |
| `GET /api/v1/a2a/v1/directory` | `agents` | `list` | — |
| `GET /api/v1/a2a/v1/audit` | `agents` | `get` | `a2a/audit` |
| `GET /api/v1/namespaces/{namespace}/a2apolicies` | `a2apolicies` | `list` | — |
| `GET /api/v1/namespaces/{namespace}/a2apolicies/{name}` | `a2apolicies` | `get` | — |
| `POST /api/v1/namespaces/{namespace}/a2apolicies` | `a2apolicies` | `create` | — |
| `PUT /api/v1/namespaces/{namespace}/a2apolicies/{name}` | `a2apolicies` | `update` | — |
| `DELETE /api/v1/namespaces/{namespace}/a2apolicies/{name}` | `a2apolicies` | `delete` | — |
| `GET /api/v1/namespaces/{namespace}/a2a/can-message` | `a2apolicies` | `get` | — |
| `GET /api/v1/namespaces/{namespace}/access/roles` | `access` | `list` | `roles` |
| `GET /api/v1/namespaces/{namespace}/access/discovery` | `access` | `list` | `discovery` |
| `GET /api/v1/namespaces/{namespace}/roles` | `roles` | `list` | — |
| `POST /api/v1/namespaces/{namespace}/roles` | `roles` | `create` | — |
| `GET /api/v1/namespaces/{namespace}/roles/{name}` | `roles` | `get` | — |
| `PUT /api/v1/namespaces/{namespace}/roles/{name}` | `roles` | `update` | — |
| `DELETE /api/v1/namespaces/{namespace}/roles/{name}` | `roles` | `delete` | — |
| `POST /api/v1/namespaces/{namespace}/roles/{name}/available` | `roles` | `update` | `available` |
| `GET /api/v1/clusterroles` | `clusterroles` | `list` | — |
| `POST /api/v1/clusterroles` | `clusterroles` | `create` | — |
| `GET /api/v1/clusterroles/{name}` | `clusterroles` | `get` | — |
| `PUT /api/v1/clusterroles/{name}` | `clusterroles` | `update` | — |
| `DELETE /api/v1/clusterroles/{name}` | `clusterroles` | `delete` | — |
| `POST /api/v1/clusterroles/{name}/available` | `clusterroles` | `update` | `available` |

## Login with an external OIDC provider (Authelia)

The dashboard can sign users in with an OIDC provider that the Kubernetes API server does not know. The server verifies the provider's ID tokens itself (signature, issuer, audience, expiry) and maps the claims to a Kubernetes user and groups that it impersonates, so Kubernetes RBAC and the per-capability checks (`jobs/kill`, ...) apply to real people. ServiceAccount tokens keep working next to it.

Every impersonated name carries a mandatory prefix (`oidc:` by default; a prefix that is empty or starts with `system:` or `kube` is refused), so a token can never claim a built-in identity such as `system:masters`.

**Authelia client** (public client with PKCE, or confidential with a secret):

```yaml
identity_providers:
  oidc:
    clients:
      - client_id: kubeadp
        client_name: kubeadp dashboard
        public: true                     # PKCE; use client_secret instead for a confidential client
        authorization_policy: two_factor
        redirect_uris: ['https://dashboard.example.com/auth/callback']
        scopes: [openid, profile, email, groups, offline_access]
        grant_types: [authorization_code, refresh_token]
        response_types: [code]
        token_endpoint_auth_method: none
```

**Chart values:**

```yaml
server:
  auth:
    enabled: true
    oidc:
      enabled: true
      issuer: https://auth.example.com
      clientId: kubeadp
      redirectUrl: https://dashboard.example.com/auth/callback
      allowedGroups: [admins, dev]      # optional: only these groups are taken from the token
      secretName: kubeadp-oidc          # Secret with cookie-secret (>= 32 random bytes) and optional client-secret
      # caSecretName: issuer-ca         # Secret with ca.crt when the issuer uses a private CA
```

**RBAC** for the signed-in users (names are prefixed):

```yaml
kind: ClusterRoleBinding
metadata: {name: kubeadp-admins}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: kubeadp-admin}   # see rbac.examples.enabled
subjects: [{kind: Group, name: "oidc:admins", apiGroup: rbac.authorization.k8s.io}]
```

**Impersonation.** The server's ServiceAccount needs `impersonate` on users and groups. The prefix guarantees the names it asks for are `oidc:*`; to also restrict it in RBAC, limit `resourceNames` of the `groups` rule to the prefixed groups you use (`oidc:admins`, ...).

**How the login works.** The browser goes to `/auth/login`; the server runs the authorization-code flow with PKCE and state/nonce against the issuer (so the issuer needs no CORS setup and may be external). It keeps the refresh token in an encrypted HttpOnly cookie and the ID token in an HttpOnly `kubeadp_session` cookie: page scripts never hold a token. API requests authenticate with that cookie; requests that change state must also carry `X-Requested-With` (CSRF), which the UI adds. The UI refreshes the session shortly before the ID token expires (`/auth/refresh`); the refresh chain ends at `sessionLifetime` (default 12h) even if the provider would keep refreshing. A token too large for a cookie (many groups) is handed to the page in the URL fragment instead and the UI keeps it itself. Logout (`/auth/logout`) clears the cookies and sends the browser to the provider's end-session endpoint with `id_token_hint` and `post_logout_redirect_uri`. If the issuer is unreachable at startup the server still starts and retries discovery. Bearer tokens (ServiceAccount tokens, or an ID token of the provider sent as `Authorization: Bearer`, for example by a CLI) keep working. A session cookie may only carry an ID token of the configured OIDC issuer: a token from any other issuer found in the `kubeadp_session` cookie is answered `401` and is never sent to the Kubernetes TokenReview, so a browser session can never authenticate with an unrelated token.

**Provider outage.**
- The provider is probed by the server itself; `GET /auth/config` reports `providerAvailable` and `providerCheckedAt`.
- The sign-in page reads it and shows the unavailable state instead of redirecting to a provider that will not answer.
- While a session is active, a provider that is unreachable during a refresh (timeout, network error, 5xx, 408, 429, or a signing-key fetch failure) does not end it.
- The server keeps the cookies and answers `503` with `code: identity_provider_unavailable` and a `Retry-After`.
- The UI shows an "Identity Provider Unavailable" banner with the last attempt time and a Retry.
- Retries grow from 5 s to 60 s; the session recovers when the provider answers again.
- Only an explicit grant refusal (a 4xx other than 408/429, e.g. `invalid_grant`) ends the session with `401`.

**Claim mapping and access control**
- `usernameClaim` / `groupsClaim` accept dotted paths (Keycloak roles: `realm_access.roles`); groups may be a list or a comma/space separated string. With `usernameClaim: email` the email must be verified unless `allowUnverifiedEmail`.
- `allowedGroups` limits which groups are taken from the token; `requiredGroups` and `requiredClaims` refuse the login (403) for users who do not match.
- `extraAudiences` accepts tokens issued to other clients of the same provider (a token for several audiences must name an accepted `azp`).
- `authParams` adds authorization request parameters (`prompt: login`, `acr_values`, `max_age`).
- `usernamePrefix` / `groupsPrefix` are mandatory; every impersonated name carries them.

**Operations.** The cookie key may be several comma separated keys (newest first): cookies sealed with an older key still open, so keys can be rotated without logging everyone out. `/auth/login`, `/auth/callback` and `/auth/refresh` are rate limited (30 per minute per client address, 1000 overall). Logins, refusals and failures are logged (never tokens). The redirect URL must be https (http only for localhost) and end in `/auth/callback`.

**Provider notes.** Keycloak: add a Group Membership mapper (full path off, add to ID token) or use `realm_access.roles`; allow `offline_access` for refresh (a user or client that may not have offline tokens is not locked out: when the provider refuses the scope, the server retries the login once without it and remembers that for the browser, so the session then lasts as long as the provider's SSO session); when the server reaches Keycloak on an in-cluster address set `discoveryUrl` (the document's issuer must still equal `issuer`). Authelia: scopes `openid profile email groups offline_access`. Entra ID and Okta: use the group/role claim your tenant emits (Entra sends group object IDs and may omit the claim for users in many groups). Google emits no groups claim; use `requiredClaims` such as `hd` and bind RBAC to users.

**Flags** (`kubeadp server`): `--oidc-issuer`, `--oidc-discovery-url`, `--oidc-client-id`, `--oidc-redirect-url`, `--oidc-scopes`, `--oidc-username-claim`, `--oidc-groups-claim`, `--oidc-username-prefix`, `--oidc-groups-prefix`, `--oidc-allowed-groups`, `--oidc-required-groups`, `--oidc-required-claim`, `--oidc-extra-audiences`, `--oidc-allow-unverified-email`, `--oidc-auth-param`, `--oidc-session-lifetime`, `--oidc-post-logout-redirect-url`, `--oidc-ca-file`; secrets from the environment: `KUBEADP_OIDC_COOKIE_SECRET`, `KUBEADP_OIDC_CLIENT_SECRET`.

## Turning login off

Dashboard and API authentication is enabled by default (`server.auth.enabled: true` in the Helm chart). To turn login off completely:

```yaml
server:
  auth:
    enabled: false
```

When `server.auth.enabled` is `false` (or `server.auth.allowAnonymous` is `true`), the server skips token/OIDC verification and `SubjectAccessReview` checks, and every handler executes using the server ServiceAccount's own permissions. The dashboard hides the sign-in screen and the Sign out button, and displays a non-dismissible warning banner.

Editing A2A policies stays impossible when login is turned off: with `server.auth.enabled: false`, the create, update and delete operations on `A2APolicy` resources answer `403` with a message explaining that editing is disabled because the server runs without authentication (reads still work). A2A policies gate which agents may talk to which, so they must always be changed by a real authenticated identity.


> **WARNING:** Every client that can reach the server acts with the server ServiceAccount's full permissions. Only disable login when the dashboard is protected by your own access control, such as a VPN, Tailscale/WireGuard, or an authenticating reverse proxy (for example OAuth2 Proxy or Authelia forward-auth).

### ServiceAccount Token Automount

The operator creates a dedicated ServiceAccount `kubeadp-agent-<name>` for every Agent and runs the Agent's server pod with it. It sets `automountServiceAccountToken: false`, so the pod never receives a Kubernetes token unless a manifest itself mounts one via `podSpec`. Grant an Agent extra rights by binding a Role to `kubeadp-agent-<name>`.

The embedded OpenCode server is bound to loopback (`127.0.0.1`) inside the pod and is not directly reachable outside the authenticated worker API.

## Messaging in the Dashboard and CLI

The dashboard page **Messaging** (`/messaging`) is a policy console for traffic between agents, sessions and jobs:
- **Rules**: every rule of the `A2APolicy` resources as a table row with its effect, source and destination selectors, actions, condition, lifetime, origin and status. A fixed **Default** row shows the default deny at the end. Your own rules can be added, edited and deleted (`a2apolicies` RBAC); the rules the operator creates for teams and jobs are read-only and the rules of single jobs and sessions stay folded.
- **Principals**: the directory of the agents, sessions and running jobs that can send and receive, with their team, role, engine and state.
- **Audit Log**: who messaged whom, when and with what result, never the text. When the audit is disabled (the default), the page says **Audit Logging Disabled**.
- **Test Access**: a check that evaluates every policy action between two principals against the server and offers to create a rule from the denied actions.

The console question "Can A message B?" is answered by the server, not by the browser: `GET /api/v1/namespaces/{namespace}/a2a/can-message?from=<name>&to=<name>` evaluates the question with the same policy bundle and the same decision code that a real message goes through. Query parameters: `from`/`to` (names, required), `fromKind`/`toKind` (`agent`, `session` or `job`, default `agent`), `toNamespace` (default the request namespace, which is always the namespace of the sender) and `action` (one of the policy actions, default `send`). The response carries `allowed`, a `decision` (`allowed`, `denied_by_rule`, `denied_by_default`, `unknown_sender` or `unknown_receiver`), the compiled `rule` that decided (empty when no rule matched, which is the default refusal) and a console-facing `reason`. It requires `get` on `a2apolicies` (the same permission as reading the policies themselves). A suspended, deleting or finished run resolves as unknown, mirroring what the message path would refuse.

A2A messaging is **operator-routed**: the kubeadp server is the single authority. A run sends over a private per-run delivery socket to its own Agent; the host authenticates to the server with the agent's **own** credential (never the run's) and fills the sender from the socket owner, **ignoring any client-supplied sender** so a run can never send as another run. The server verifies the run belongs to the calling agent, applies the team's A2A policy, stamps the verified sender and records the audit row, then delivers to the receiving agent's worker API `POST /api/v1/a2a/deliver` with the receiving agent's credential. Receivers enqueue messages with the server-stamped sender. The sandbox never sees the agent's API token, the operator URL or any peer list.

The `kubeadp-cli a2a` subcommands expose the same views from the terminal:
```bash
kubeadp-cli a2a directory -n default
kubeadp-cli a2a policies list -n default
kubeadp-cli a2a policies get <name> -n default
kubeadp-cli a2a policies delete <name> -n default
kubeadp-cli a2a audit -n default --limit 100
```

## Project Scope for Sessions and Jobs

A session or job with `spec.access` may create Jobs and CronJobs in its own project only.

- **Right:** next to the declared access, the operator grants the ServiceAccount of the run (`kubeadp-session-<name>`, `kubeadp-job-<name>`) the verb `use` on `projects.kubeadp.io`, limited to `spec.project` of the run. It is removed together with the access.
- **Check:** the ValidatingAdmissionPolicy `<release>-project-scope` applies to these ServiceAccounts on `CREATE` of `jobs` and on `CREATE` and `UPDATE` of `cronjobs`. A project the caller may not use is refused with HTTP 403. An update that keeps the project passes.
- **Further projects:** bind a role with the verb `use` on those projects to the ServiceAccount, or list it in `spec.access`. A run with `cluster-admin` may use every project.
- **Other callers** are not affected.
