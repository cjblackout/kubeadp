<p align="center">
  <img src="docs/images/logo.png" alt="kubeadp Logo" width="500">
</p>

<p align="center">
  <em>Kubernetes-native Agent Platform for Teams and Enterprise</em>
</p>

<p align="center">
  <a href="https://opensource.org/licenses/MIT"><img src="https://img.shields.io/badge/License-MIT-blue.svg" alt="License"></a>
  <a href="https://goreportcard.com/report/github.com/cjblackout/kubeadp"><img src="https://goreportcard.com/badge/github.com/cjblackout/kubeadp" alt="Go Report Card"></a>
</p>

kubeadp runs AI coding agents as Kubernetes workloads. Agents, jobs, sessions and access rules are custom resources; a controller, a dashboard and a CLI manage them.

- **Agent**: a long-running worker or orchestrator with its own workspace, engine and identity
- **Job**: one unit of work on an Agent, in its own Git worktree
- **Session**: a supervised interactive conversation on an orchestrator
- **State**: Kubernetes objects and volumes only, no external database

<p align="center">
  <img src="docs/images/screenshot-shadow.png" alt="kubeadp dashboard: list of agents" width="800">
</p>

## Features

- **Delegate coding work to agents in your cluster.** Describe the work; an agent does it in its own Git worktree and returns a diff to review.
- **Choose the engine per agent.** Run OpenCode, Claude Code and Antigravity side by side, with the same jobs, API and dashboard.
- **Work live with an agent.** Open a session in the browser terminal, or attach to it from the command line.
- **Build teams of agents.** Orchestrators hand work to workers, and agents message each other within the rules you set.
- **Share project setup.** Define repositories, context, skills and credentials once, and use them in every agent of a project.
- **Automate recurring work.** Run jobs on a schedule; stalled runs are detected and retried.
- **Keep state across restarts.** Conversations and worktrees live on persistent volumes, and idle agents can suspend until the next job arrives.
- **Control access and usage.** Jobs run sandboxed, each agent has its own identity, and quotas limit what it can consume.
- **Manage everything as Kubernetes objects.** Use `kubectl`, Helm or GitOps, the dashboard, the REST API or the CLI.

## Installation

Requirements: Kubernetes 1.25+, Helm 3.8+.

```bash
helm install kubeadp oci://ghcr.io/cjblackout/helm-charts/kubeadp \
  --namespace kubeadp-system --create-namespace \
  --set server.enabled=true
```

Open the dashboard at http://localhost:2746 and sign in with a ServiceAccount token:

```bash
kubectl port-forward -n kubeadp-system svc/kubeadp-server 2746:2746
kubectl create token <serviceaccount> -n <namespace>
```

- OIDC login: [Security](website/docs/security.md)
- Existing installation: [Upgrading](website/docs/operations/upgrading.md). Helm does not update CRDs.

## Quick Start

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Team
metadata: {name: platform, namespace: default}
spec: {}
---
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata: {name: web-app, namespace: default}
spec:
  repos:
    - name: web-app
      git: {repository: https://github.com/example/web-app.git}
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata: {name: backend, namespace: default}
spec:
  engine: opencode
  teamRef: {name: platform}
  projects: [{name: web-app}]
  workspaceDir: /workspace
  persistence:
    sessions: {size: 5Gi}
    workspace: {size: 20Gi}
  credentials:
    - name: api-key
      secretRef: {name: ai-credentials, key: api-key}
      env: OPENCODE_API_KEY
---
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata: {name: update-dependencies, namespace: default}
spec:
  agentRef: {name: backend}
  project: web-app
  description: Update all dependencies, run the tests and fix failures.
```

```bash
kubectl get jobs.kubeadp.io                 # State and worker job id
kubeadp-cli job logs update-dependencies    # Print the log
```

## CLI

Download `kubeadp-cli` for linux/amd64 or linux/arm64 from the [releases](https://github.com/cjblackout/kubeadp/releases):

```bash
sha256sum -c --ignore-missing SHA256SUMS
sudo install kubeadp-cli-linux-amd64 /usr/local/bin/kubeadp-cli
```

| Command | Purpose |
|---|---|
| `kubeadp-cli get agents` | List agents; also `jobs`, `sessions`, `templates`, `registries` |
| `kubeadp-cli job logs <job>` | Print a job log |
| `kubeadp-cli cronjob trigger <name>` | Run a scheduled job now |
| `kubeadp-cli agent attach <agent>` | Open a shell in the agent pod |

## Documentation

- [Getting started](website/docs/getting-started.md)
- [Architecture](website/docs/architecture.md)
- [Features](website/docs/features.md)
- [Security](website/docs/security.md)
- [Deployment](docs/deployment.md)
- [Contributing](CONTRIBUTING.md)
- [Issues](https://github.com/cjblackout/kubeadp/issues) and [discussions](https://github.com/cjblackout/kubeadp/discussions)

## License

[MIT](License). Independent project, not affiliated with the OpenCode team.
