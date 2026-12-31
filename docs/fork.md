# kubeadp

Kubernetes-native agent platform. This repository holds two parts:

- **The kubeadp operator** (Go, `api/`, `cmd/`, `internal/`, `charts/`): the Kubernetes controller and the
  dashboard server (MIT). The project description is the [README](../README.md).
- **kubeadp-agent** (Rust, [`src/kubeadp-agent`](../src/kubeadp-agent)): the agent runtime and orchestrator (job
  engine, sessions, authenticated agent-to-agent messaging, the `kubeadp-cli` CLI). Its normative specification is
  [`SPEC.md`](../src/kubeadp-agent/SPEC.md); user and developer docs are in [`docs/`](../src/kubeadp-agent/docs).
  Releases use calendar versions (`kubeadp-agent-YYYY.MM.N`) and publish the image
  `ghcr.io/cjblackout/kubeadp-agent`.

What the operator provides:

- The CRDs are `Job` and `CronJob`. A Job is bound one to one to a job on the Agent's `kubeadp-agent` worker (`status.jobId`, `status.worker`); controls are declarative (`spec.actionRequests`) and identical in `kubectl`, REST and the UI.
- Agents run the `kubeadp-agent` daemon (`kubeadp-agent run`); `spec.hosts` selects the workloads it hosts (`jobs`, `sessions` or both), with `AgentSession` for interactive sessions; a Project's Git contexts are synced by a `repo-sync` sidecar.
- `Project` resources group shared configuration for the Agents of a namespace; Agent workspaces keep repository checkouts under a `projects/` subdirectory, every Agent names at least one Project (`spec.projects`, no default), and Jobs pick their repository from their Project (`spec.repository`, else the Project's only repository, else an empty repository named after the Project).
- The REST API is authorized per capability (default-deny, Kubernetes RBAC) and the dashboard signs users in with a Kubernetes token or an external OIDC provider.
- Upgrade notes: [Upgrading](../website/docs/operator-guide/upgrade.md).
