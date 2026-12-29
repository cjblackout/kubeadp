---
title: Network
description: "Configure HTTP/HTTPS proxies, custom CA bundles, server TLS, private registries, and NetworkPolicies."
sidebar_position: 12
---

# Network

Configure outbound proxies, custom certificate authorities, in-cluster server TLS, private registries, and `NetworkPolicy` rules so kubeadp pods can reach model APIs and Git hosts while keeping internal ports restricted. If you skip `server.tls.secretName`, in-cluster calls between the controller, Agents, and server use plain HTTP.

## Configure an outbound proxy

Set `spec.proxy` on `KubeadpConfig/cluster` for every generated pod, or override it on an `Agent` or `AgentTemplate`:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: KubeadpConfig
metadata:
  name: cluster
spec:
  proxy:
    httpProxy: http://proxy.example.org:8080
    httpsProxy: http://proxy.example.org:8080
    noProxy: localhost,127.0.0.1,.example.org
```

The controller always appends `.svc` and `.cluster.local` to `NO_PROXY` so cluster-internal requests bypass the proxy. For Secret-backed proxy credentials, use `spec.worker.proxy` (`http`, `https`, `noProxy`).

## Trust a custom CA bundle

Mount a private CA certificate into Agent pods using `spec.caBundle` on an Agent, AgentTemplate, or `KubeadpConfig.spec.agentDefaults.caBundle`:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: KubeadpConfig
metadata:
  name: cluster
spec:
  agentDefaults:
    caBundle:
      configMapRef:
        name: corporate-ca
        key: ca-bundle.crt
```

Default keys are `ca-bundle.crt` for `configMapRef` and `ca.crt` for `secretRef`. Avoid disabling TLS verification in engine configs; mount the signing CA instead.

## Enable TLS on the server

Use server TLS whenever cluster policy requires encrypted in-cluster traffic. Create a `kubernetes.io/tls` Secret in `kubeadp-system` covering both `<release>-server.<namespace>.svc` and `<release>-server.<namespace>.svc.cluster.local`, then set `server.tls.secretName` in Helm values.

If signed by a private CA, also set `server.tls.caSecretName` (key defaults to `ca.crt` via `server.tls.caKey`). Once applied, Agent pods roll automatically and switch to HTTPS.

## Restrict Agent traffic with NetworkPolicy

Limit ingress to port `4096` from `kubeadp-system` (controller and server), and restrict egress to DNS, the kubeadp server (`2746`), and required HTTPS endpoints:

```yaml
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: restrict-agent
  namespace: platform
spec:
  podSelector:
    matchLabels:
      kubeadp.io/agent: my-agent
  policyTypes: [Ingress, Egress]
  ingress:
    - from:
        - namespaceSelector:
            matchLabels:
              kubernetes.io/metadata.name: kubeadp-system
      ports:
        - port: 4096
          protocol: TCP
  egress:
    - to:
        - namespaceSelector:
            matchLabels:
              kubernetes.io/metadata.name: kube-system
      ports:
        - port: 53
          protocol: UDP
        - port: 53
          protocol: TCP
    - to:
        - namespaceSelector:
            matchLabels:
              kubernetes.io/metadata.name: kubeadp-system
      ports:
        - port: 2746
          protocol: TCP
    - ports:
        - port: 443
          protocol: TCP
```

If Agents use an external proxy, Hindsight server, or OTel collector on a different port, add those egress rules before applying the policy; otherwise `WorkerReachable` or telemetry export fails.

## Use private container registries

Create a `kubernetes.io/dockerconfigjson` Secret in each namespace that pulls private images, then reference it in Helm `imagePullSecrets` (control plane) and `KubeadpConfig.spec.agentDefaults.imagePullSecrets` (Agent pods).

## Common network settings

The table below answers when to change the most common network settings.

| Setting | Default | Situation to change it |
| --- | --- | --- |
| `KubeadpConfig.spec.clusterDomain` | `cluster.local` | Your cluster uses a non-default DNS domain. |
| `KubeadpConfig.spec.proxy` | Unset | Outbound Git, npm, or model calls must traverse a corporate proxy. |
| `server.tls.secretName` | `""` | Encrypt controller/Agent-to-server traffic inside the cluster. |
| `server.tls.caSecretName` | `""` | Mount a separate CA Secret into Agent pods for server TLS. |
| `server.trustedProxyCIDRs` | `[]` | Trust `X-Forwarded-For` from your Ingress or Gateway CIDR range. |
| `imagePullSecrets` (Helm) | `[]` | Pull operator and server images from an authenticated registry. |

## Limits

- The Helm chart does not generate certificates for `server.tls.secretName`; use cert-manager or your own issuer.
- Secrets named in `agentDefaults.imagePullSecrets` must exist in each Agent's namespace.

## Related pages

- [Install kubeadp](./install.md)
- [Private repositories](./private-repositories.md)
- [Configure sign-in](./sign-in.md)
