---
title: Security model
description: Authentication, per-Agent credentials, authorization, Git secrets, and sandbox isolation in kubeadp.
---

kubeadp enforces default-deny authorization on its REST API, gives every Agent its own API token, and isolates Jobs and Sessions inside OS sandboxes. Engine keys belong on the Agent or Template, and runs never talk directly to another Agent pod.

## Callers and credentials

| Caller | Target | Credential | Allowed endpoints |
| --- | --- | --- | --- |
| Controller / kubeadp server | Agent `/api/v1/*` and `/api/v1/a2a/deliver` | That Agent's `<agent>-kubeadp` Secret (`api-token`) | All operator routes on that Agent only (token of Agent A returns `401` on Agent B). |
| Run (Session or Job) | kubeadp server `POST /api/v1/namespaces/{ns}/jobs` | Projected ServiceAccount token (`kubeadp-mesh` audience, pod-bound) | Create Jobs in its own namespace, impersonating the run ServiceAccount. |
| Run (Session or Job) | kubeadp server `/api/v1/*` | The run's own ServiceAccount token (audience `kubeadp-server`), delivered by the daemon into the run's private directory | Every route the run's ServiceAccount is authorized for, via `SubjectAccessReview`. |
| Run (Session or Job) | kubeadp server `/api/v1/a2a/v1/{directory,messages,read,audit}` | Projected `kubeadp-mesh` token (pod-bound) | Agent-to-agent messaging routes allowed by `A2APolicy`. |
| Run (Session or Job) | Own Agent HTTP listener (`127.0.0.1`) | None | Refused (`401`). Run hooks and MCP tools use the Unix delivery socket. |
| User / `kubeadp-cli` | kubeadp server `/api/v1/*` | Kubernetes bearer token or OIDC session cookie + CSRF header | Routes authorized by Kubernetes `SubjectAccessReview`. |
| Probes | Agent `/healthz`, `/readyz` | None | Liveness and readiness only. |

There is no shared Team API token Secret; cross-Agent calls pass through the kubeadp server using each Agent's individual token.

## REST API authorization

Every REST route maps to a single rule specifying a `kubeadp.io` resource, verb, and optional subresource (such as `jobs/kill` or `agents/worker/models`). Any route without a rule is denied by default. The server verifies callers with Kubernetes `SubjectAccessReview` and acts with impersonation.

Users authenticate with Kubernetes bearer tokens verified via `TokenReview`, or with **OIDC** (when `server.auth.oidc` is enabled) using mandatory `oidc:` name prefixes, HttpOnly session cookies, and CSRF header protection on writes. The plain review runs first; a token it does not accept is reviewed once more with audience `kubeadp-server` and admitted only if that review reports exactly that audience. Tokens of that audience come from two sources: the token the controller projects into every Agent pod for the control plane, and the token the controller issues for each run's own ServiceAccount — a `TokenRequest` with the single `kubeadp-server` audience, which the chart's admission policy allows only for the controller's ServiceAccount and only for `kubeadp-session-*` and `kubeadp-job-*` ServiceAccounts. Tokens of any other audience (such as `kubeadp-mesh`) stay refused.

## Git, engine, and per-run credentials

- Git repository Secrets (`username`/`password` or `ssh-privatekey`) are read by `repo-sync` and the worker for HTTPS fetches. They are never added to the sandbox environment allow-list, and inline credentials in HTTP(S) Git URLs are rejected.
- Engine sign-in and provider keys live on `Agent.spec.credentials` (or `AgentTemplate.spec.credentials`).
- Per-run `credentials` on `Project`, `AgentSession`, `Job`, and `CronJob` are delivered over a private per-run `tmpfs` (`0700`/`0600`) and refreshed when the Secret changes without restarting the pod.

## Run isolation

Every Job, and every Session unless its sandbox is turned off, executes with a private `/tmp` and its own `HOME` directory inside an OS sandbox. Only controller-created mounts and explicitly granted paths or environment variables are visible inside the sandbox. The Agent's `MountsVisible` condition flags any extra mount or environment variable hidden by the sandbox.

In the opt-in `relay` network mode, the run's egress goes through a filtered proxy: the proxy runs in its own child process in the Agent pod's network namespace (not inside any run namespace), refuses loopback and link-local destinations, holds no run credential or secret, and dies with the launcher that started it. A failed proxy aborts the launch. Helper processes a run spawns (such as `git` in a worktree) are given a policy without the run's message-socket or per-run credentials folders, so a job that ends while a helper runs cannot fail the helper with a vanished mount. Leftover per-run message-socket folders are swept by the daemon at startup and periodically, and the folder of a running job or session is never removed.

## Share links

Enabled `AgentSession` share links serve `/s/{token}` outside the authentication middleware. They default to `readOnly: true` and support `expiresAt` and `allowedIPs`. See [Share links](../user-guide/share-links.md).

## Related pages

- [Sign-in](../operator-guide/sign-in.md) — configure bearer token or OIDC authentication.
- [Permissions](../operator-guide/permissions.md) — set up least-privilege roles and run ServiceAccounts.
- [Sandbox and pod security](../operator-guide/sandbox-and-pod-security.md) — configure OS sandboxes and mount visibility.
- [REST API reference](../reference/rest-api.md) — generated list of routes and required permissions.
