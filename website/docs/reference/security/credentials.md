---
sidebar_position: 4
title: Credentials
description: Mounting secrets into Agents, Git authentication for private repositories, and how worker credentials are protected inside job sandboxes.
slug: /security/credentials
---

# Credentials

kubeadp mounts secrets with restrictive file permissions, supports both environment variable and file-based credential mounting, and authenticates Git over HTTPS with Secret references. Worker credentials (the API token) are generated per Agent and kept out of job sandboxes; agent-to-agent traffic uses per-principal mesh tokens rather than a shared credential.

- Secrets mounted with restrictive file permissions (default `0600`)
- Supports both environment variable and file-based credential mounting
- Git authentication via SecretRef (HTTPS)

## Git authentication for private repositories

When a Git context references a private repository, use `secretRef` to provide credentials. The Secret is referenced by the `git.secretRef.name` field in the context spec.

### HTTPS token authentication (recommended)

For most Git providers, create a Secret with `username` and `password` keys. The `password` field should contain a Personal Access Token (PAT), not your actual password.

**GitHub:**

```bash
kubectl create secret generic github-git-credentials \
  --from-literal=username=x-access-token \
  --from-literal=password=ghp_YourGitHubPAT
```

**GitLab:**

```bash
kubectl create secret generic gitlab-git-credentials \
  --from-literal=username=oauth2 \
  --from-literal=password=glpat-YourGitLabPAT
```

**Bitbucket:**

```bash
kubectl create secret generic bitbucket-git-credentials \
  --from-literal=username=x-token-auth \
  --from-literal=password=YourBitbucketAppPassword
```

**Azure DevOps:**

```bash
kubectl create secret generic azdo-git-credentials \
  --from-literal=username=pat \
  --from-literal=password=YourAzureDevOpsPAT
```

Then reference the Secret in your Git context:

```yaml
contexts:
  - name: private-source
    type: Git
    git:
      repository: https://github.com/org/private-repo.git
      ref: main
      secretRef:
        name: github-git-credentials
    mountPath: source
```

### Provider username reference

| Git Provider | Username | Token Type |
|-------------|----------|------------|
| GitHub | `x-access-token` | Personal Access Token (PAT) |
| GitLab | `oauth2` | Personal/Project/Group Access Token |
| Bitbucket | `x-token-auth` | App Password |
| Azure DevOps | (any non-empty string) | Personal Access Token (PAT) |

## Credential mounting options

```yaml
# Environment variable
credentials:
  - name: api-key
    secretRef:
      name: my-secrets
      key: api-key
    env: API_KEY

# File mount with restricted permissions
credentials:
  - name: ssh-key
    secretRef:
      name: ssh-keys
      key: id_rsa
    mountPath: /home/agent/.ssh/id_rsa
    fileMode: 0400
```

:::note
Credentials mounted as a file are shared with the job processes that run on the Agent when their path is outside the sandbox's private `HOME` and `/tmp`. List the mount directory in `worker.sandbox.roPaths` to expose it to jobs read-only, or keep it on a path jobs cannot reach. See [Job sandbox visibility](../agent-spec.md#job-sandbox-visibility).
:::

## Worker credentials

The controller creates one Secret per Agent, `<agent>-kubeadp`, owned by the Agent, with a single random key: `api-token`, the bearer token of the worker's `/api/v1` API. The Secret is generated once, owned by the Agent, and its token can be rotated with an annotation nonce.

- The server Pod mounts the key read-only at `/etc/kubeadp` (`KUBEADP_API_TOKEN_FILE`).
- Job Pods mount only the `api-token` key, read-only with mode 0400, at `/etc/kubeadp-client`, and pass it to the worker with `--token-file`. The token file never reaches job sandboxes.
- The controller and the kubeadp server read the token from the Secret to query job results and to proxy requests to the worker. The server adds the bearer header itself; the token is never forwarded to the browser, written to logs, events or status.
- Agents get no Kubernetes API rights.

The `api-token` authenticates the worker's `/api/v1` API. Agent-to-agent messaging does not use a shared secret: every principal carries its own mesh token instead. See [A2A policy](../a2apolicy.md) and [A2A messaging](../../guides/a2a-messaging.md).

### Mesh identity

Agent-to-agent traffic authenticates with per-principal `ServiceAccount` tokens (audience `kubeadp-mesh`), not with a shared group credential.

- Each Agent uses its own `ServiceAccount` token, projected into the server Pod at `/var/run/secrets/kubeadp/mesh/token` (`KUBEADP_A2A_SA_TOKEN_FILE`).
- Each Job gets a dedicated `ServiceAccount` named `kubeadp-job-<name>` and each AgentSession a `ServiceAccount` named `kubeadp-session-<name>`. Their tokens are bound to the object's lifetime: deleting the Job or Session deletes the `ServiceAccount` and its bound Secret, so online verifiers reject the token immediately and offline verification falls back to the bundle's revocation list.
- Job-submit Pods that run on an Agent present the same mesh token as their Agent; standalone template Pods have no Agent and receive neither the mesh token nor the operator URL.

Attempts to mint long-lived mesh credentials from the worker are not possible: tokens expire after 10 minutes and the daemon renews them through the operator's renew endpoint. The operator publishes the cluster's ServiceAccount signing keys (JWKS) in the policy bundle, so any peer verifies a mesh token offline without touching the Kubernetes API. In-cluster A2A traffic is plain HTTP by design; the mesh token authenticates the caller.

### Peer file reads

A worker job may read-only inspect the worktree of a peer job via `GET /api/v1/jobs/{job_id}/files`, `/cat`, and `/diff` (or the `peer_files` / `peer_cat` MCP tools). These routes additionally accept a valid mesh token when the A2A policy allows the `read-task` action between sender and target; the worker otherwise requires the operator `api-token` for `/api/v1` routes and refuses mesh tokens with `401`. Path traversal is rejected, responses are size-capped and secret-masked, every read is audit-logged without content, and the sandbox continues to deny direct disk access to sibling worktrees.

### Sandbox environment allow-list and deny-list

The sandbox of a worker job only passes through environment variables on its allow-list (`default_env_allow`: for example `PATH`, `HOME`, `A2A_*`, `KUBEADP_SANDBOX_HOME`; extra names come from `worker.sandbox.envAllow`). The operator secret variables (`KUBEADP_API_TOKEN*`, `KUBEADP_GIT_*`, `AGENT_ORCHESTRATE_TOKEN`, `*_TOKEN_FILE`, `*_ROOT_KEY_FILE`, and any variable whose value is the path of the token file) are hard-denied regardless of wildcard patterns or extra entries.

Git host credentials (`KUBEADP_GIT_TOKEN_<n>`, `KUBEADP_GIT_USERNAME_<n>`, `KUBEADP_GIT_CREDENTIALS`) therefore never reach a job; they exist once per Git host in the worker and repo-sync only. Before the fork release that introduced the deny-list the wildcard `KUBEADP_*` passed them to jobs: rotate any Git token an Agent held at that time.

### Secret masking

A secret file that the policy hides (the API token) is replaced inside the job's sandbox by `/dev/null` (gVisor and Kata/runc backends alike): `ls` shows a character device (1, 3), `test -r` says readable, and a read returns 0 bytes. That is the masking working, not an exposure; check the size or read the content to tell. Right before the job process starts, the sandbox verifies that no hidden file still returns data and refuses to start (exit 125) otherwise, so an unsupported runtime fails closed instead of running unprotected.
