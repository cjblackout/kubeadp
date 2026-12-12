<p align="center">
  <img src="docs/images/logo.png" alt="kubeadp Logo" width="500">
</p>

<p align="center">
  <em>Run agent harnesses — Antigravity, Claude Code, OpenCode — on Kubernetes</em>
</p>

<p align="center">
  <a href="https://opensource.org/licenses/MIT"><img src="https://img.shields.io/badge/License-MIT-blue.svg" alt="License"></a>
  <a href="https://goreportcard.com/report/github.com/cjblackout/kubeadp"><img src="https://goreportcard.com/badge/github.com/cjblackout/kubeadp" alt="Go Report Card"></a>
</p>

> **Note**: kubeadp turns an agent harness — Antigravity, Claude Code or OpenCode — into a managed, isolated Kubernetes workload. An **Agent** is a long-lived instance of a harness (Deployment + Service) with its own workspace, credentials, projects, skills, plugins, quota and sandbox; a **Job** is one unit of work it runs; **AgentSessions** are supervised interactive sessions on orchestrator Agents. Teams group Agents that trust each other, CronJobs schedule work, and the dashboard and `kubeadp-cli` drive it all — with one API and one operating model regardless of the harness. This is an independent project, not affiliated with any of the harness projects.

Kubeadp gives you, on top of a harness:

- **Managed lifecycle** — Agent as a persistence-backed Deployment; suspend, resume and standby (auto suspend/resume when idle).
- **One job API** — A Job runs the harness in a sandboxed git worktree; retry, kill, message, commit and more as declarative actions.
- **Supervised sessions** — AgentSessions with a terminal cockpit and remote control on orchestrator Agents.
- **Governance** — RBAC with TokenReview/SubjectAccessReview, optional OIDC login, credentials, sandboxing and audit handled by the platform.
- **Scheduling and packaging** — CronJobs, AgentTemplates, Registries, Projects and Teams; quota tracks provider limits per engine.
- **No external database** — State lives in etcd and pods; everything is Kubernetes-native.

<br>

<p align="center">
  <img src="docs/images/screenshot-shadow.png" alt="kubeadp UI" width="800">
</p>

---

### Installation

```bash
kubectl create namespace kubeadp-system

helm install kubeadp oci://ghcr.io/cjblackout/helm-charts/kubeadp \
  --namespace kubeadp-system \
  --set server.enabled=true
```

The chart installs the operator (controller) and the dashboard/REST server together in the release namespace; Agents and Jobs live in your own namespaces. The server authenticates callers with Kubernetes bearer tokens and, optionally, with an external OIDC provider (`server.auth.oidc.*`, see [Security](website/docs/reference/security/index.md)). The dashboard ships a light/dark theme (system, light or dark). Open the dashboard with `kubectl port-forward -n kubeadp-system svc/kubeadp-server 2746:2746` and sign in with a ServiceAccount token (`kubectl create token <sa> -n <ns>`).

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
  engine: claude-code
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
      env: ANTHROPIC_API_KEY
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

An **orchestrator** Agent (`spec.role: orchestrator`) supervises interactive sessions (`AgentSession`) instead of running jobs; sessions are managed on the orchestrator's **Agent page** in the dashboard and always run with that Agent's engine (there is no per-session engine override). See [Agent roles](website/docs/concepts/agent-roles.md).

Agents of a namespace that share a `spec.teamRef` trust each other and show up as a team in the dashboard; the orchestrator's sessions run jobs on team workers with the team's shared token, and a session can request read access to it (`spec.grants.team: true`). Every Agent also ships a browser **web terminal** (`spec.webTerminal`, on by default): pod exec through the server on worker Agents, ttyd on orchestrators. See [Teams](website/docs/concepts/teams.md), [Agent roles](website/docs/concepts/agent-roles.md) and [Agent reference](website/docs/reference/agent-spec.md).

#### Projects

A **Project** (`kubeadp.io/v1alpha1`, kind `Project`) groups shared configuration for the Agents of a namespace: display name, description, Git repositories, contexts, skills, plugins, credentials and ExternalSecrets. Every Agent belongs to at least one project (`spec.projects`, default: the project `default`, created automatically). Project configuration is prepended to each attached Agent's own.

Inside an Agent workspace, repositories live under a `projects/` subdirectory and the default project repository is `<workspaceDir>/projects/workspace` (created on first start; a legacy checkout at the old direct path is moved in and kept reachable through a symlink). A Job runs in `spec.project`, else in the repository named by the `kubeadp.io/project` annotation, else in the Agent's Git-context repo when exactly one exists, else in the default project — a Job on an Agent with several repositories never picks an arbitrary one, so name the project explicitly there. See [Projects](website/docs/concepts/projects.md).

