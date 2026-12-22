# kubeadp Agent Developer Guide

This guide explains how to build custom agent images for kubeadp.

## Overview

kubeadp uses a **single-server pattern** for executing AI-powered jobs:

1. **Server Image** (`kubeadp-agent`): Runs the agent's persistent worker (`kubeadp-agent worker`) and bundles the `opencode` CLI engine under `/usr/local/bin`. This is the default server container for an Agent.
2. **Kubeadp Init Container** (`kubeadpImage`, only when an explicit `kubeadpImage` is set): Copies `kubeadp-agent`, `kubeadp-cli` and `opencode` to the shared `/tools` volume.
3. **Agent Image** (Worker Container when `kubeadpImage` is explicitly set, or the standalone opencode runner in ephemeral template-based Job Pods): The user's development environment.

This design keeps the AI tool (OpenCode) and the worker runtime bundled in one maintained image, while still allowing users to bring their own executor toolset.

## Architecture

```
┌─────────────────────────────────────────────────────────────┐
│                      Agent Deployment                        │
├─────────────────────────────────────────────────────────────┤
│  Server Container: kubeadp-agent worker                      │
│  ┌───────────────────────────────────────────────────────┐  │
│  │  Image: kubeadp-agent (default)                       │  │
│  │  - kubeadp-agent binary (worker)                      │  │
│  │  - Bundled opencode CLI at /usr/local/bin/opencode    │  │
│  └───────────────────────────────────────────────────────┘  │
│                                                             │
│  (explicit kubeadpImage only)                              │
│  Init Container: kubeadp-init ──► /tools volume             │
│  ┌───────────────────────────────────────────────────────┐  │
│  │  Image: kubeadpImage                                  │  │
│  │  - copies kubeadp-agent, kubeadp-cli, opencode → /tools │  │
│  └───────────────────────────────────────────────────────┘  │
│                                                             │
│  Main Container: kubeadpImage                              │
│  ┌───────────────────────────────────────────────────────┐  │
│  │  Runs: /tools/kubeadp-agent worker                    │  │
│  └───────────────────────────────────────────────────────┘  │
└─────────────────────────────────────────────────────────────┘
```

### Design Philosophy

| Concept | Description |
|---------|-------------|
| **Bundled Engine** | The `kubeadp-agent` image bundles `kubeadp-agent`, `kubeadp-cli` and the `opencode` CLI |
| **Custom Executors** | Users can still provide their own execution environments via `kubeadpImage` |
| **Single Server Image** | No separate opencode/attach init container images to maintain |

## Image Types

| Image | Purpose | Container Type |
|-------|---------|----------------|
| `kubeadp-agent` | Runs `kubeadp-agent worker`; bundles opencode CLI | Server (default) / Init (explicit executor) |
| `kubeadp-agent` | Universal development environment | Worker (Executor) |
| `echo` | Minimal test image | Testing |

## Agent Image Contents

The universal kubeadp-agent image (`kubeadp-agent`) provides a comprehensive development environment:

### Languages & Runtimes
| Tool | Version | Description |
|------|---------|-------------|
| Go | 1.25.5 | Go programming language |
| Node.js | 22.x LTS | JavaScript runtime |
| Python | 3.x | Python interpreter + pip + venv |
| golangci-lint | latest | Go linter |

### Cloud & Kubernetes Tools
| Tool | Description |
|------|-------------|
| kubectl | Kubernetes CLI |
| helm | Kubernetes package manager |
| gcloud | Google Cloud CLI |
| aws | AWS CLI v2 |
| docker | Docker CLI (for DinD scenarios) |

### Development Tools
| Tool | Description |
|------|-------------|
| git | Version control |
| gh | GitHub CLI |
| make | Build automation |
| gcc, g++ | C/C++ compilers |
| jq | JSON processor |
| yq | YAML processor |
| vim, nano | Text editors |
| tree, htop | Utilities |

### Shell & Compatibility
- **zsh** as default shell
- **OpenShift compatible**: Works with arbitrary UIDs (uses /tmp as HOME)

## Building Images

### Prerequisites

- Docker or Podman installed
- (Optional) Docker buildx for multi-arch builds

### Build Commands

From the `agents/` directory:

```bash
# Build kubeadp-agent image (executor)
make AGENT=kubeadp-agent build

# Multi-arch build and push
make AGENT=kubeadp-agent buildx
```

From the project root:

```bash
# Same commands via project Makefile
make agent-build AGENT=kubeadp-agent
```

The `kubeadp-agent` server image is built separately (context is the repo root):

```bash
docker build -f docker/kubeadp-agent/Dockerfile --build-arg BUILD_SHA=$(git rev-parse HEAD) -t kubeadp-agent .
```

### Image Naming

Default: `ghcr.io/cjblackout/kubeadp-<name>:latest`

Customize with variables:

| Variable | Default | Description |
|----------|---------|-------------|
| `IMG_REGISTRY` | `ghcr.io` | Container registry |
| `IMG_ORG` | `kubeadp` | Registry organization |
| `VERSION` | `latest` | Image tag |

