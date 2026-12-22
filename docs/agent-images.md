# Agent Images

kubeadp provides a **server image** (`kubeadp-agent`) that runs the Agent's worker process and bundles the `opencode` engine, plus **template agent images** (`kubeadp-agent`, `echo`) that serve as starting points for building your own customized agents.

## Container Pattern

An Agent Deployment uses:

1. **Server Container** (`kubeadpImage` by default, or `kubeadpImage` when explicitly set): Runs `kubeadp-agent worker` (persistent multi-session worker). By default this is the `kubeadp-agent` image itself, which already contains `kubeadp-agent`, `kubeadp-cli` **and** the bundled `opencode` CLI under `/usr/local/bin` — no init container is needed.
2. **Kubeadp Init Container** (`kubeadpImage`, only when an explicit `kubeadpImage` is set): Copies `kubeadp-agent`, `kubeadp-cli` and `opencode` to the shared `/tools` volume so a custom agent image without those binaries can still run the worker.
3. **OpenCode Init Container** (`agentImage`): **Deprecated and ignored.** Kept only for CRD compatibility; the opencode CLI is bundled into the `kubeadp-agent` image instead.
4. **Attach Container** (`attachImage`): **Deprecated and ignored.** Job Pods that reference an Agent run `kubeadp job-submit` from the system image.

## Available Images

| Image | Type | Description |
|-------|------|-------------|
| `kubeadp-agent` | Server/Worker | Runs `kubeadp-agent worker`; bundles `kubeadp-agent`, `kubeadp-cli`, `opencode` (see `docker/kubeadp-agent/`) |
| `kubeadp-agent` | Executor | Universal development environment with Go, Node, Python, kubectl, helm |
| `echo` | Testing | Minimal Alpine image for E2E testing |

## Image Resolution

When configuring an Agent, the controller resolves the server container as follows:

| Configuration | Server Container | Init Container |
|--------------|------------------|------------------|
| Only `kubeadpImage` set (default) | `kubeadpImage` (runs `kubeadp-agent worker`) | None (binaries come from the image) |
| Explicit `kubeadpImage` set | `kubeadpImage` (runs `kubeadp-agent worker`) | `kubeadpImage` (copies binaries to `/tools`) |
| Neither set | Default kubeadp-agent image | None |

`agentImage` and `attachImage` are **ignored**.

### Default Images

Cluster-wide default images are configured in the Helm chart (`charts/kubeadp/values.yaml`) and passed to the controller via `--default-agent-image` / `--default-agent-image` (or `KUBEADP_DEFAULT_AGENT_IMAGE` / `KUBEADP_DEFAULT_AGENT_IMAGE`):

- **Server (`agent.image`)**: `ghcr.io/cjblackout/kubeadp-agent` pinned by `agent.image.digest` in each release. Set `agent.image.digest=""` and `agent.image.tag=<tag>` to select by tag instead (`digest` wins when both are set).
- **Executor (`agent.image`)**: `ghcr.io/cjblackout/kubeadp-agent` (default tag `latest`, optional `agent.kubeadpImage.digest` wins over `tag`).

Example Helm override to pin a custom agent image per cluster:

```bash
helm upgrade --install kubeadp oci://ghcr.io/cjblackout/helm-charts/kubeadp \
  --set agent.image.repository=registry.example.org/kubeadp-agent \
  --set agent.image.digest=sha256:<digest>
```

Explicit `Agent.spec.kubeadpImage` and `Agent.spec.kubeadpImage` fields still override the cluster defaults for API compatibility, and are not exposed in the dashboard UI.

## Building Agent Images

### Server Image (kubeadp-agent)

The `kubeadp-agent` image is built from the repo root (build context must include `src/kubeadp-agent`):

```bash
docker build -f docker/kubeadp-agent/Dockerfile --build-arg BUILD_SHA=$(git rev-parse HEAD) -t kubeadp-agent .
```

The opencode CLI's version is pinned by `OPENCODE_VERSION` in `agents/Makefile` (single source of truth) and passed as a build arg by `.github/workflows/build-kubeadp-agent.yml`.

The image also prebakes opencode's `@opencode/plugin` dependency tree at that exact version into `/opt/opencode-deps` (a dedicated node build stage, `node_modules` + `package.json` + `package-lock.json`). On a fresh worker pod opencode otherwise auto-installs this package into `$HOME/.config/opencode` on first start (a multi-minute npm install) and the worker's 15 s `opencode models` probe kills it mid-flight. The agent seeds the config dir from `/opt/opencode-deps` before any opencode process runs (worker/orchestrator start, session/job spawn, the models probe), so opencode finds the plugin already present and locked and skips the install; the kubeadp-init container copies the tree to `/tools/opencode-deps` when an explicit `kubeadpImage` is used.

### Agent Images (Local Development / Kind Clusters)

```bash
# Build executor containers (kubeadp-agent, echo)
make agent-build AGENT=kubeadp-agent

# Customize registry and version
make agent-build AGENT=kubeadp-agent IMG_REGISTRY=docker.io IMG_ORG=myorg VERSION=v1.0.0
```

### Remote/Production Clusters

For remote clusters (OpenShift, EKS, GKE, etc.), use multi-arch build and push:

```bash
make agent-buildx AGENT=kubeadp-agent
```

## Creating Custom Agent Images

For detailed guidance on building custom agent images, see the [Agent Developer Guide](../agents/README.md).

### Example Custom Executor

```dockerfile
FROM ghcr.io/cjblackout/kubeadp-agent:latest

# Add your custom tools
RUN apt-get update && apt-get install -y \
    your-custom-tool \
    another-tool

# Add custom configuration
COPY .bashrc /home/agent/.bashrc
```

## Next Steps

- [Getting Started](getting-started.md) - Installation and basic usage
- [Features](features.md) - Context system, concurrency, and more
- [Security](security.md) - RBAC, credential management, and best practices
- [Agent Developer Guide](../agents/README.md) - Detailed agent development
