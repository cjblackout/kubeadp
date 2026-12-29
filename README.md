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

<p align="center">
  <img src="docs/images/overview.png" alt="kubeadp dashboard" width="900">
</p>

kubeadp runs AI coding agents as Kubernetes workloads. Each agent is a long-running service with its own workspace, engine and identity; it works on jobs or holds interactive sessions. Teams manage agents, jobs and access rules as custom resources, with no external database.

## Features

- **Jobs**: Describe the work; an agent does it in its own Git worktree and returns a diff to review.
- **Engines**: Run OpenCode, Claude Code and Antigravity side by side, with the same jobs, API and dashboard.
- **Sessions**: Work live with an agent in the browser terminal or from the command line.
- **Teams**: Group agents under one name with a declared A2A policy; runs start jobs on other agents and message each other within the rules you set.
- **Projects**: Define repositories, context, skills and credentials once, and share them across agents.
- **Scheduling**: Run recurring jobs on a cron schedule; stalled runs are detected and retried.
- **Persistence**: Conversations and worktrees survive restarts, and idle agents suspend until the next job arrives.
- **Security**: Jobs run sandboxed, and each agent has its own identity and access rights.
- **Quotas**: Limit how many jobs start and how much of a provider's quota they use.
- **Management**: Use `kubectl`, Helm, GitOps, the dashboard, the REST API or the CLI.

## Installation

Requirements: Kubernetes 1.28+, Helm 3.8+.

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

- OIDC login: [Sign-in](website/docs/operator-guide/sign-in.md)
- Existing installation: [Upgrading](website/docs/operator-guide/upgrade.md). Helm does not update CRDs.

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
  model: opencode/big-pickle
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
| `kubeadp-cli get agents` | List agents; also `jobs`, `sessions`, `templates`, `teams` |
| `kubeadp-cli job logs <job>` | Print a job log |
| `kubeadp-cli cronjob trigger <name>` | Run a cron job now |
| `kubeadp-cli agent attach <agent>` | Open a shell in the agent pod |

## Documentation

Website: https://cjblackout.github.io/kubeadp/

- [Quick start](website/docs/quick-start.md)
- [User guide](website/docs/user-guide/dashboard.md): jobs, sessions, cron jobs, command line
- [Operator guide](website/docs/operator-guide/plan.md): install, secure, configure, monitor, upgrade
- [Reference](website/docs/reference/resources/agent.md): resources, Helm values, REST API, conditions
- [How it works](website/docs/concepts/architecture.md)
- [Contributing](CONTRIBUTING.md)
- [Issues](https://github.com/cjblackout/kubeadp/issues) and [discussions](https://github.com/cjblackout/kubeadp/discussions)

## License

[MIT](License). Independent project, not affiliated with the OpenCode team.
