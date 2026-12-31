---
title: GitOps with Argo CD
description: Manage Teams, Projects, Templates, Agents, and Cron Jobs declaratively with Argo CD.
---

Because every kubeadp resource is a Kubernetes custom resource, you can manage your control plane, Teams, Projects, Templates, Agents, and Cron Jobs from Git with Argo CD.

## 1. Deploy the Helm chart with Argo CD

Unlike `helm upgrade`, Argo CD renders and applies the chart's `crds/` directory automatically when you sync with `ServerSideApply=true`:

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
    targetRevision: 2026.12.4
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

Pin `targetRevision` to the release chart version you deploy. Leave `controller.image.tag`, `server.image.tag` and `agent.image` unset: the chart names the images of its release. A tag set in the values can reach the cluster before the new chart does, and then the `preflight` hook of the new image runs with the permissions of the old chart and fails. For a **breaking release** (such as `2026.12.1` to `2026.12.2`):

1. Pause auto-sync on the kubeadp `Application` so Argo CD does not apply the new CRDs before you migrate objects.
2. Complete every pre-upgrade step in the release guide (back up objects and move removed fields).
3. Sync the new CRDs first, update your Git manifests to the new schema, and then re-enable sync for the chart.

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
