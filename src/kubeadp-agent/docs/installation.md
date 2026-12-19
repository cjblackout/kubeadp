# Installation

This document specifies build requirements, container image composition, Kubernetes deployment manifests, and agent authentication procedures for kubeadp-cli.

## Contents
- [Requirements](#requirements)
- [Source Build](#source-build)
- [Container Image](#container-image)
- [Kubernetes Deployment](#kubernetes-deployment)
- [antigravity Authentication](#antigravity-authentication)
- [Client Installation](#client-installation)
- [Upgrade Procedures](#upgrade-procedures)

## Requirements

- **Toolchain**: Rust stable compiler (edition 2021) and Cargo.
- **System libraries**: C compiler (`cc`), `pkg-config`, and `libsqlite3` development headers.
- **Runtime platform**: Linux x86_64 with `procfs` (`/proc/<pid>/stat`, `/proc/<pid>/cmdline`) and `prctl(PR_SET_CHILD_SUBREAPER)` support.
- **External tools**: Git 2.30+, an engine executable (the default job engine is `antigravity`), and optional `hindsight` CLI.

## Source Build

Build the release artifacts for the package:

```bash
# Build CLI client shim and server daemon
cargo build --release --manifest-path src/kubeadp-agent/Cargo.toml
```

Compiled binaries:
- Client: `src/kubeadp-agent/target/release/kubeadp-cli`
- Server: `src/kubeadp-agent/target/release/kubeadp-agent`

## Container Image

The server container is defined in `docker/kubeadp-agent/Dockerfile` and published as `ghcr.io/cjblackout/kubeadp-agent:<TAG>`.

Contents:
- Base system: Debian/Ubuntu Linux containing `git`, `curl`, `ca-certificates`, `procps`, `gcc`, and `libc6-dev`.
- Engine binaries: `agy` installed at `/usr/local/libexec/agy`.
- Server binary: `kubeadp-agent` placed at `/usr/local/bin/kubeadp-agent`.
- Shared tools: Mounted at runtime from `ghcr.io/cjblackout/kubeadp/modules:<TAG>` into `/opt/tools`.

## Kubernetes Deployment

The operator generates the worker Deployment for an Agent; for a hand-written manifest use the shape below.

Key manifest specifications:
- **Runtime class**: a sandboxing runtime class such as `kata` or `gvisor` where available.
- **Security context**: `runAsUser: 1000`, `runAsGroup: 1000`, `fsGroup: 1000`.
- **Termination grace**: `terminationGracePeriodSeconds: 60` (allows `AGENT_RUN_SHUTDOWN_GRACE` job drain).
- **Resources**: CPU request 250m, limit 3; memory request 512Mi, limit 4Gi.
- **Volumes**:
  - A 5Gi RWO volume mounted at `/home/agent`.
  - A 50Gi RWO volume mounted at `/workspace`.
  - `tools`: Read-only OCI image volume mounted at `/opt/tools`.
- **repo-sync sidecar**:
  - Repositories synced from GitHub into `/workspace/.roots/<project>` with symlinks to `/workspace/<project>`.
  - Credentials: a secret with a read-only token (Git push is prohibited).
- **Network policy**: a NetworkPolicy restricts ingress on port 8002 to the orchestrator pod (label and ServiceAccount); the worker API is independently authenticated (operator bearer or jobset identity on /api/v1, jobset secret + proof on A2A).

## antigravity Authentication

The default job engine `antigravity` requires OAuth credentials stored under `/home/agent/.gemini/antigravity-cli`.

### Interactive OAuth Flow
1. Start authentication:
   ```bash
   kubeadp-cli worker --remote <REMOTE> auth
   ```
   The command queries `GET /api/v1/auth/status`. If unauthenticated, it invokes `POST /api/v1/auth` and outputs the OAuth login URL.
2. Complete verification:
   Visit the URL in a browser, grant permissions, and copy the authorization code.
3. Submit verification code:
   Enter the code into stdin when prompted, or pass directly:
   ```bash
   kubeadp-cli worker --remote <REMOTE> auth --code <AUTHORIZATION_CODE>
   ```
   The client relays the code via `POST /api/v1/auth/code`, and `antigravity` writes credential files directly to the server home volume.

### Flow Management
- **Reset parked flow**: If an auth flow is abandoned, clear the server slot by calling the worker's `POST /api/v1/auth/cancel` endpoint (the `kubeadp-cli` surface has no cancel verb for the worker auth flow).
- **Automated setup**: Ensure directories exist and extract secret tokens from server environment:
  ```bash
  kubeadp-cli worker --remote <REMOTE> init --from-env SECRET_KEY --to /home/agent/.secrets/key.txt
  ```

## Client Installation

Copy the compiled `kubeadp-cli` binary to a path in `$PATH`:

```bash
install -m 0755 src/kubeadp-agent/target/release/kubeadp-cli /usr/local/bin/kubeadp-cli
```

Ensure `AGENT_RUN_REMOTE` points to the cluster service or gateway ingress URL.

## Upgrade Procedures

1. Build and publish a new container image via CI workflow `.github/workflows/build-kubeadp-agent.yml`.
2. Update the image tag in the worker manifest.
3. Apply the manifest through GitOps reconciliation. The Deployment uses `strategy: Recreate` due to RWO volume attachments.
4. Update local client binaries if command arguments or wire schemas have changed.
