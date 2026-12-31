---
title: Roadmap
description: Planned directions and non-goals for kubeadp.
---

This page summarizes what is planned next for kubeadp and what is outside its scope. Nothing here is a committed delivery date.

## Planned

| Area | Direction |
| --- | --- |
| Instant messaging | Connect external chat platforms (such as Slack, Microsoft Teams, or Lark/Feishu) to trigger Jobs and receive results. |
| Ecosystem governance | Provide guidance and integration patterns for GitOps, policy engines (OPA/Gatekeeper, Kyverno), and namespace NetworkPolicies. |
| Observability | Expand dashboards, structured logging, and end-to-end tracing across Job and Session runs. |
| Nested container runtimes | Expand operator recipes for running Docker, Podman, or Kind workloads safely inside Agent pods. |

## Not planned

- **Built-in CI/CD or batch DAG runner:** Use Helm, Kustomize, Argo Events, or Argo CD for event triggers, fan-out, and multi-step pipelines.
- **Engine selection per Job or Session:** Create one Agent per engine so each run matches the container image, sign-in, and capabilities of its Agent.

## Related pages

- [Overview](overview.md) — what kubeadp provides today.
- [Upgrade](operator-guide/upgrade.md) — release-by-release changes and upgrade steps.
- [GitOps with Argo CD](recipes/gitops-argo-cd.md) — manage kubeadp resources declaratively.
