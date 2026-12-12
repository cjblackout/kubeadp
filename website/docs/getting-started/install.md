---
slug: /getting-started
sidebar_position: 1
title: Install kubeadp
sidebar_label: Install kubeadp
description: Install kubeadp on a Kubernetes cluster and run your first job
---

kubeadp runs agent harnesses — Antigravity, Claude Code and OpenCode — on Kubernetes. You install it with Helm, and the cluster then manages each harness as an **Agent**: an isolated, long-lived instance with its own workspace, credentials, projects, quota and sandbox. Jobs, sessions, teams and scheduling are all Kubernetes resources. This page walks you through installing kubeadp and running your first job.

:::caution Alpha project
kubeadp is in **early alpha** (v0.2.x). It is **not recommended for production use**. The API (`v1alpha1`) may introduce breaking changes between releases — backward compatibility is not guaranteed at this stage. We welcome contributions and feedback!
:::

> **Looking for local development?** To build from source and run on a local Kind cluster, see the [Local Development Environment](https://github.com/cjblackout/kubeadp/blob/main/CONTRIBUTING.md#local-development-environment) in the Contributing Guide.

## Prerequisites

- A Kubernetes cluster (1.28+)
- [kubectl](https://kubernetes.io/docs/tasks/tools/)
- [Helm](https://helm.sh/) 3.8+

## Install with Helm

Install the operator from the OCI registry:

```bash
kubectl create namespace kubeadp-system

helm install kubeadp oci://ghcr.io/cjblackout/helm-charts/kubeadp \
  --namespace kubeadp-system \
  --set server.enabled=true
```

The release installs the controller and the dashboard/REST server in `kubeadp-system`. Agents and Jobs live in your own namespaces. Release names other than `kubeadp` change the resource names below.

## Verify the deployment

```bash
# Controller and UI server
kubectl get pods -n kubeadp-system
```

Expected output:

```
NAME                                  READY   STATUS    RESTARTS   AGE
kubeadp-controller-xxxxxxxxx-xxxxx    1/1     Running   0          30s
kubeadp-server-xxxxxxxxx-xxxxx        1/1     Running   0          30s
```

Check that the CRDs are installed:

```bash
kubectl get crds | grep kubeadp
```

## Access the web UI

```bash
kubectl port-forward -n kubeadp-system svc/kubeadp-server 2746:2746
```

Open [http://localhost:2746](http://localhost:2746). The server authenticates every API call by default, so the UI shows a sign-in screen first. To turn login off entirely behind your own access control, set `server.auth.enabled=false` — see [Authentication](../reference/security/authentication.md#turning-login-off).

Sign in with a Kubernetes bearer token. For a quick start, create a ServiceAccount and bind it to a role. An administrator binding is only for trying things out; see [Authorization](../reference/security/authorization.md) for least-privilege roles and [Authentication](../reference/security/authentication.md) for login with an external OIDC provider.

```bash
kubectl create serviceaccount dashboard-admin -n kubeadp-system
kubectl create clusterrolebinding dashboard-admin \
  --clusterrole=cluster-admin --serviceaccount=kubeadp-system:dashboard-admin
kubectl create token dashboard-admin -n kubeadp-system
```

Paste the token into the sign-in screen. The UI provides:

- **Jobs** — List and filter Jobs across namespaces; each Job shows its worker job (id, state, engine, result), its action history, logs, diff, files and todo list, and the actions your permissions allow (retry, kill, message, commit, and more)
- **Job Create** — Submit new Jobs to Agents, or attach a Job to an existing worker job
- **CronJobs** — Scheduled Jobs and their execution history
- **Agents and AgentTemplates** — Configure Agents (worker or orchestrator), see the worker's live state, models, quota, capabilities, terminal and share link; orchestrator Agents also list their interactive sessions on the same page, each with a live terminal; the worker tab also drives the harness's own login flow (OAuth, device code or terminal, depending on the engine)
- **Registries and Config** — Asset catalogs and cluster-wide settings
- **Teams and ServiceAccounts** — Namespace team views, Team resources, and service account management

The dashboard has a light/dark theme: pick **system**, **light** or **dark** with the switch in the header; the choice is remembered and **system** follows your operating system preference.

## Command line

`kubeadp-cli` is the unified command-line client for the operator server. It speaks to the REST API and covers the cluster-plane read verbs, named connection contexts, and token configuration:

```bash
# Read resources (table output by default; -o json|yaml for structured output)
kubeadp-cli get agents [-n ns | -A]
kubeadp-cli get jobs --watch
kubeadp-cli describe agents my-agent            # YAML by default
kubeadp-cli list teams -n platform

# Connection contexts and authentication
kubeadp-cli config context add prod --server https://kubeadp.example.org --auth-method token
kubeadp-cli config context use prod
kubeadp-cli auth status
```

Global flags `--server` (env `KUBEADP_SERVER`) and `--token` (env `KUBEADP_TOKEN`) override the active context; `-n/--namespace` scopes a call. Contexts live in `~/.config/kubeadp/config.toml` (override with `KUBEADP_CLI_CONFIG`), each with a server URL, namespace, authentication method (`token`, `kubeconfig`, `oidc` or `none`) and an optional CA bundle. Run `kubeadp-cli --help` for the full command tree.

`kubeadp-cli` is the only kubeadp CLI: it covers the cluster plane (the commands above) and the worker plane, where its `job`, `worker` and `quota` verbs talk to a worker directly (start jobs, stream logs and diffs, inspect the worktree) and run inside agent sandboxes. Worker-plane calls need `--remote` (or `AGENT_RUN_REMOTE`) to name the worker.

## Run your first job

Create a namespace and a simple Agent. The Agent declares which harness engine it runs (`spec.engine` — `antigravity`, `claude-code` or `opencode`); the model and its credentials are configured on the Agent or passed per Job. See [Create your first Agent](first-agent.md) for model, credentials and the other fields.

```bash
kubectl create namespace test

kubectl apply -n test -f - <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: dev-agent
spec:
  profile: "A lightweight development agent"
  engine: antigravity
  workspaceDir: /workspace
EOF
```

Submit a Job:

```bash
kubectl apply -n test -f - <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: hello-world
spec:
  agentRef:
    name: dev-agent
  description: "Say hello and tell me what tools you have available"
EOF

# Watch the job (the JOB ID column is the worker job it is bound to)
kubectl get jobs -n test -w
```

## Upgrade

```bash
helm upgrade kubeadp oci://ghcr.io/cjblackout/helm-charts/kubeadp \
  --namespace kubeadp-system \
  --set server.enabled=true
```

See [Upgrading](../operations/upgrading.md) for upgrade and maintenance guides.

## Next steps

- [Create your first Agent](first-agent.md) — Configure your own Agent: engine, model selection, images, persistence, and more
- [Concepts overview](../concepts/overview.md) — How kubeadp models Agents, Jobs and sessions
- [Architecture](../concepts/architecture.md) — System design and API reference
- [Job control](../guides/job-control.md) — Manage and monitor Jobs
- [Security](../reference/security/index.md) — RBAC, credential management, and best practices
