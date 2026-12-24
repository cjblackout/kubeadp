# kubeadp Agent Developer Guide

This guide explains how to build custom agent images for kubeadp.

## Overview

kubeadp uses a **single-server pattern** for executing AI-powered jobs:

1. **Server Image** (`kubeadp-agent`): Runs the agent's persistent worker (`kubeadp-agent worker`) and bundles the `opencode` CLI engine under `/usr/local/bin`. This is the default server container for an Agent.
2. **Agent Image** (`spec.kubeadpImage`): The user's development environment, run as the Agent's server container. It must carry `kubeadp-agent`, `kubeadp-cli` and the engine CLI; build it `FROM` the `kubeadp-agent` image to keep them.

A Job runs as a job on the Agent's worker; there is no separate job image and no standalone runner.

This design keeps the AI tool (OpenCode) and the worker runtime bundled in one maintained image, while still allowing users to bring their own executor toolset.

## Architecture

```
┌─────────────────────────────────────────────────────┐
│                      Agent Deployment                │
├─────────────────────────────────────────────────────┤
│  Init Containers (system image, except repo-sync):   │
│  - context-init: writes ConfigMap contexts           │
│  - url-fetch-N:  downloads URL contexts              │
│  - repo-sync:    clones Git contexts (--once)        │
│  - plugin-init:  installs OpenCode plugins (npm)     │
│                                                       │
│  Server Container: kubeadpImage (default kubeadp-agent)│
│  - runs `kubeadp-agent worker`                       │
│  - kubeadp-agent, kubeadp-cli and engines in /usr/local/bin │
│                                                       │
│  Sidecar: repo-sync (keeps Git contexts current, --loop)  │
└─────────────────────────────────────────────────────┘
```

### Design Philosophy

| Concept | Description |
|---------|-------------|
| **Bundled Engine** | The `kubeadp-agent` image bundles `kubeadp-agent`, `kubeadp-cli` and the engine CLIs |
| **Custom Executors** | Users can still provide their own execution environment via `kubeadpImage` |
| **Single Server Image** | No separate opencode/attach init container images to maintain |

## Image Types

| Image | Purpose | Container Type |
|-------|---------|----------------|
| `kubeadp-agent` | Runs `kubeadp-agent worker`; bundles engine CLIs | Server (default) |
| `echo` | Minimal test image | Testing |

## Agent Image Contents

The `kubeadp-agent` image provides the agent runtime (see `docker/kubeadp-agent/Dockerfile`):

### Runtime
| Tool | Description |
|------|-------------|
| `kubeadp-agent`, `kubeadp-cli` | The agent worker/orchestrator and its CLI |
| `opencode` | The OpenCode engine |
| `claude-code` | The Claude Code engine, with its Node.js runtime |
| `agy` | The Antigravity engine |
| `ttyd` | Web terminal |
| `tini` | PID 1 |

### System Tools
| Tool | Description |
|------|-------------|
| git, git-lfs | Version control |
| curl | Data transfer |
| openssh-client | SSH client |
| gcc, libc6-dev | C toolchain and headers |
| make | Build automation |
| pkg-config, patch, rsync, less, procps | Utilities |

### Language Toolchains
Go, Rust, Python and Node.js are not baked into the image; they are provided by the optional tools volume mounted at `/opt/tools` when configured. The same applies to `jq`.

### Shell & Compatibility
- **bash** as default shell
- **OpenShift compatible**: Works with arbitrary UIDs (runs as uid/gid 1000)

## Building Images

### Prerequisites

- Docker or Podman installed
- (Optional) Docker buildx for multi-arch builds

### Build Commands

From the `agents/` directory:

```bash
# Build an agent image
make AGENT=<name> build

# Multi-arch build and push
make AGENT=<name> buildx
```

From the project root:

```bash
# Same commands via project Makefile
make agent-build AGENT=<name>
```

The `kubeadp-agent` server image is built separately (context is the repo root):

```bash
docker build -f docker/kubeadp-agent/Dockerfile --build-arg BUILD_SHA=$(git rev-parse HEAD) -t kubeadp-agent .
```

### Image Naming

Default: `ghcr.io/<org>/kubeadp-<name>:<version>`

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

