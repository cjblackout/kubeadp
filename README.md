<p align="center">
  <img src="docs/images/logo.png" alt="kubeadp Logo" width="500">
</p>

<p align="center">
  <em>Kubernetes-native Agent Platform for Teams and Enterprise</em>
</p>

<p align="center">
  <a href="https://opensource.org/licenses/MIT"><img src="https://img.shields.io/badge/License-MIT-blue.svg" alt="License"></a>
  <a href="https://goreportcard.com/report/github.com/kubeopencode/kubeopencode"><img src="https://goreportcard.com/badge/github.com/kubeopencode/kubeopencode" alt="Go Report Card"></a>
</p>

> **Note**: kubeadp builds on the excellent [OpenCode](https://opencode.ai) AI agent. OpenCode is great for individual developers — kubeadp makes it work for **teams and enterprises** by adding governance, shared agent configurations, scale, and enterprise infrastructure integration. This is an independent project, not affiliated with the OpenCode team.

<br>

<p align="center">
  <img src="docs/images/screenshot-shadow.png" alt="kubeadp UI" width="800">
</p>

<br>

<p align="center">
  <a href="https://youtu.be/H_m8PMFQppc"><img src="https://img.shields.io/badge/▶_Watch_Demo-red?style=for-the-badge&logo=youtube&logoColor=white" alt="Watch Demo"></a>
</p>

---

### Installation

```bash
kubectl create namespace kubeopencode-system

helm install kubeadp oci://ghcr.io/cjblackout/helm-charts/kubeadp \
  --namespace kubeopencode-system \
  --set server.enabled=true
```

The chart installs the operator (controller) and the dashboard/REST server together in the release namespace; Agents and Jobs live in your own namespaces. The server authenticates callers with Kubernetes bearer tokens and, optionally, with an external OIDC provider (`server.auth.oidc.*`, see [Security](website/docs/security.md)). Open the dashboard with `kubectl port-forward -n kubeopencode-system svc/kubeadp-server 2746:2746` and sign in with a ServiceAccount token (`kubectl create token <sa> -n <ns>`).

> **Upgrading from Task/CronTask:** `Task` became `Job` and `CronTask` became `CronJob`; see [Upgrading](website/docs/operations/upgrading.md) before replacing the CRDs, because removing the old CRDs deletes their resources.

### Quick Example

```yaml
apiVersion: kubeopencode.io/v1alpha1
kind: Agent
metadata:
  name: default
  namespace: kubeopencode-system
spec:
  profile: "General-purpose development agent"
  workspaceDir: /workspace
  serviceAccountName: kubeopencode-agent
  persistence:            # keep worker jobs (sessions) and worktrees (workspace) across restarts
    sessions: {size: 5Gi}
    workspace: {size: 20Gi}
  credentials:
    - name: api-key
      secretRef:
        name: ai-credentials
        key: api-key
      env: OPENCODE_API_KEY
---
apiVersion: kubeopencode.io/v1alpha1
kind: Job
metadata:
  name: my-job
  namespace: kubeopencode-system
spec:
  agentRef:
    name: default
  description: |
    Update dependencies to latest versions.
    Run tests and create PR.
```

A **Job** is one job on the Agent's `kubeadp-agent` worker: `kubectl get jobs` shows its worker job id and state, and further control is declarative. For example, ask the running job a question and later retry it:

```yaml
spec:
  actionRequests:
    - {id: a1, type: message, prompt: "focus on the unit tests first"}
    - {id: a2, type: retry, prompt: "continue and fix the lint errors"}
```

An **orchestrator** Agent (`spec.role: orchestrator`) supervises interactive sessions (`AgentSession`) instead of running jobs; see [Agent roles](website/docs/features/agent-roles.md).

```bash
# Open a shell in the agent's server pod from your terminal
kubeoc agent attach default -n kubeopencode-system
```

### Documentation

For full documentation, including getting started, architecture, features, security, and more, [**head over to our docs**](website/docs/getting-started.md). A generic deployment walkthrough is in [docs/deployment.md](docs/deployment.md).

### CLI

```bash
git clone https://github.com/cjblackout/kubeopencode.git && cd kubeopencode && go install ./cmd/kubeoc

kubeoc get agents                                    # List agents
kubeoc get jobs                                      # List jobs
kubeoc job logs my-job                               # Follow a job's log
kubeoc cronjob trigger nightly                       # Run a CronJob now
kubeoc agent attach my-agent -n kubeopencode-system  # Open a shell in the agent's server pod
```

`-n` defaults to the namespace of your active kubeconfig context (then `default`). `kubeoc get` also lists `agenttemplates`, `agentsessions` and `registries`; `kubeoc job logs -c <container>` picks a container; `kubeoc agent suspend` refuses while the Agent has active Jobs unless `--force` is given.

### Community

- **Discussions**: [GitHub Discussions](https://github.com/kubeopencode/kubeopencode/discussions)
- **Issues**: [GitHub Issues](https://github.com/kubeopencode/kubeopencode/issues)

### Contributing

We welcome contributions! See [CONTRIBUTING.md](CONTRIBUTING.md) for guidelines.

### License

MIT License — see [LICENSE](LICENSE) for details.

---

Made with love by the kubeadp community
