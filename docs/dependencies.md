# Build Dependencies

This document tracks all external dependencies used across the kubeadp project's build pipeline, container images, CI workflows, and development tools.

## Container Base Images

All Dockerfiles pin base images to specific versions to avoid non-reproducible builds.

| Image | Pinned Version | Used In | Purpose |
|-------|---------------|---------|---------|
| `golang` | `1.26-alpine` | `Dockerfile` (builder stage) | Build kubeadp Go binary |
| `alpine` | `3.24` | `Dockerfile` (runtime stage) | Runtime image for kubeadp controller |
| `rust` | `1.99.0-slim-bookworm` | `docker/kubeadp-agent/Dockerfile` | Build the `kubeadp-agent` binary (Rust) |
| `node` | `26.11.1-bookworm-slim` | `docker/kubeadp-agent/Dockerfile` | Download OpenCode CLI + prebake `@opencode/plugin` deps |
| `debian` | `bookworm-slim` | `docker/kubeadp-agent/Dockerfile` | Runtime image for the kubeadp-agent daemon |
| `debian` | `bookworm-20260713-slim` | `docker/kubeadp-agent/Dockerfile` | Universal development environment |
| `debian` | `bookworm-20260316-slim` | `agents/echo/Dockerfile` | Minimal echo agent for testing |

### Updating Base Images

When updating base images:

1. **golang**: Should match the Go version in `go.mod` (currently `go 1.26.0`).
2. **debian**: Use dated tags (e.g., `bookworm-20260713-slim`) instead of `bookworm-slim`. Check [Docker Hub debian tags](https://hub.docker.com/_/debian/tags) for latest dated tags.
3. **alpine**: Pin to minor version (e.g., `3.24`). Patch updates within a minor are generally safe.

## Engine Versions

The three engines are pinned, and their automatic updates are switched off in the image and in every run.

| Component | Version | Location | Purpose |
|-----------|---------|----------|---------|
| OpenCode CLI | `2.6.7` | `agents/Makefile` (`OPENCODE_VERSION`, single source of truth) | AI agent binary; passed as a build arg to `docker/kubeadp-agent/Dockerfile` by `.github/workflows/build-kubeadp-agent.yml` |
| Claude Code | `2.1.358` | `docker/kubeadp-agent/Dockerfile` (`CLAUDE_CODE_VERSION`) | npm package `@anthropic-ai/claude-code` |
| Antigravity CLI (`agy`) | `1.6.7` | `docker/kubeadp-agent/Dockerfile` (`AGY_RELEASE`, `AGY_SHA512_AMD64`, `AGY_SHA512_ARM64`) | AI agent binary |

A new `agy` version: read `url` (its release folder) and `sha512` for both architectures from `<DOWNLOAD_BASE_URL>/manifests/linux_amd64.json` and `linux_arm64.json`; `DOWNLOAD_BASE_URL` stands in `https://antigravity.google/cli/install.sh`. The image check fails when the sign-in command of the new version prints no link.

## Go Toolchain

| Tool | Version | Location | Purpose |
|------|---------|----------|---------|
| Go | `1.26.0` | `go.mod` | Project Go version |
| Go (Dockerfile) | `1.26` | `Dockerfile` | Build image Go version |
| controller-gen | `v0.16.5` | `Makefile` (`CONTROLLER_GEN_VERSION`) | CRD and deepcopy code generation |
| golangci-lint | auto-detected | `ci/lint/run-lint.sh` (by Go version) | Go linter |
| envtest (K8s) | auto-detected | `ci/envtest/ensure-envtest.sh` (by `go.mod`) | Integration test K8s API server |

## Frontend (UI)

| Dependency | Version Range | Location |
|------------|--------------|----------|
| React | `^19.2.7` | `ui/package.json` |
| React DOM | `^19.2.7` | `ui/package.json` |
| React Router DOM | `^7.18.0` | `ui/package.json` |
| TanStack React Query | `^5.101.0` | `ui/package.json` |
| TypeScript | `^5.3.3` | `ui/package.json` |
| Webpack | `^5.90.1` | `ui/package.json` |
| Tailwind CSS | `^3.4.1` | `ui/package.json` |
| Vitest | `^4.1.8` | `ui/package.json` |

The UI uses pnpm as package manager. Run `cd ui && pnpm install` to install dependencies.

## Agent Image — Unpinned Runtime Tools

The following tools in `docker/kubeadp-agent/Dockerfile` are installed at their **latest version at build time** (not pinned). This is intentional as the kubeadp-agent is a development environment where users generally want current tools:

| Tool | Install Method | Version Behavior |
|------|---------------|-----------------|
| kubectl | `curl` from dl.k8s.io/release/stable.txt | Latest stable |
| helm | `get-helm-3` install script | Latest v3 |
| yq | GitHub `latest` release | Latest |
| GitHub CLI (gh) | apt repository (`stable main`) | Latest stable |
| golangci-lint | Install script from `master` | Latest |
| Node.js | nodesource `setup_22.x` | Latest 22.x LTS |
| npm | `npm install -g npm@latest` | Latest |
| gopls | `go install gopls@latest` | Latest |
| typescript-language-server | `npm install -g` | Latest |
| python-lsp-server (pylsp) | `pip install` | Latest |
| Google Cloud CLI | apt repository | Latest |
| AWS CLI v2 | Official installer | Latest |
| Docker CLI | apt repository | Latest stable |

> **Note**: Since the kubeadp-agent image is a development environment, unpinned tool versions are acceptable. The image is rebuilt periodically (weekly) and tested. If reproducibility is required, pin specific versions using build args.

## CI Workflow Dependencies

### GitHub Actions (`.github/workflows/build.yaml`)

| Action | Version | Purpose |
|--------|---------|---------|
| `actions/checkout` | `v7` | Code checkout |
| `pnpm/action-setup` | `v6` | pnpm setup for the UI build |
| `actions/setup-node` | `v7` | Node.js setup (version: `22`) |
| `docker/setup-qemu-action` | `v4` | Multi-arch build support |
| `docker/setup-buildx-action` | `v4` | Docker Buildx setup |
| `docker/login-action` | `v4` | Container registry login |
| `docker/build-push-action` | `v7` | Build and push images |

`.github/workflows/build-kubeadp-agent.yml` builds the agent image and pins `actions/checkout@v4` and `docker/login-action@v3`; it reads `OPENCODE_VERSION` from `agents/Makefile` and passes it as a build arg.

> **Note**: GitHub Actions use major version tags (e.g., `@v7`) which float to the latest minor/patch within that major. This is standard practice for GitHub Actions.