## Creating a Custom Agent Image

If the default `kubeadp-agent` image doesn't meet your needs, build your own image `FROM` it so it still carries `kubeadp-agent`, `kubeadp-cli` and the engine CLIs, and reference it with `spec.kubeadpImage`.

### Step 1: Create Image Directory

```bash
mkdir agents/my-executor
```

### Step 2: Create Dockerfile

```dockerfile
# My Custom Agent Image
FROM ghcr.io/cjblackout/kubeadp-agent:latest

# Install your tools
USER root
RUN apt-get update && apt-get install -y --no-install-recommends \
    git \
    curl \
    your-custom-tools \
    && rm -rf /var/lib/apt/lists/*

# OpenShift compatibility: use /tmp as HOME for arbitrary UIDs
ENV HOME="/tmp"
ENV SHELL="/bin/bash"

USER 1000:0
WORKDIR /workspace
```

### Step 3: Build and Test

```bash
# Build
make AGENT=my-executor build

# Test locally that the worker binary is present
docker run --rm ghcr.io/cjblackout/kubeadp-my-executor:latest \
  sh -c 'command -v kubeadp-agent && command -v opencode'
```

## Agent Image Requirements

Every agent image should follow these conventions:

1. **Work in `/workspace` directory**: All context files are mounted here
2. **Carry the runtime**: `kubeadp-agent`, `kubeadp-cli` and the engine CLI must be on the `PATH` (building `FROM` `kubeadp-agent` guarantees this)
3. **Output to stdout/stderr**: Results are captured as the Job log
4. **OpenShift compatible**: Use /tmp as HOME to support arbitrary UIDs

## Environment Variables

### Set by Agent Image

| Variable | Value | Description |
|----------|-------|-------------|
| `WORKSPACE_DIR` | `/workspace` | Workspace directory path |
| `HOME` | `/tmp` | Home directory (OpenShift compatible) |
| `GOPATH` | `/tmp/.go` | Go workspace |
| `GOMODCACHE` | `/tmp/.gomodcache` | Go module cache |

### AI Provider Credentials

Configure via the Agent `credentials` field:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: my-agent
spec:
  # The server container runs spec.kubeadpImage (default: the pinned kubeadp-agent image);
  # set kubeadpImage to run a custom kubeadp-agent-style worker image instead.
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

If the `kubeadp-agent` image doesn't include a tool you need:

### Option 1: Build a Custom Image

```dockerfile
FROM ghcr.io/cjblackout/kubeadp-agent:latest

# Add additional tools
USER root
RUN apt-get update && apt-get install -y postgresql-client \
    && rm -rf /var/lib/apt/lists/*
USER 1000:0
```

### Option 2: Contribute to Agent Image

If the tool is generally useful, consider adding it to `docker/kubeadp-agent/Dockerfile` and submitting a PR.

## Security Best Practices

1. **Run as non-root**: Use UID 1000 or support arbitrary UIDs
2. **Minimize packages**: Only install what you need
3. **Use specific versions**: Pin tool versions for reproducibility
4. **Credential handling**: Never bake credentials into images; use Kubernetes secrets
5. **OpenShift compatible**: Use /tmp for HOME and cache directories

## Troubleshooting

### Worker fails to start

Check that:
- The workspace directory is writable
- Required environment variables (API keys) are set
- The image carries `kubeadp-agent` and the engine CLI on the `PATH`

### Permission denied errors

If running on OpenShift or with arbitrary UIDs:
- Ensure HOME is set to /tmp
- Use chmod 777 for directories that need to be writable
- Don't rely on specific user IDs

### Missing tools

If a tool is missing:
1. Check if it's in the `kubeadp-agent` image
2. Build a custom image `FROM` `kubeadp-agent` with the tools you need
3. Consider contributing to the `kubeadp-agent` image if generally useful

## Image Size Reference

| Image | Approximate Size | Description |
|-------|-----------------|-------------|
| `kubeadp-agent` | ~2-3 GB | Server image (worker + bundled engine CLIs) |

The larger size of `kubeadp-agent` is a trade-off for having a comprehensive runtime (worker engine + engine CLIs) and development environment similar to GitHub Actions runners.