Example:
```bash
make AGENT=kubeadp-agent build IMG_REGISTRY=docker.io IMG_ORG=myorg VERSION=v1.0.0
# Builds: docker.io/myorg/kubeadp-agent:v1.0.0
```

## Creating a Custom Executor

If the default `kubeadp-agent` image doesn't meet your needs, you can create a custom agent image.

### Step 1: Create Executor Directory

```bash
mkdir agents/my-executor
```

### Step 2: Create Dockerfile

```dockerfile
# My Custom Agent Image
FROM debian:bookworm-slim

# Install your tools
RUN apt-get update && apt-get install -y --no-install-recommends \
    git \
    curl \
    your-custom-tools \
    && rm -rf /var/lib/apt/lists/*

# OpenShift compatibility: use /tmp as HOME for arbitrary UIDs
ENV HOME="/tmp"
ENV SHELL="/bin/bash"

# Create workspace directory
ARG WORKSPACE_DIR=/workspace
ENV WORKSPACE_DIR=${WORKSPACE_DIR}
RUN mkdir -p ${WORKSPACE_DIR} && chmod 777 ${WORKSPACE_DIR}

# Run as non-root
USER 1000:0

WORKDIR ${WORKSPACE_DIR}

CMD ["/bin/bash"]
```

### Step 3: Build and Test

```bash
# Build
make AGENT=my-executor build

# Test locally (simulating the init container pattern)
docker run --rm \
  -v /tmp/tools:/tools \
  -v /tmp/job.md:/workspace/job.md:ro \
  -e PATH="/tools:$PATH" \
  ghcr.io/cjblackout/kubeadp-my-executor:latest \
  /tools/opencode run "$(cat /workspace/job.md)"
```

## Agent Image Requirements

Every agent image should follow these conventions:

1. **Work in `/workspace` directory**: All context files are mounted here
2. **Support `/tools` volume mount**: `kubeadp-agent`, `kubeadp-cli` and `opencode` binaries are injected here when an explicit `kubeadpImage` is used
3. **Output to stdout/stderr**: Results are captured as Job logs
4. **Exit with appropriate code**: 0 for success, non-zero for failure
5. **OpenShift compatible**: Use /tmp as HOME to support arbitrary UIDs

## Environment Variables

### Set by Agent Image

| Variable | Value | Description |
|----------|-------|-------------|
| `WORKSPACE_DIR` | `/workspace` | Workspace directory path |
| `HOME` | `/tmp` | Home directory (OpenShift compatible) |
| `GOPATH` | `/tmp/.go` | Go workspace |
| `GOMODCACHE` | `/tmp/.gomodcache` | Go module cache |

### Set by Controller

| Variable | Description |
|----------|-------------|
| `JOB_NAME` | Name of the Job CR |
| `JOB_NAMESPACE` | Namespace of the Job CR |

### AI Provider Credentials

Configure via the Agent `credentials` field:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: my-agent
spec:
  # The server container runs kubeadpImage (default: the pinned kubeadp-agent image);
  # set kubeadpImage to run a kubeadp-agent-style worker container instead.
  credentials:
    - name: api-key
      secretRef:
        name: ai-credentials
        key: api-key
      env: ANTHROPIC_API_KEY
    - name: github-token
      secretRef:
        name: github-credentials
        key: token
      env: GITHUB_TOKEN
```

## Extending the Agent Image

If the kubeadp-agent image doesn't include a tool you need:

### Option 1: Create Custom Executor

```dockerfile
FROM ghcr.io/cjblackout/kubeadp-agent:latest

# Add additional tools
USER root
RUN apt-get update && apt-get install -y postgresql-client \
    && rm -rf /var/lib/apt/lists/*
USER 1000:0
```

### Option 2: Contribute to Agent Image

If the tool is generally useful, consider adding it to `kubeadp-agent/Dockerfile` and submitting a PR.

## Security Best Practices

1. **Run as non-root**: Use UID 1000 or support arbitrary UIDs
2. **Minimize packages**: Only install what you need
3. **Use specific versions**: Pin tool versions for reproducibility
4. **Credential handling**: Never bake credentials into images; use Kubernetes secrets
5. **OpenShift compatible**: Use /tmp for HOME and cache directories

## Troubleshooting

### Executor fails to start

Check that:
- The workspace directory is writable
- Required environment variables (API keys) are set
- The /tools volume is properly mounted

### Permission denied errors

If running on OpenShift or with arbitrary UIDs:
- Ensure HOME is set to /tmp
- Use chmod 777 for directories that need to be writable
- Don't rely on specific user IDs

### Missing tools

If a tool is missing:
1. Check if it's in the kubeadp-agent image
2. Create a custom executor with the tools you need
3. Consider contributing to the kubeadp-agent image if generally useful

## Image Size Reference

| Image | Approximate Size | Description |
|-------|-----------------|-------------|
| `kubeadp-agent` | ~2-3 GB | Server image (worker + bundled opencode CLI) |
| `kubeadp-agent` | ~2-3 GB | Full development environment |

The larger size of `kubeadp-agent` and `kubeadp-agent` is a trade-off for having a comprehensive runtime (worker engine + opencode CLI) and development environment similar to GitHub Actions runners.
