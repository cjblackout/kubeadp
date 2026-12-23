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
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: team-agent
spec:
  profile: "Team development agent"
  kubeadpImage: ghcr.io/cjblackout/kubeadp-agent:latest
  workspaceDir: /workspace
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
- A **Service** for in-cluster access to the worker API (e.g., `http://team-agent.kubeadp-system.svc.cluster.local:4096`)

## Interacting with Live Agents

**CLI attach** (opens an interactive shell in the agent's server pod via a kube-apiserver exec — no Ingress or port-forward needed):

```bash
kubeadp-cli agent attach team-agent -n kubeadp-system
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
  url: http://team-agent.kubeadp-system.svc.cluster.local:4096
  ready: true
  conditions:
    - type: ServerReady
      status: "True"
    - type: ServerHealthy
      status: "True"
    - type: InstructionsLoaded
      status: "True"
      reason: Loaded
      message: Worker loaded global instructions from /etc/kubeadp-agent/instructions/global.md (412 bytes)
    - type: MountsVisible
      status: "True"
      reason: Visible
      message: All mounted files and environment variables are visible to jobs
```

### Global instructions condition (`InstructionsLoaded`)

The controller asks the worker's `/api/v1/info` endpoint how the global
instructions file resolves (see [Global Instructions for Worker
Jobs](agent-configuration.md)). It never reads the file contents — only the
state. The condition mirrors that state:

| Condition state | `status` / `reason` | Explanation |
|---|---|---|
| File loaded | `True` / `Loaded` | The worker read the global instructions file; the message names the path and size in bytes. |
| Not configured | `False` / `NotConfigured` | No global instructions file is mounted and `KUBEADP_INSTRUCTIONS_FILE` is unset; jobs run without a global instructions block. Informational only — no event is emitted. |
| Configured but unreadable | `False` / `Missing` | The instructions file is configured but the worker could not read it (file absent, not a regular file, or unreadable). Emits a `Warning` event `InstructionsMissing`; this is why jobs log `instructions: global file ... not present; continuing without it`. |

### Mount visibility condition (`MountsVisible`)

Jobs run inside a sandbox with their own `HOME` and a private `/tmp`, so a file
mounted into the worker pod is only visible to jobs if the mount is *also* made
visible through `worker.sandbox.roPaths` / `worker.sandbox.envAllow` — see
[Job Sandbox Visibility (roPaths and envAllow)](agent-configuration.md). The
controller inspects the Agent's (and its template's) `podSpec.extraVolumeMounts`,
`extraEnv`, and credentials, and reports:

| Condition state | `status` / `reason` | Explanation |
|---|---|---|
| Everything visible | `True` / `Visible` | All mounted files and environment variables are reachable from jobs. |
| Something hidden | `False` / `Invisible` | Some mounted file or environment variable is invisible to jobs (e.g. mounted under `/tmp`, which jobs replace with a private tmpfs, without a matching `roPaths` entry). The message names each offending mount / env var and the fix. Emits a `Warning` event `MountsInvisible`. |

The dashboard Agent page renders these conditions in plain words.

### All Agent conditions at a glance

| Condition | Meaning |
|---|---|
| `ServerReady` / `ServerHealthy` | The server Deployment is rolled out and its API answers. |
| `Suspended` | The Agent is suspended (`spec.suspend` or standby). |
| `UpdatePending` | An update of the pod waits for running jobs. See [Persistence](persistence.md#updates-wait-for-running-jobs) |
| `StandbyConfigWarning` | A standby configuration problem (agent still runs, but the lifecycle is misconfigured). |
| `WorkerReachable` | Whether the controller can reach the worker API inside the Agent pod. Owned by the worker sync loop (`WorkerReachable=True` / `WorkerUnreachable=False`). It is the single reachability source for the Job and AgentSession controllers: they defer to it instead of probing the worker themselves, so their per-object state is driven by this condition.
| `WorkerSyncStale` | The worker status the controller mirrors is stale (the worker stopped reporting). |
| `InstructionsLoaded` | Global instructions state (`Loaded`, `NotConfigured`, `Missing`). |
| `SandboxReady` | Whether the sandbox of jobs and sessions can start in the pod. While it is `False`, new jobs stay `Queued` with reason `AgentSandboxNotReady`. See [gVisor and seccomp](../security.md#gvisor-and-seccomp). |
| `MountsVisible` | Whether every mount and allow-listed environment variable is visible to jobs (`Visible`, `Invisible`). |
| `TeamValid` | Peer-group/team membership checks pass (orchestrator peers). |
| `AdoptionCapped` | An orchestrator stopped adopting peer jobs because `adoption.maxActiveJobs` is reached. |
| `QuotaOK` | Provider quota state is healthy (flips when quota is exhausted or the provider cannot be reached). |

See [Concurrency & Quota](concurrency-quota.md) for the quota conditions on Jobs (`QuotaWarning`, `QuotaDenied`) and [Job Actions](job-actions.md) for the job lifecycle conditions (`ActionQueued`, `JobStalled`).

See [Getting Started](../getting-started.md) for a complete walkthrough.
