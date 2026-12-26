# Multi-AI Support

Use different Agents with different kubeadpImages for various use cases:

```yaml
# Standard OpenCode agent with kubeadp-agent
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: opencode-kubeadp-agent
spec:
  profile: "Standard OpenCode agent with kubeadp-agent environment"
  kubeadpImage: ghcr.io/cjblackout/kubeadp-agent:latest
  workspaceDir: /workspace
  teamRef:
    name: platform
  projects:
    - name: web-app
---
# Job sent to a running Agent
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: job-with-opencode
spec:
  agentRef:
    name: opencode-kubeadp-agent
  project: web-app
  model: opencode/big-pickle
  description: "Update dependencies and create a PR"
```

Jobs run on an Agent via `agentRef`; point a Job at whichever Agent fits the task:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: linting-job
spec:
  agentRef:
    name: opencode-kubeadp-agent
  project: web-app
  model: opencode/big-pickle
  description: "Run linting and formatting checks"
```

## Engines

The engine (`opencode`, `antigravity`, or `claude-code`) is chosen on the Agent or AgentTemplate with `spec.engine`; a Job and an AgentSession always run the engine of the Agent they reference (there is no per-job or per-session override). Each engine answers its own login flow from the Agent page (OAuth for Antigravity, device code for OpenCode, a terminal flow for Claude Code), and an engine surface another engine would provide answers `501` rather than shelling out to a different engine.
