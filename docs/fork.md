# kubeadp

Kubernetes-native agent platform. This repository holds two parts:

- **The kubeadp operator** (Go, `api/`, `cmd/`, `internal/`, `charts/`): a fork of
  [kubeopencode/kubeopencode](https://github.com/kubeopencode/kubeopencode) (MIT), the base of the platform. The
  upstream project description is the [README](../README.md).
- **kubeadp-agent** (Rust, [`src/kubeadp-agent`](../src/kubeadp-agent)): the agent runtime and orchestrator (job
  engine, sessions, authenticated agent-to-agent messaging, the `agent-run` CLI). Its normative specification is
  [`SPEC.md`](../src/kubeadp-agent/SPEC.md); user and developer docs are in [`docs/`](../src/kubeadp-agent/docs).
  Releases use calendar versions (`kubeadp-agent-YYYY.MM.N`) and publish the image
  `ghcr.io/cjblackout/kubeadp-agent`.

Notable differences from the upstream operator:

- The CRDs are `Job` and `CronJob` (upstream: `Task`, `CronTask`). A Job is bound one to one to a job on the Agent's `kubeadp-agent` worker (`status.jobId`, `status.worker`); controls are declarative (`spec.actionRequests`) and identical in `kubectl`, REST and the UI.
- Agents run `kubeadp-agent` as `worker` or `orchestrator` (`spec.role`), with `AgentSession` for interactive sessions; Git contexts are synced by a `repo-sync` sidecar.
- The REST API is authorized per capability (default-deny, Kubernetes RBAC) and the dashboard signs users in with a Kubernetes token or an external OIDC provider.
- Migration notes: [Upgrading](../website/docs/operations/upgrading.md).