#### Engine login and engine endpoints

Each engine signs in through its **own** flow, driven from the Agent page (OAuth for Antigravity, device code for OpenCode, a terminal flow for Claude Code); login state per engine is reported on the Agent status. Engine surfaces the running engine does not support answer `501` — there is no fallback to another engine's flow.

#### Quota and job sandbox

Beyond `maxConcurrentJobs`, an Agent can enforce a **provider quota** (per-model spending windows with `Off`/`Audit`/`Warn`/`Strict` enforcement and a start-rate sliding window `quota.maxJobStarts`/`windowSeconds`); usage is recorded when a job or session run ends and mirrored into the Agent status. Jobs run in a sandbox with their own private `/tmp` and `HOME`; `worker.sandbox.roPaths` and `worker.sandbox.envAllow` make extra files and environment variables visible, and the Agent reports the result as the `MountsVisible` condition (plus `InstructionsLoaded` for the global-instructions state). See [Agent reference](website/docs/reference/agent-spec.md) and [Quota & concurrency](website/docs/reference/quota-and-concurrency.md).

#### Hindsight memory and logs

Job and session runs can recall from and retain to a Hindsight memory bank. The bank is resolved once per run — explicit on the run, else the Project's bank, else the Agent's first project, else the worker default — and the resolved value is reported as `status.hindsightBank` on Project, Agent, Job and AgentSession. The Agent also exposes its worker's log stream by plane (`GET /api/v1/namespaces/{ns}/agents/{name}/worker/logs?plane=control|data`): `control` for typed status and lifecycle entries, `data` for engine output.

#### Stalled jobs

An agent job can stall: its process is alive but makes no progress. By default the
operator detects this (no activity for `stallPolicy.threshold`, default 20m, and no
live child process), waits a backoff, then stops the run and retries the same worker
job with a short follow-up prompt, keeping its worktree and conversation. After
`stallPolicy.maxRetries` stalls (default 2), the job is failed with reason
`JobStalled`. Configure per-job (`spec.stallPolicy`), per agent/template
(`worker.stallPolicy`) or cluster-wide (`kubeadpConfig.workerDefaults.stallPolicy`);
set `stallPolicy.enabled: false` to only warn as before. Progress in `status.stall`
(attempt, next action) survives controller restarts.

A queued retry waits without limit while the Agent is only busy (it stays visible in
status and remains cancellable); only a retry held because the Agent is suspended
times out (30m). An orchestrator that must keep pre-scheme session ids in an old
workspace sets `orchestrator.supervisor.legacySessionPrefix` (unset by default).

```bash
# Open a shell in the agent's server pod from your terminal
kubeadp-cli agent attach default -n kubeadp-system
```

### Documentation

For full documentation, including getting started, architecture, features, security, and more, [**head over to our docs**](website/docs/getting-started/install.md). A generic deployment walkthrough is in [docs/deployment.md](docs/deployment.md).

### CLI

```bash
# Download a release asset (see the GitHub releases page) and install it on PATH
curl -fsSLO "https://github.com/cjblackout/kubeadp/releases/download/NEW_VERSION/kubeadp-cli-linux-amd64"
curl -fsSLO "https://github.com/cjblackout/kubeadp/releases/download/NEW_VERSION/SHA256SUMS"
grep "kubeadp-cli-linux-amd64" SHA256SUMS | sha256sum -c -
chmod +x kubeadp-cli-linux-amd64 && sudo mv kubeadp-cli-linux-amd64 /usr/local/bin/kubeadp-cli

kubeadp-cli get agents                               # List agents
kubeadp-cli get jobs                                 # List jobs
kubeadp-cli job logs my-job                          # Follow a job's log
kubeadp-cli cronjob trigger nightly                  # Run a CronJob now
kubeadp-cli agent attach my-agent -n kubeadp-system  # Open a shell in the agent's server pod
```

`-n` defaults to the namespace of your active kubeconfig context (then `default`). `kubeadp-cli get` also lists `templates`, `sessions` and `registries`; `kubeadp-cli agent suspend` refuses while the Agent has active Jobs.

### Community

- **Discussions**: [GitHub Discussions](https://github.com/cjblackout/kubeadp/discussions)
- **Issues**: [GitHub Issues](https://github.com/cjblackout/kubeadp/issues)

### Contributing

We welcome contributions! See [CONTRIBUTING.md](CONTRIBUTING.md) for guidelines.

### License

MIT License — see [LICENSE](LICENSE) for details.

---

Made with love by the kubeadp community
