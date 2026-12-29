---
title: Roadmap
description: Planned directions and non-goals for kubeadp.
---

This page summarizes what is planned next for kubeadp and what is explicitly outside its scope. Read it before building integrations or planning upgrades so you know which capabilities to expect from the platform and which to handle in surrounding tools. Nothing here is a committed delivery date.

## Planned

The items below are active directions for upcoming releases.

| Area | Direction |
| --- | --- |
| Instant messaging | Connect external chat platforms (such as Slack, Microsoft Teams, or Lark/Feishu) to trigger Jobs and receive results. |
| Ecosystem governance | Provide guidance and integration patterns for GitOps, policy engines (OPA/Gatekeeper, Kyverno), and namespace NetworkPolicies. |
| Observability | Expand dashboards, structured logging, and end-to-end tracing across Job and Session runs. |
| Nested container runtimes | Expand operator recipes for running Docker, Podman, or Kind workloads safely inside Agent pods. |

## Not planned

- **External database dependency:** kubeadp keeps all state in Kubernetes custom resources and Agent persistent volumes rather than requiring PostgreSQL or Redis.
- **Built-in CI/CD or batch DAG runner:** Use Helm, Kustomize, Argo Events, or Argo CD for event triggers, fan-out, and multi-step pipelines.
- **Shared team API tokens:** Each Agent keeps its own credential; cross-Agent calls continue to flow through the kubeadp server.
- **Engine selection per Job or Session:** An engine is configured on the Agent or Template so every run matches the container image, sign-in, and capabilities of its Agent.

## Related pages

- [Overview](overview.md) — what kubeadp provides today.
- [Upgrade](operator-guide/upgrade.md) — release-by-release changes and upgrade steps.
- [GitOps with Argo CD](recipes/gitops-argo-cd.md) — manage kubeadp resources declaratively.
