# GHCR (GitHub Container Registry) Setup for GitHub Actions

## Overview

kubeadp uses GitHub Container Registry (ghcr.io) for all container images and Helm charts.
GitHub Actions authenticates automatically using `GITHUB_TOKEN` — no external secrets needed.

## Repositories

Images are published under the repository owner's namespace (`ghcr.io/<owner>/`; this fork: `ghcr.io/cjblackout/`):

| Image | Description |
|-------|-------------|
| `ghcr.io/<owner>/kubeadp` | Operator binary: controller, server (UI + REST), job-submit, git-init, context-init |
| `ghcr.io/<owner>/kubeadp-agent` | Agent server image: kubeadp-agent worker + bundled opencode CLI |
| `ghcr.io/<owner>/kubeadp-devbox` | Universal development environment |
| `ghcr.io/<owner>/helm-charts/kubeadp` | Helm chart (OCI) |

## GitHub Actions Authentication

CI workflows use the built-in `GITHUB_TOKEN` — no manual secret setup required:

```yaml
- name: Login to GHCR
  uses: docker/login-action@v4
  with:
    registry: ghcr.io
    username: ${{ github.actor }}
    password: ${{ secrets.GITHUB_TOKEN }}
```

Jobs that push images need these permissions:

```yaml
permissions:
  contents: read
  packages: write
```

## Ensure Packages Are Public

After the first push, go to the GitHub org → **Packages** and set each package's visibility to **Public**.
This allows anonymous pulls without authentication (important for Kubernetes clusters).

## Helm OCI Registry

```bash
# Login (for manual push)
echo "$GITHUB_TOKEN" | helm registry login ghcr.io -u USERNAME --password-stdin

# Pull chart
helm pull oci://ghcr.io/<owner>/helm-charts/kubeadp --version <version>

# Install from OCI
helm install kubeadp oci://ghcr.io/<owner>/helm-charts/kubeadp \
  --namespace kubeopencode-system --create-namespace
```
