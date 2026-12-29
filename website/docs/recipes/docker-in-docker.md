---
title: Docker in Docker
description: Run Docker builds and integration-test containers inside an Agent pod using a custom image and lazy-init wrapper.
---

The default `kubeadp-agent` image does not include Docker tools. Use this recipe when Jobs need to build container images or run integration-test containers against a local daemon. Without a custom image and runtime class, `docker` commands inside a Job fail because neither the CLI nor `dockerd` exists.

## Choose a runtime mode

Use **Sysbox** unless your cluster nodes cannot run Sysbox.

| Mode | Security | Recommendation |
| --- | --- | --- |
| **Sysbox** | Strong (user-namespace isolation, no privileged flag) | Production |
| **Privileged** | Weak (root capabilities on the node) | Dev/test only |
| **Rootless Docker** | Moderate (requires `SYS_ADMIN`, `NET_ADMIN`) | Fallback when Sysbox is unavailable |

## 1. Build a custom image with a lazy-init wrapper

Because the controller overrides the container `Command` to start `kubeadp-agent run`, a Dockerfile `ENTRYPOINT` will not run. Wrap `/usr/bin/docker` instead so `dockerd` starts automatically on the first `docker` command:

```dockerfile
FROM ghcr.io/cjblackout/kubeadp-agent:latest

USER root
RUN install -m 0755 -d /etc/apt/keyrings \
    && curl -fsSL https://download.docker.com/linux/debian/gpg -o /etc/apt/keyrings/docker.asc \
    && echo "deb [signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/debian bookworm stable" \
       > /etc/apt/sources.list.d/docker.list \
    && apt-get update && apt-get install -y --no-install-recommends \
       docker-ce docker-ce-cli containerd.io \
    && rm -rf /var/lib/apt/lists/* \
    && mv /usr/bin/docker /usr/bin/docker.real

COPY --chmod=755 docker-lazy-init.sh /usr/bin/docker
USER 0:0
WORKDIR /workspace
```

In `docker-lazy-init.sh`, use `flock` around `/tmp/dockerd.lock`, mount a `tmpfs` at `/var/lib/docker` if nested overlayfs is unavailable, start `dockerd`, wait for `docker.real info`, and then `exec /usr/bin/docker.real "$@"`.

## 2. Configure the Agent

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: dind-agent
  namespace: demo
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  kubeadpImage: registry.example.org/kubeadp-agent-dind:latest
  workspaceDir: /workspace
  podSpec:
    runtimeClassName: sysbox-runc
```

For privileged mode in a dev/test cluster, omit `runtimeClassName` and set `podSpec.securityContext` (or container security context) with `privileged: true`.

:::warning Privileged containers grant node-level access
Only enable `privileged: true` on dedicated dev/test clusters. Prefer Sysbox for shared or production clusters.
:::

## Related pages

- [Sandbox and pod security](../operator-guide/sandbox-and-pod-security.md) — runtime classes, mounts, and sandbox visibility.
- [Agents](../operator-guide/agents.md) — custom images and pod configuration.
