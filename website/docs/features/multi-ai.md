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
  serviceAccountName: kubeadp-agent
---
# Job sent to a running Agent
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: job-with-opencode
spec:
  agentRef:
    name: opencode-kubeadp-agent
  description: "Update dependencies and create a PR"
```

Jobs can also reference an AgentTemplate for ephemeral execution without a running Agent:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: ephemeral-job
spec:
  templateRef:
    name: team-config
  description: "Run linting and formatting checks"
```

## Engines

The engine (`opencode`, `antigravity`, or `claude-code`) is chosen on the Agent or AgentTemplate with `spec.engine`; a Job and an AgentSession always run the engine of the Agent they reference (there is no per-job or per-session override). Each engine answers its own login flow from the Agent page (OAuth for Antigravity, device code for OpenCode, a terminal flow for Claude Code), and an engine surface another engine would provide answers `501` rather than shelling out to a different engine.
