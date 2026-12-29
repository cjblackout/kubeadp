---
title: GitOps with Argo CD
description: Manage Teams, Projects, Templates, Agents, and Cron Jobs declaratively with Argo CD.
---

Because every kubeadp resource is a Kubernetes custom resource, you can manage your control plane, Teams, Projects, Templates, Agents, and Cron Jobs from Git with Argo CD.

## 1. Deploy the Helm chart with Argo CD

Remember that Helm does not update CRDs on upgrade. Manage CRDs explicitly or enable server-side apply:

```yaml
apiVersion: argoproj.io/v1alpha1
kind: Application
metadata:
  name: kubeadp
  namespace: argocd
spec:
  project: default
  source:
    repoURL: ghcr.io/cjblackout/helm-charts
    chart: kubeadp
    targetRevision: 0.0.0
    helm:
      values: |
        server:
          enabled: true
  destination:
    server: https://kubernetes.default.svc
    namespace: kubeadp-system
  syncPolicy:
    automated:
      prune: false
      selfHeal: true
    syncOptions:
      - CreateNamespace=true
      - ServerSideApply=true
```

Pin `targetRevision` to the release chart version you deploy.

## 2. Organize tenant resources in Git

Place `Team`, `Project`, `AgentTemplate`, `Agent`, and `CronJob` manifests in a separate Argo CD `Application` targeting your team namespace.

Use sync waves so dependencies exist before Agents reference them:

| Sync wave | Resources |
| --- | --- |
| `0` | `Team`, `Project`, Secrets / ExternalSecrets |
| `1` | `AgentTemplate` |
| `2` | `Agent` |
| `3` | `CronJob`, `A2APolicy` |

Annotate resources with `argocd.argoproj.io/sync-wave: "<wave>"`.

## 3. Practical rules for GitOps

- Do not prune `Job` or `AgentSession` resources created by users or Cron Jobs. Keep them out of Git unless you intentionally manage one-off Jobs declaratively.
- Ignore status fields when comparing diffs (Argo CD ignores `status` by default).
- When upgrading kubeadp, follow the release-specific [Upgrade](../operator-guide/upgrade.md) guide because CRD updates and breaking schema changes require an ordered rollout.

## Related pages

- [Install](../operator-guide/install.md) — Helm values and CRD installation.
- [Upgrade](../operator-guide/upgrade.md) — release-by-release upgrade steps.
- [Templates and defaults](../operator-guide/templates-and-defaults.md) — share defaults across Agents declaratively.
