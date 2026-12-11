---
sidebar_position: 5
title: Hardening
description: Controller and Agent pod security, sandbox isolation, share link security, and best practices.
slug: /security/hardening
---

# Hardening

Harden your deployment with restricted pod security, runtime isolation, NetworkPolicies and careful secret handling. This page collects the pod-level controls and operational best practices.

## Table of contents

- [Controller pod security](#controller-pod-security)
- [Agent pod security](#agent-pod-security)
- [Runtime isolation](#runtime-isolation)
- [Best practices](#best-practices)
- [Share link security](#share-link-security)
- [System containers and extra environment variables](#system-containers-and-extra-environment-variables)

## Controller pod security

The controller runs with hardened security settings:

- `runAsNonRoot: true`
- `allowPrivilegeEscalation: false`
- All Linux capabilities dropped

## Agent pod security

### Default security context

kubeadp applies a restricted security context by default to all agent containers (init containers and the worker container). When no custom `securityContext` is specified in `podSpec`, the following defaults are applied:

- `allowPrivilegeEscalation: false` — prevents containers from gaining additional privileges
- `capabilities: drop: ["ALL"]` — drops all Linux capabilities
- `seccompProfile: type: RuntimeDefault` — enables the default seccomp profile

These defaults align with the Kubernetes [Restricted Pod Security Standard](https://kubernetes.io/docs/concepts/security/pod-security-standards/#restricted) and are suitable for most workloads.

You can override these defaults or add stricter settings using `podSpec.securityContext` (container-level) and `podSpec.podSecurityContext` (pod-level). See [Pod security](../pod-configuration.md#pod-security).

### Example: enhanced isolation

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: secure-agent
spec:
  executorImage: ghcr.io/cjblackout/kubeadp-devbox:latest
  workspaceDir: /workspace
  serviceAccountName: kubeadp-agent
  podSpec:
    # Enhanced isolation with gVisor
    runtimeClassName: gvisor
    # Labels for NetworkPolicy targeting
    labels:
      network-policy: agent-restricted
    # Tighter container security
    securityContext:
      runAsNonRoot: true
      allowPrivilegeEscalation: false
      readOnlyRootFilesystem: true
      capabilities:
        drop:
          - ALL
    # Pod-level security
    podSecurityContext:
      runAsUser: 1000
      runAsGroup: 1000
      fsGroup: 1000
```

## Runtime isolation

For production deployments, consider additional isolation measures:

- Configuring Pod Security Standards (PSS) at the namespace level
- Using `spec.podSpec.runtimeClassName` for gVisor or Kata Containers isolation
- Applying NetworkPolicies to restrict Agent Pod network access
- Setting resource limits via LimitRange or ResourceQuota

## Best practices

- **Never commit secrets to Git** — use Kubernetes Secrets, External Secrets Operator, or HashiCorp Vault
- **Apply NetworkPolicies** to limit Agent Pod egress to required endpoints only
- **Enable Kubernetes audit logging** to track Job creation and execution

## Share link security

When [Agent share links](../../guides/share-link.md) are enabled, the controller generates a cryptographic token stored in a Secret:

- **Token**: 32-byte random value, base64url-encoded (no padding)
- **Storage**: Secret `{agent-name}-share` in the Agent's namespace
- **Authentication**: Token-based, no Kubernetes credentials required
- **Authorization**: Optional CIDR allowlist (`allowedIPs`) and expiry (`expiresAt`). The client IP is the direct peer address; behind a reverse proxy or gateway set `server.trustedProxyCIDRs` (chart) / `--trusted-proxy-cidrs` to the proxy addresses so `X-Forwarded-For` is honoured for requests from them (otherwise every client appears with the proxy address and a forged header is never trusted)
- **Audit**: All share link access is logged in the server access log
- **Cleanup**: Secret and corresponding Deployment volume are removed when `share.enabled` is set to `false`

> **Security note**: Share links bypass Kubernetes RBAC by design. Use `allowedIPs` to restrict access to trusted networks, and set `expiresAt` to limit the lifetime of the token. See [Share link](../../guides/share-link.md) for full security details.

## System containers and extra environment variables

The `podSpec` field supports adding system containers and extra environment variables to Agent pods. This is commonly used for:

- **OpenShift SCC compatibility**: Add sidecar containers that satisfy Security Context Constraints
- **Private npm registries**: Inject authentication tokens via environment variables
- **Corporate CA bundles**: Mount CA certificates from ConfigMaps

See [Per-container-type overrides](../pod-configuration.md#per-container-type-overrides) for detailed examples.
