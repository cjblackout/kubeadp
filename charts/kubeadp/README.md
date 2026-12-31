# kubeadp Helm chart

Installs the kubeadp controller, dashboard/REST server, admission webhook, and optional `KubeadpConfig/cluster`.

## Install

```bash
kubectl apply --server-side --force-conflicts -f charts/kubeadp/crds/
helm upgrade --install kubeadp ./charts/kubeadp \
  --namespace kubeadp-system --create-namespace \
  --skip-crds -f values.yaml
```

Helm does not upgrade CRDs automatically; always apply `charts/kubeadp/crds/` before `helm upgrade`.

## Ten most used values

| Value | Default | Purpose |
| --- | --- | --- |
| `controller.image.tag` | Chart `appVersion` | Operator and server image tag. |
| `controller.access.grantableRoles` | `[]` | Roles the operator may bind for `spec.access`. |
| `agent.image.digest` | Pinned digest | Default `kubeadp-agent` image digest (`""` to use `tag`). |
| `server.enabled` | `true` | Deploy the dashboard and REST API server. |
| `server.auth.enabled` | `true` | Require Kubernetes bearer token or OIDC login. |
| `server.auth.oidc.enabled` | `false` | Enable external OIDC login for the dashboard. |
| `server.tls.secretName` | `""` | Enable HTTPS on the server with a `kubernetes.io/tls` Secret. |
| `server.ingress.enabled` | `false` | Expose the dashboard through an Ingress. |
| `rbac.examples.enabled` | `false` | Install example viewer, operator, and admin ClusterRoles. |
| `webhook.enabled` | `true` | Enable the provider-quota admission webhook. |

## Documentation

- [Install kubeadp](../../website/docs/operator-guide/install.md)
- [Upgrade kubeadp](../../website/docs/operator-guide/upgrade.md)
- [Configure sign-in](../../website/docs/operator-guide/sign-in.md)
- [Helm values reference](../../website/docs/reference/helm-values.md)
