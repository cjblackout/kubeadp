# Agent Images

kubeadp provides a **server image** (`kubeadp-agent`) that runs the Agent's worker process and bundles the `opencode` engine, plus **template agent images** (`kubeadp-agent`, `echo`) that serve as starting points for building your own customized agents.

## Container Pattern

Every Agent runs one image, `spec.kubeadpImage`. Its server container runs `kubeadp-agent` directly from that image; no init container copies binaries. To add your own tools, build an image `FROM` the `kubeadp-agent` image and set it as `spec.kubeadpImage`.

`agentImage` and `attachImage` are deprecated and ignored.

## Available Images

| Image | Description |
|-------|-------------|
| `kubeadp-agent` | Runs every Agent, worker or orchestrator; contains `kubeadp-agent`, `kubeadp-cli` and the engines (see `docker/kubeadp-agent/`) |
| `echo` | Minimal Alpine image for E2E testing |

## Image Resolution

| `kubeadpImage` on the Agent or its template | Image of the server container |
|--------------|------------------|
| Set | That image |
| Not set | The cluster default (`agent.image` of the Helm chart) |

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

### Image Size (linux/amd64, release 2026.12.2)

The published image is ~565 MiB compressed (~1.4 GiB on disk). The layers, largest first:

| Layer | Size (compressed) | Content |
|-------|-------------------|---------|
| node + npm tree + claude-code | ~236 MiB | claude engine; node also runs npm MCP servers from `/plugins` |
| runtime apt packages | ~111 MiB | git, compilers/linkers (gcc, libc6-dev, make, pkg-config), shells, editors |
| Antigravity CLI (agy) | ~101 MiB | antigravity engine |
| opencode CLI | ~77 MiB | opencode engine |
| kubeadp-agent + kubeadp-cli | ~11 MiB | worker/orchestrator binaries |
| ttyd + tini + metadata | ~1 MiB | web terminal, PID 1 |

Every Agent pod carries all three engines' payloads regardless of the engine it runs. Splitting engines into separate images (or installing engines on demand) is the biggest remaining lever and a deliberate follow-up, not done here. The compiler/linker packages (gcc, libc6-dev, make, pkg-config) are kept because agents routinely build native dependencies; dropping them from the base and serving them from the optional `/opt/tools` volume is a proposal for a future release.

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
