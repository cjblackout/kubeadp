---
title: Skills, MCP servers, and credentials
description: Add reusable skills, MCP servers, and per-run credentials to Projects, Agents, Jobs, and Sessions.
---

Skills, MCP servers, and credentials extend what an Agent can do during a run without baking tools or secrets into the container image. Define them on a **Project** (or **Template**) when every attached Agent should share them, or set them on an individual **Job** or **Session**; a same-named entry on the narrower scope wins. If you configure none, runs have only the engine's built-in tools and the Agent's own credentials.

## Where it is set and who may do it

| Item | Where it is set | Who may set or edit it |
| --- | --- | --- |
| Skills (`spec.skills`) | **Project**, **Job**, or **Session** (narrower scope wins by `name`) | Users with `create`/`update` on that resource |
| Local npm MCP servers (`spec.mcpServers`) | **Project**, **Job**, or **Session** | Users with `create`/`update` on that resource |
| Remote MCP servers (OpenCode `mcp`) | **Agent** (`spec.config`) | Operators with `create`/`update` on `agents` |
| Per-run credentials (`spec.credentials`) | **Project**, **Job**, **Session**, or **Cron Job** template | Users with write access to that resource **and** `get` on the referenced Secret |
| Engine sign-in and provider keys | **Agent** (`spec.credentials`) or **Auth** tab | Operators with `create`/`update` on `agents` |

## Skills

A skill is a folder containing a `SKILL.md` file (Markdown with YAML frontmatter). Reference a Git repository containing skill folders under `spec.skills`:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: web-app
  namespace: demo
spec:
  skills:
    - name: team-skills
      git:
        repository: https://example.org/org/skills.git
        ref: main
        path: skills/
        names:
          - api-review
          - release-check
```

| Field | Default | When to change it |
| --- | --- | --- |
| `name` | Required | Pick a unique DNS label; the skill is mounted at `/skills/<name>`. |
| `git.repository` | Required | Point to the repository hosting your `SKILL.md` folders. |
| `git.ref` | `HEAD` | Pin a branch, tag, or commit SHA so skill updates do not change unexpectedly. |
| `git.path` | Repo root | Your skills live inside a subdirectory rather than the repository root. |
| `git.names` | All skills under `path` | You want only specific skill folders (no `/` or `..`). |
| `git.depth` | `1` | A tool inside the run needs full Git history (`0`). |
| `git.secretRef` | None | The skill repository is private (`username`/`password` or `ssh-privatekey`). |

## MCP servers

Model Context Protocol (MCP) servers expose external tools to the engine. In kubeadp, `spec.mcpServers` supports **local npm-packaged MCP servers** installed into `/plugins` and started as `node <bin-entry>`:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: web-app
  namespace: demo
spec:
  mcpServers:
    - name: filesystem-tools
      package: "@modelcontextprotocol/server-filesystem@0.6.2"
      args:
        - /workspace/web-app
      env:
        LOG_LEVEL: info
```

`spec.mcpServers` has no remote HTTP/SSE URL field. To connect a **remote** MCP server on **OpenCode**, configure it inside `Agent.spec.config` under `mcp`:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: backend
  namespace: demo
spec:
  engine: opencode
  teamRef:
    name: platform
  projects:
    - name: web-app
  workspaceDir: /workspace
  config:
    mcp:
      internal-docs:
        type: remote
        url: https://mcp.example.org/sse
```

Named lists in `mcpServers` combine across Template, Project, Agent, and run; a same-named entry on the narrower scope wins.

## Per-run credentials

`Project`, `AgentSession`, `Job`, and `CronJob` (`spec.jobTemplate.spec`) accept `credentials`. They are never mounted into the Agent pod: kubeadp delivers each Secret privately inside the run's sandbox and refreshes it when the Secret changes without restarting the pod.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: deploy-preview
  namespace: demo
spec:
  agentRef:
    name: backend
  project: web-app
  model: opencode/big-pickle
  description: Run the preview deployment check using the attached API token and client keystore.
  credentials:
    - name: api-token
      env: MY_API_TOKEN
      secretRef:
        name: app-secrets
        key: token
    - name: client-keystore
      mountPath: /etc/kubeadp-run/client.p12
      fileMode: 0400
      secretRef:
        name: app-tls
        key: keystore.p12
```

Key rules for per-run credentials:

- `Job` and `AgentSession` entries override `Project` entries with the same `name`.
- Engine sign-in and provider keys stay on `Agent.spec.credentials` (or `AgentTemplate.spec.credentials`).
- `mountPath` must be below one of `/etc/kubeadp-run`, `/run/secrets`, `/etc/ssl/certs`, or `/home/agent/` with `.ssh`, `.config`, `.docker`, `.kube`, `.aws` or `.gnupg`. Any other path is refused: the Job gets the condition `Credentials=False` with the reason `InvalidCredential`.
- Paths under `/home/agent/` or `~/` are rewritten to the run's own `HOME` directory so tools find files such as `~/.ssh/id_rsa`.
- `AWS_*` environment variables are permitted for Terraform and AWS CLI runs.
- Non-UTF-8 or NUL-containing values are rejected for `env` and must use `mountPath`.

:::warning Keep secrets scoped
A Job can only reference Secrets that belong to its Agent or namespace policy. Git tokens used by `repo-sync` and the Agent's runner are never placed on the sandbox allow-list.
:::

## Related pages

- [Contexts and instructions](contexts-and-instructions.md) — attach documentation, rules, and external files.
- [Results](results.md) — use a Git credential to push changes directly.
- [Engines and models](../operator-guide/engines-and-models.md) — configure API keys and sign-in per engine.
- [Security model](../concepts/security-model.md) — how tokens and Secrets are isolated between Agents and runs.
