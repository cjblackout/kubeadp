# Security

This document specifies the security boundaries, network access controls, credential handling, process isolation, and hardening measures for kubeadp-cli.

## Trust Model

The `kubeadp-agent` server executes arbitrary code and terminal commands inside local Git worktrees via the `antigravity` agent running with `--dangerously-skip-permissions`. Callers with access to the API possess full execution privileges within the container environment.

## Authentication and Network Exposure

The HTTP API server is independently authenticated at the application layer: the operator bearer token or the jobset identity on the `/api/v1` route group, and the jobset secret + proof on the A2A routes. Network policy back this up, they are not the only gate.

- **Bearer token (mandatory by default)**: Servers refuse to start without a bearer token (`KUBEADP_API_TOKEN_FILE` / `AGENT_ORCHESTRATE_TOKEN_FILE`) unless `KUBEADP_API_ALLOW_UNAUTHENTICATED` (`api_allow_unauthenticated`) is explicitly enabled. When configured, every `/api/v1/*` and `/metrics` route requires `Authorization: Bearer <token>` (or jobset identity headers `X-Jobset-Id`, `X-Jobset-Secret`, `X-Agent-Id`, `X-Agent-Proof` on allowed job-control routes), enforced once by `BearerAuthLayer`. Comparison is constant-time over SHA-256 digests and repeated failures are throttled per peer (`429 rate_limited` with `Retry-After`). `/healthz` and `/readyz` are never gated.
- **Network exposure**: Plaintext HTTP on port 8002. Not exposed to the LAN or public internet.
- **Cluster network policy**: Ingress to port 8002 is restricted by `CiliumNetworkPolicy` (an ingress policy) exclusively to the orchestrator pods (matched by label and ServiceAccount). The API layer itself is independently authenticated: the operator bearer token or the jobset identity on `/api/v1`, and the jobset secret + proof on the A2A routes. There is no gateway route.
- **Internal isolation**: Untrusted agent pods cannot access port 8002.

## Remote Control Daemon Exposure

The `remote-control` subcommand group controls the background daemon of the server's `antigravity` installation (`agy remote-control serve`). When active, this daemon exposes the host machine's `antigravity` instance—which runs with permissions auto-approved—to anyone logged in to the associated Google account on Antigravity (`https://antigravity.google.com`).

Enabling remote control is gated by the `AGENT_RUN_REMOTE_CONTROL` environment variable on the server. `POST /api/v1/remote-control/enable` (`kubeadp-cli worker --remote <REMOTE> remote-control enable`) is refused with HTTP 403 (`remote_control_disabled`) unless `AGENT_RUN_REMOTE_CONTROL` is explicitly set to `1` or `true` (case-insensitive). The `disable` and `status` operations remain available without the gate.

## Credential Handling

- **antigravity OAuth state**: Stored under `/home/agent/.gemini/antigravity-cli` on the persistent home volume. The client never transmits credential tokens over the HTTP API during `kubeadp-cli worker auth`; `antigravity` directly writes tokens to the server's filesystem upon receiving the authorization code.
- **Git credentials**: Read-only GitHub PAT supplied via the `GH_TOKEN` environment variable from Kubernetes secret `gh-kubeadp-token`. Git operations can clone and fetch from repositories but cannot push commits or create remote branches.
- **Environment extraction**: `kubeadp-cli worker --remote <REMOTE> init --from-env <VAR> --to <PATH>` extracts designated environment variables to disk with strict `0600` permissions.

## Isolation Mechanisms

- **Worktree isolation**: Each job operates within an independent Git worktree. Jobs cannot write to or mutate the primary project repository checkouts under `/workspace/<project>`.
- **Process groups**: Every agent process tree is launched in a new session via `setsid()`, isolating signals from the server daemon and other jobs.
- **Sandbox execution (`sandbox-exec`)**: Every engine process runs inside `kubeadp-agent sandbox-exec` with auto-detected backend (`gvisor` unprivileged namespaces, `kata` Landlock ABI >= 6 + subreaper, or `runc` probe-driven). Environment variables are filtered by `env_allow` and hard-denied by `is_env_denied` (`KUBEADP_API_TOKEN*`, `KUBEADP_JOBSET_ROOT_KEY*`, `KUBEADP_GIT_*`, `*_TOKEN_FILE`, `*_ROOT_KEY_FILE`). Secret files (bearer token, jobset root key) are hidden via `/dev/null` bind mounts (gVisor) or entry-by-entry Landlock exclusion (Kata/runc), verified fail-closed before `exec` by `verify_hidden_paths` (exit 125 on any readable byte). Jobset credentials travel over fd 3 into a `0400` file in private tmp.
- **Container boundary**: The server pod runs inside a hardware-isolated Kata Virtual Machine (`runtimeClassName: kata`), providing a kernel boundary between host and agent execution.

## Input Validation and Logs

- **Argument validation**: The server caps prompt arguments at 100,000 bytes (`PROMPT_ARGV_MAX_BYTES`) to prevent Linux `execve` `E2BIG` buffer overflow errors.
- **Path traversal prevention**: Path arguments for `discard`, `files`, and `cat` reject absolute paths, empty components, and directory escaping sequences (`..`).
- **Unvalidated parameters**: `init --from-env`/`--to` accept any environment variable name and any destination path, and `start`'s `project` is not restricted to a single path component under `workspace_root` (see limitations 9 and 10).
- **Log sanitization**: Logs in `<state_root>/logs/` capture raw process output, which may include source code and build output. Proxy credentials are automatically redacted in outputs.

## Hardening Recommendations

The following practices are recommended to mitigate risk:
1. Retain strict Kubernetes network policies blocking lateral access from other namespace workloads.
2. Maintain read-only GitHub token scopes on the server deployment.
3. Keep Kata VM isolation active to mitigate container escape risks from arbitrary code execution.
4. Periodically purge old log files containing sensitive code excerpts using `kubeadp-cli worker --remote <REMOTE> gc --purge-logs`.
