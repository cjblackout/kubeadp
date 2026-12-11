---
title: "Enterprise"
sidebar_position: 5
slug: /features/enterprise
description: "Enterprise-oriented features for kubeadp Agents: custom CA certificates, HTTP/HTTPS proxies, and private registry authentication."
---

# Enterprise

This page covers the enterprise-oriented network and trust features of kubeadp: custom CA certificates for internal TLS, HTTP/HTTPS proxying, and private container registry authentication.

## Table of contents

- [Custom CA certificates](#custom-ca-certificates)
- [HTTP/HTTPS proxy](#httphttps-proxy)
- [Private registry authentication](#private-registry-authentication)

## Custom CA certificates

Trust internal certificate authorities by supplying a CA bundle on the Agent. The bundle is mounted into every container of the Agent pod and respected by the components that connect to internal systems.

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: corporate-ca-bundle
data:
  ca-bundle.crt: |
    -----BEGIN CERTIFICATE-----
    ... (corporate CA) ...
    -----END CERTIFICATE-----

---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: corp-agent
spec:
  caBundle:
    configMapRef:
      name: corporate-ca-bundle
      key: ca-bundle.crt  # default key: ca-bundle.crt
```

The bundle can come from a ConfigMap (default key `ca-bundle.crt`) or a Secret (default key `ca.crt`). It is mounted at `/etc/ssl/certs/custom-ca/tls.crt` in all containers and consumed:

- **Git clones** (`git-init`, `repo-sync`): `GIT_SSL_CAINFO` points at the bundle.
- **URL context fetches** (`url-fetch`): the bundle is appended to Go's x509 trust pool.
- **The worker/executor**: the `CUSTOM_CA_CERT_PATH` variable names the bundle for processes that read it.

Concatenate multiple CAs into the single PEM file to trust several issuers. This is compatible with cert-manager's trust-manager if you prefer to generate the bundle declaratively. Avoid `InsecureSkipTLSVerify` as an alternative — prefer a properly trusted CA.

## HTTP/HTTPS proxy

Route the Agent's outbound traffic through a proxy, either per Agent or cluster-wide.

**Per Agent:**

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: proxied-agent
spec:
  proxy:
    httpProxy: "http://proxy.example.org:8080"
    httpsProxy: "http://proxy.example.org:8080"
    noProxy: "localhost,127.0.0.1,.svc,.cluster.local"
```

**Cluster-wide** (applies to every Agent unless an Agent overrides it):

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: KubeadpConfig
metadata:
  name: cluster
spec:
  proxy:
    httpProxy: "http://proxy.example.org:8080"
    httpsProxy: "http://proxy.example.org:8080"
    noProxy: "localhost,127.0.0.1,.svc,.cluster.local"
```

The proxy is rendered as the standard environment variables (`HTTP_PROXY`, `HTTPS_PROXY`, `NO_PROXY`, and their lowercase forms) in every container of the Agent pod. The in-cluster service suffixes `.svc` and `.cluster.local` are appended to `noProxy` automatically, so cluster-internal traffic stays direct. An Agent-level `proxy` overrides the cluster setting; the proxy variables are passed through to the job sandbox.

## Private registry authentication

Pull the Agent's images from a private registry with `imagePullSecrets`:

```yaml
apiVersion: v1
kind: Secret
metadata:
  name: regcred
type: kubernetes.io/dockerconfigjson
data:
  .dockerconfigjson: <base64 docker config>

---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: private-registry-agent
spec:
  executorImage: registry.example.org/executors/devbox:latest
  imagePullSecrets:
    - name: regcred
```

The secret must be of type `kubernetes.io/dockerconfigjson` and live in the same namespace as the Agent. Create it with:

```bash
kubectl create secret docker-registry regcred \
  --docker-server=registry.example.org \
  --docker-username=<user> \
  --docker-password=<password> \
  --namespace my-namespace
```
