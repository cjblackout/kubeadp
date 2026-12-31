---
sidebar_position: 1
title: Getting Started
description: Install kubeadp and run your first AI job
---

# Getting Started

:::caution Alpha Project
kubeadp is in **early alpha** (v0.2.x). It is **not recommended for production use**. The API (`v1alpha1`) may introduce breaking changes between releases — backward compatibility is not guaranteed at this stage. We welcome contributions and feedback!
:::

This guide covers installing kubeadp on a Kubernetes cluster and running your first AI job. The default setup uses the free `opencode/big-pickle` model — **no API key required**.

> **Looking for local development setup?** If you want to build from source and run on a local Kind cluster, see the [Contributing Guide](https://github.com/cjblackout/kubeadp/blob/main/CONTRIBUTING.md#local-development-environment).

## Prerequisites

- A Kubernetes cluster (1.28+)
- [kubectl](https://kubernetes.io/docs/tasks/tools/)
- [Helm](https://helm.sh/) 3.8+

## Installation

### Install from OCI Registry

```bash
kubectl create namespace kubeadp-system

helm install kubeadp oci://ghcr.io/cjblackout/helm-charts/kubeadp \
  --namespace kubeadp-system \
  --set server.enabled=true
```

The release installs the controller and the dashboard/REST server in `kubeadp-system`. Agents and Jobs live in your own namespaces. Release names other than `kubeadp` change the resource names below.

### Verify Deployment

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

Check CRDs are installed:

```bash
kubectl get crds | grep kubeadp
```

## Access the Web UI

```bash
kubectl port-forward -n kubeadp-system svc/kubeadp-server 2746:2746
```

Open [http://localhost:2746](http://localhost:2746). The server authenticates every API call by default, so the UI shows a sign-in screen first (to turn login off completely behind your own access control, set `server.auth.enabled=false` — see [Turning login off](security.md#turning-login-off)). Sign in with a Kubernetes bearer token. For a quick start create a ServiceAccount and bind it to a role (an administrator binding is only for trying things out; see [Security](security.md) for least-privilege roles, and for login with an external OIDC provider such as Keycloak or Authelia):

```bash
kubectl create serviceaccount dashboard-admin -n kubeadp-system
kubectl create clusterrolebinding dashboard-admin \
  --clusterrole=cluster-admin --serviceaccount=kubeadp-system:dashboard-admin
kubectl create token dashboard-admin -n kubeadp-system
```

Paste the token into the sign-in screen. The UI provides:
- **Jobs** — List and filter Jobs across namespaces; each Job shows its worker job (id, state, engine, result), its action history, logs, diff, files and todo list, and the actions your permissions allow (retry, kill, message, commit, ...)
- **Job Create** — Submit new Jobs to Agents, or attach a Job to an existing worker job
- **Cron Jobs** — Jobs on a schedule and their execution history
- **Agents and AgentTemplates** — Configure Agents (`spec.hosts`: `jobs`, `sessions`, or both), see live state, models, quota, and login flow; Agents hosting sessions also list their interactive sessions on the same page, each with a live terminal
- **Config** — Cluster-wide settings
- **Teams and ServiceAccounts** — Namespace team views computed from the team's members, Team resources, and service account management

The dashboard follows a light/dark theme: pick **system**, **light** or **dark** with the switch in the header; the choice is remembered and **system** follows your operating system preference.

## Command Line

`kubeadp-cli` is the unified command-line client for the operator server. It speaks to the REST API and covers the cluster-plane read verbs, named connection contexts, and token configuration:

```bash
# Read resources (table output by default; -o json|yaml for structured output)
kubeadp-cli get agents [-n ns | -A]
kubeadp-cli get jobs --watch
kubeadp-cli describe agents my-agent            # YAML by default
kubeadp-cli list teams -n platform

# Connection contexts and authentication
kubeadp-cli config context add prod --server https://kubeadp.example.internal --auth-method token
kubeadp-cli config context use prod
kubeadp-cli auth status
```

Global flags `--server` (env `KUBEADP_SERVER`) and `--token` (env `KUBEADP_TOKEN`) override the active context; `-n/--namespace` scopes a call. Contexts live in `~/.config/kubeadp/config.toml` (override with `KUBEADP_CLI_CONFIG`), each with a server URL, namespace, authentication method (`token`, `kubeconfig`, `oidc` or `none`) and an optional CA bundle. Run `kubeadp-cli --help` for the full command tree.

`kubeadp-cli` is the only kubeadp CLI: it covers the cluster plane (the commands above) and the worker plane, where its `job`, `worker` and `quota` verbs talk to a worker directly (start jobs, stream logs and diffs, inspect the worktree) and run inside agent sandboxes. Worker-plane calls need `--remote` (or `AGENT_RUN_REMOTE`) to name the worker.

## Try It Out

### Create a Team, a Project and an Agent

Create a namespace, a Team, a Project and a simple Agent. The Team and the Project must exist before the Agent. By default, Agents use the free `opencode/big-pickle` model — no API key required. You can change the model via the Agent's `config` field (see [Setting Up an Agent](setting-up-agent.md)).

```bash
kubectl create namespace test

kubectl apply -n test -f - <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Team
metadata:
  name: platform
spec:
  displayName: Platform
---
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: web-app
spec:
  displayName: Web App
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: dev-agent
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  profile: "A lightweight development agent"
  workspaceDir: /workspace
EOF
```

### Submit a Job

```bash
kubectl apply -n test -f - <<EOF
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: hello-world
spec:
  agentRef:
    name: dev-agent
  project: web-app
  model: opencode/big-pickle
  description: "Say hello and tell me what tools you have available"
EOF

# Watch the job (the JOB ID column is the worker job it is bound to)
kubectl get jobs.kubeadp.io -n test -w
```

### Using a Paid Model

The default setup uses the free `opencode/big-pickle` model. To switch to a paid model (Anthropic, Google, etc.), create a Secret with your API key and reference it in the Agent's `credentials` field. See [Security](security.md) for details.

## Upgrade

```bash
helm upgrade kubeadp oci://ghcr.io/cjblackout/helm-charts/kubeadp \
  --namespace kubeadp-system \
  --set server.enabled=true
```

See [Operations](operations/upgrading.md) for upgrade and maintenance guides.

## Next Steps

- [Setting Up an Agent](setting-up-agent.md) — Configure your own Agent: model selection, images, persistence, and more
- [Features](features/index.md) — Learn about Live Agents (human-in-the-loop) and automated workflows
- [Security](security.md) — RBAC, credential management, and best practices
- [Architecture](architecture.md) — System design and API reference
