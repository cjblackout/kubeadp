# Live Agents

Every Agent in kubeadp is a persistent, running service on Kubernetes — available for interactive use anytime.

## Why Live Agents?

- **Zero cold start**: The agent is always running. No waiting for container startup when you need help.
- **Shared context**: Pre-load codebases, documentation, and organizational standards. All jobs share the same context.
- **Interactive access**: Connect via web terminal or CLI for real-time pair programming.
- **Session persistence**: Conversation history survives pod restarts (crashes, node drains, upgrades).
- **Team-shared agents**: One agent serves your entire team — consistent configuration, centralized credential management.

## Use Cases

| Use Case | Description |
|----------|-------------|
| **Team coding assistant** | A shared agent pre-loaded with your monorepo and coding standards. Team members attach via CLI to get interactive help. |
| **Slack/ChatOps bot** | An always-on agent that responds to Slack messages, creating PRs and fixing issues on demand. |
| **Code review agent** | A persistent agent that reviews PRs as they come in, leveraging shared context about your codebase. |
| **On-call assistant** | An agent with production runbooks and monitoring dashboards pre-loaded, ready to help debug incidents. |

## Setup

Creating an Agent automatically creates a persistent Deployment + Service:

```yaml
apiVersion: kubeopencode.io/v1alpha1
kind: Agent
metadata:
  name: team-agent
spec:
  profile: "Team development agent"
  executorImage: ghcr.io/kubeopencode/kubeopencode-agent-devbox:latest
  workspaceDir: /workspace
  serviceAccountName: kubeopencode-agent
  port: 4096                      # OpenCode server port (default: 4096)
  persistence:
    sessions:
      size: "2Gi"                 # Persist conversation history
  contexts:
    - name: codebase
      type: Git
      git:
        repository: https://github.com/your-org/your-repo.git
        ref: main
      mountPath: code
  credentials:
    - name: api-key
      secretRef:
        name: ai-credentials
        key: api-key
      env: OPENCODE_API_KEY
```

The controller automatically creates:
- A **Deployment** running `kubeadp-agent worker` (a persistent server that starts the engine harness, `opencode serve` for the opencode engine, and runs the Agent's jobs)
- A **Service** for in-cluster access to the worker API (e.g., `http://team-agent.kubeopencode-system.svc.cluster.local:4096`)

## Interacting with Live Agents

**CLI attach** (opens an interactive shell in the agent's server pod via a kube-apiserver exec — no Ingress or port-forward needed):

```bash
kubeoc agent attach team-agent -n kubeopencode-system
```

**Web Terminal**: Access the agent's OpenCode TUI directly from the kubeadp dashboard at `http://localhost:2746`.

**Programmatic Jobs**: Submit Jobs referencing the Agent — a `job-submit` pod starts a job on the persistent worker, and the Job stays bound to it (`status.jobId`):

```bash
kubectl apply -f job.yaml
```

## Agent vs Template Jobs

| Aspect | `agentRef` (Agent) | `templateRef` (AgentTemplate) |
|--------|-------------------|-------------------------------|
| Lifecycle | Persistent Deployment + lightweight Pod per Job | Ephemeral Pod per Job |
| Command | `opencode run --attach <url> "job"` | `opencode run "job"` |
| Cold start | No (server already running) | Yes (container startup) |
| Context sharing | Shared across Jobs via server | Isolated per Job |
| Interaction | Web Terminal, CLI attach, API | Logs only |
| Best for | Interactive coding, team agents | Batch operations, CI/CD, one-off jobs |
| Concurrency/Quota | Enforced by Agent | Not enforced |

## Agent Status

Monitor your live agent's health:

```bash
kubectl get agent team-agent -o wide
# NAME         PROFILE                  STATUS
# team-agent   Team development agent   Ready
```

The Agent status includes deployment details:
```yaml
status:
  deploymentName: team-agent-server
  serviceName: team-agent
  url: http://team-agent.kubeopencode-system.svc.cluster.local:4096
  ready: true
  conditions:
    - type: ServerReady
      status: "True"
    - type: ServerHealthy
      status: "True"
```

See [Getting Started](../getting-started.md) for a complete walkthrough.
