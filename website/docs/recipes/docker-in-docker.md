---
title: Docker builds from Jobs
description: Run Docker builds and container commands from Jobs using a dedicated docker:dind service and DOCKER_HOST.
---

Every Job runs inside kubeadp's sandbox, which blocks mounting filesystems (`mount`, `umount2`, `move_mount`, `fsmount`, `mount_setattr`), creating mount/user namespaces (`CLONE_NEWNS`, `CLONE_NEWUSER`), and drops all Linux capabilities. Because of that, **`dockerd` and rootless container runtimes cannot start inside a Job** — even if the Agent pod uses `sysbox-runc` or `privileged: true`.

Instead, run a separate Docker daemon (`docker:dind`) in its own Deployment and Service, install only the `docker` CLI in your Agent image, and pass `DOCKER_HOST` to Jobs via `Project.spec.grants.env`.

## 1. Deploy a dedicated `docker:dind` service

```yaml
apiVersion: apps/v1
kind: Deployment
metadata:
  name: docker-dind
  namespace: demo
spec:
  replicas: 1
  selector:
    matchLabels:
      app: docker-dind
  template:
    metadata:
      labels:
        app: docker-dind
    spec:
      runtimeClassName: sysbox-runc
      containers:
        - name: dind
          image: docker:27-dind
          env:
            - name: DOCKER_TLS_CERTDIR
              value: ""
          args:
            - --host=tcp://0.0.0.0:2375
          ports:
            - containerPort: 2375
              name: docker
---
apiVersion: v1
kind: Service
metadata:
  name: docker-dind
  namespace: demo
spec:
  selector:
    app: docker-dind
  ports:
    - port: 2375
      targetPort: 2375
      name: docker
---
apiVersion: networking.k8s.io/v1
kind: NetworkPolicy
metadata:
  name: allow-agents-to-dind
  namespace: demo
spec:
  podSelector:
    matchLabels:
      app: docker-dind
  policyTypes: [Ingress]
  ingress:
    - from:
        - podSelector:
            matchLabels:
              kubeadp.io/agent: docker-agent
      ports:
        - port: 2375
          protocol: TCP
```

On an isolated dev cluster without Sysbox, omit `runtimeClassName` and add `securityContext: { privileged: true }` to the `dind` container. Never use privileged mode on shared or production clusters.

:::warning Unencrypted TCP Docker socket grants root-equivalent access to the daemon
Anyone who can reach `docker-dind:2375` can mount volumes, start privileged containers, and inspect containers of other Jobs using that daemon. Always keep the `NetworkPolicy` above in place. For TLS instead of plain TCP, set `DOCKER_TLS_CERTDIR=/certs` on `docker:27-dind`, listen on port `2376`, mount the generated client certificate Secret into each run with `spec.credentials`, and allow-list `DOCKER_TLS_VERIFY=1` and `DOCKER_CERT_PATH` alongside `DOCKER_HOST=tcp://docker-dind.demo.svc.cluster.local:2376`.
:::

## 2. Build an Agent image with the `docker` CLI

```dockerfile
FROM ghcr.io/cjblackout/kubeadp-agent:2026.12.9

USER root
RUN apt-get update && apt-get install -y --no-install-recommends \
      docker.io \
    && rm -rf /var/lib/apt/lists/*
USER 1000:0
```

Push the image to your registry (for example `registry.example.org/kubeadp-agent-docker-cli:2026.12.9`).

## 3. Pass `DOCKER_HOST` to Jobs

Add `DOCKER_HOST` to the Agent's container environment (`spec.podSpec.extraEnv`) and allow-list the variable name in the Project (`spec.grants.env`) so it passes into the Job sandbox:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: web-app
  namespace: demo
spec:
  displayName: Web App
  grants:
    env:
      - DOCKER_HOST
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: docker-agent
  namespace: demo
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  kubeadpImage: registry.example.org/kubeadp-agent-docker-cli:2026.12.9
  workspaceDir: /workspace
  podSpec:
    extraEnv:
      - name: DOCKER_HOST
        value: tcp://docker-dind.demo.svc.cluster.local:2375
```

Inside a Job, `docker build`, `docker run`, and `docker info` talk to `docker-dind` over TCP without requiring mounts or capabilities inside the sandbox.

## Security consequences

- All Jobs that share a `docker-dind` pod share one Docker daemon (images, caches, networks, and running containers).
- Run one `docker-dind` instance per Team or trust boundary, and enforce a `NetworkPolicy` limiting ingress on port `2375`/`2376` to matching Agent pods only.
- Bind mounts (`docker run -v /workspace/...`) refer to the `docker-dind` pod's filesystem, not the Job's private worktree; use `docker build` (which sends the build context over the API) or `docker cp` instead.

## Related pages

- [Sandbox and pod security](../operator-guide/sandbox-and-pod-security.md) — what the sandbox blocks and why.
- [Network](../operator-guide/network.md) — restrict traffic to `docker-dind` with `NetworkPolicy`.
- [Agents](../operator-guide/agents.md) — custom images and pod configuration.
