---
title: Install kubeadp
description: "Install the kubeadp CRDs, controller, and dashboard server from the published OCI Helm chart."
sidebar_position: 2
---

# Install kubeadp

Install kubeadp from the published Helm chart `oci://ghcr.io/cjblackout/helm-charts/kubeadp` without cloning the repository. Because Helm does not upgrade CRDs automatically, extract and apply the CRDs with server-side apply first. Use default authentication (`server.auth.enabled: true`) unless the server sits behind your own authenticating proxy or VPN.

## Install from the published chart

1. Create a minimal `values.yaml`. You do not need to set `controller.image.tag` or `server.image.tag` because both default to the chart's `appVersion`, and `agent.image.digest` pins the matching agent image:

   ```yaml
   server:
     enabled: true
     auth:
       enabled: true
   rbac:
     examples:
       enabled: true
   ```

2. Extract and apply the CRDs for the release version you want to install:

   ```bash
   helm show crds oci://ghcr.io/cjblackout/helm-charts/kubeadp --version 2026.12.4 \
     | kubectl apply --server-side --force-conflicts -f -
   ```

   You see each `customresourcedefinition.apiextensions.k8s.io/... configured` (or `serverside-applied`) line succeed.

3. Install the chart into `kubeadp-system`:

   ```bash
   helm upgrade --install kubeadp oci://ghcr.io/cjblackout/helm-charts/kubeadp \
     --version 2026.12.4 \
     --namespace kubeadp-system --create-namespace \
     --skip-crds -f values.yaml
   ```

   Helm prints `STATUS: deployed` once the pre-install check passes and all manifests are applied.

4. Verify that the control plane pods are ready:

   ```bash
   kubectl get pods -n kubeadp-system
   ```

   Both the controller and server pods show `1/1 Running`.

## Expose the dashboard

The server listens on Service `<release>-server` port `2746`. Use `port-forward` for a quick test, or configure Ingress or Gateway API for shared access:

- **Local check:** run `kubectl port-forward -n kubeadp-system svc/kubeadp-server 2746:2746` and open `http://localhost:2746`. You see the kubeadp login screen.
- **Ingress (complete example with TLS):**

  ```yaml
  server:
    ingress:
      enabled: true
      className: nginx
      annotations:
        nginx.ingress.kubernetes.io/proxy-buffering: "off"
        nginx.ingress.kubernetes.io/proxy-read-timeout: "3600"
      hosts:
        - host: kubeadp.example.org
          paths:
            - path: /
              pathType: Prefix
      tls:
        - secretName: kubeadp-ingress-tls
          hosts:
            - kubeadp.example.org
  ```

- **Gateway API:** set `server.route.main.enabled: true`, `parentRefs`, and `hostnames`, and configure the gateway for long-lived SSE connections.

If traffic arrives through a reverse proxy or gateway, add its CIDR to `server.trustedProxyCIDRs`. Otherwise `X-Forwarded-For` is ignored and every client appears to come from the proxy IP.

## Sign in the first user

With default authentication enabled, the starter `<release>-admin` role exists only when you installed with `rbac.examples.enabled: true` (the default is `false`). Either include `--set rbac.examples.enabled=true` in the Helm install above and bind `kubeadp-admin`, or bind an existing cluster admin role temporarily:

```bash
kubectl create serviceaccount kubeadp-bootstrap -n kubeadp-system
kubectl create clusterrolebinding kubeadp-bootstrap \
  --clusterrole=kubeadp-admin --serviceaccount=kubeadp-system:kubeadp-bootstrap
kubectl create token kubeadp-bootstrap -n kubeadp-system
```

The generated token is short-lived (default 1 hour). Paste it on the login screen, configure OIDC for regular users, and then remove the bootstrap binding and ServiceAccount:

```bash
kubectl delete clusterrolebinding kubeadp-bootstrap
kubectl delete serviceaccount kubeadp-bootstrap -n kubeadp-system
```

## What to do next

1. [Configure sign-in](./sign-in.md) — connect OIDC so users sign in with their own identity.
2. [Configure permissions](./permissions.md) — bind viewer, operator, and admin roles to groups or users.
3. [Projects and teams](./projects-and-teams.md) — create your first `Team` and `Project` with Git repositories.
4. [Manage Agents](./agents.md) — deploy your first `Agent` attached to that Team and Project.

## Common install values

| Value | Default | Situation to change it |
| --- | --- | --- |
| `controller.enabled` | `true` | Set `false` when running a second dashboard server next to an existing controller. |
| `agent.image.digest` | Pinned digest | Clear to `""` and set `agent.image.tag` if you mirror images by tag instead of digest. |
| `server.enabled` | `true` | Set `false` when operating headless via `kubectl` only. |
| `server.auth.enabled` | `true` | Leave `true`; disable only behind a VPN or proxy that authenticates every caller. |
| `server.tls.secretName` | `""` | Set a `kubernetes.io/tls` Secret name when cluster policy requires encrypted in-cluster traffic. |
| `webhook.enabled` | `true` | Set `false` only if you do not enforce provider-quota checks at Job creation time. |
| `kubeadpConfig.create` | `true` | Set `false` when managing `KubeadpConfig/cluster` from a separate GitOps manifest. |
| `rbac.examples.enabled` | `false` | Set `true` to get starter viewer, operator, and admin ClusterRoles instead of authoring your own. |
| `hooks.preflight.enabled` | `true` | Set `false` only if the installer identity cannot run temporary hook Jobs. |

See [Helm values reference](../reference/helm-values.md) for every chart value.

## Limits

- Helm skips CRDs during upgrades; always re-run `helm show crds ... | kubectl apply --server-side` when upgrading.
- Only one controller replica is active at a time via leader election.

## Related pages

- [Plan a deployment](./plan.md)
- [Configure sign-in](./sign-in.md)
- [Configure permissions](./permissions.md)
- [Upgrade kubeadp](./upgrade.md)
