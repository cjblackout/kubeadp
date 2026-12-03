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
kubectl create namespace kubeadp-system

helm install kubeadp oci://ghcr.io/cjblackout/helm-charts/kubeadp \
  --namespace kubeadp-system \
  --set server.enabled=true
```

The chart installs the operator (controller) and the dashboard/REST server together in the release namespace; Agents and Jobs live in your own namespaces. The server authenticates callers with Kubernetes bearer tokens and, optionally, with an external OIDC provider (`server.auth.oidc.*`, see [Security](website/docs/security.md)). Open the dashboard with `kubectl port-forward -n kubeadp-system svc/kubeadp-server 2746:2746` and sign in with a ServiceAccount token (`kubectl create token <sa> -n <ns>`).

> **Upgrading from Task/CronTask:** `Task` became `Job` and `CronTask` became `CronJob`; see [Upgrading](website/docs/operations/upgrading.md) before replacing the CRDs, because removing the old CRDs deletes their resources.

### Quick Example

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: default
  namespace: kubeadp-system
spec:
  profile: "General-purpose development agent"
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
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
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: my-job
  namespace: kubeadp-system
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

#### Stalled jobs

An agent job can stall: its process is alive but makes no progress. By default the
operator detects this (no activity for `stallPolicy.threshold`, default 20m, and no
live child process), waits a backoff, then stops the run and retries the same worker
job with a short follow-up prompt, keeping its worktree and conversation. After
`stallPolicy.maxRetries` stalls (default 2), the job is failed with reason
`JobStalled`. Configure per-job (`spec.stallPolicy`), per agent/template
(`worker.stallPolicy`) or cluster-wide (`kubeadpConfig.workerDefaults.stallPolicy`);
set `stallPolicy.enabled: false` to only warn as before. Progress in `status.stall`
(attempt, next action) survives controller restarts. See
[docs/adr/0047-stalled-job-retry-backoff-abort.md](docs/adr/0047-stalled-job-retry-backoff-abort.md).

A queued retry waits without limit while the Agent is only busy (it stays visible in
status and remains cancellable); only a retry held because the Agent is suspended
times out (30m).

```bash
# Open a shell in the agent's server pod from your terminal
kubeoc agent attach default -n kubeadp-system
```

### Documentation

For full documentation, including getting started, architecture, features, security, and more, [**head over to our docs**](website/docs/getting-started.md). A generic deployment walkthrough is in [docs/deployment.md](docs/deployment.md).

### CLI

```bash
git clone https://github.com/cjblackout/kubeadp.git && cd kubeadp && go install ./cmd/kubeoc

kubeoc get agents                                    # List agents
kubeoc get jobs                                      # List jobs
kubeoc job logs my-job                               # Follow a job's log
kubeoc cronjob trigger nightly                       # Run a CronJob now
kubeoc agent attach my-agent -n kubeadp-system  # Open a shell in the agent's server pod
```

`-n` defaults to the namespace of your active kubeconfig context (then `default`). `kubeoc get` also lists `agenttemplates`, `agentsessions` and `registries`; `kubeoc job logs -c <container>` picks a container; `kubeoc agent suspend` refuses while the Agent has active Jobs unless `--force` is given.

### Community

- **Discussions**: [GitHub Discussions](https://github.com/cjblackout/kubeadp/discussions)
- **Issues**: [GitHub Issues](https://github.com/cjblackout/kubeadp/issues)

### Contributing

We welcome contributions! See [CONTRIBUTING.md](CONTRIBUTING.md) for guidelines.

### License

MIT License — see [LICENSE](LICENSE) for details.

---

Made with love by the kubeadp community
