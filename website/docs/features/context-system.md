# Flexible Context System

Projects, Jobs, Cron Jobs and Agent Sessions use inline **ContextItem** to provide additional context to AI agents.

## Context Types

| Type | Description | Required Fields |
|------|-------------|-----------------|
| **Text** | Inline text content | `text` |
| **ConfigMap** | Content from a Kubernetes ConfigMap | `configMap.name` |
| **Git** | Content from a Git repository | `git.repository`, `git.ref`, `mountPath` |
| **Runtime** | Static kubeadp platform explainer (no per-run data) | _(none)_ |
| **URL** | Content fetched from a remote HTTP/HTTPS URL | `url.source` |

## Common Fields

All context types support these optional fields:

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `name` | string | - | Identifier for logging, XML tags, and deduplication |
| `description` | string | - | Human-readable documentation (no functional effect) |
| `type` | string | (required) | Context type: `Text`, `ConfigMap`, `Git`, `Runtime`, or `URL` |
| `mountPath` | string | - | Destination path (relative to the worktree of the run it belongs to). Empty = the content is added to the prompt of a job or the instructions of a session (Text/ConfigMap/Runtime) or fetched to `.kubeadp/contexts/<name>` with a note in the prompt (URL). A Git context **requires** a `mountPath`. |
| `fileMode` | *int32 | - | File permission mode (e.g., `493` for `0755` to make scripts executable) |

## Where the Content Ends Up

- **With `mountPath`:** the worker writes the context into the worktree of the run it belongs to: a single `text` value, one ConfigMap key, or a `Runtime` context becomes a file, all keys of a ConfigMap become a directory of files, a Git context is cloned, a URL is fetched to the path. For a Job, the written files are committed as the first commit of the job branch, so they are not part of the job diff. Relative paths are below the worktree; absolute paths are used as-is.
- **Without `mountPath`:** a `Text`, single-key `ConfigMap` or `Runtime` context has its content appended to the Job's prompt, or to the instructions of an AgentSession, wrapped in a `<context name="..." type="...">` block. A `URL` context is fetched to `.kubeadp/contexts/<name>` in the worktree and a note in the prompt (or the instructions) points the engine to that file. A `Git` context without a `mountPath` is rejected.

## Examples

### Text Context

Inline text content; without a `mountPath` it is appended to the Job's prompt:

```yaml
contexts:
  - name: coding-standards
    description: "Team coding guidelines"
    type: Text
    text: |
      # Rules for AI Agent
      Always use signed commits.
      Follow Go conventions.
```

### ConfigMap Context

Mount content from a Kubernetes ConfigMap as a file:

```yaml
contexts:
  - name: project-scripts
    type: ConfigMap
    configMap:
      name: my-scripts
      key: run-tests.sh      # Optional: specific key (default: mount all keys)
    mountPath: .scripts      # Relative to the run's worktree
    fileMode: 493            # 0755 in decimal — makes scripts executable
```

When `key` is omitted, all keys in the ConfigMap are mounted as individual files under `mountPath`.

### Git Context

Clone a Git repository into the workspace:

```yaml
contexts:
  - name: main-repo
    description: "Main application codebase"
    type: Git
    git:
      repository: https://github.com/org/repo.git
      ref: main
    mountPath: source-code            # Git contexts need a mountPath

  - name: private-repo
    type: Git
    git:
      repository: https://github.com/org/private-repo.git
      ref: v2.0.0
      secretRef:
        name: github-git-credentials  # Secret with username + password (PAT)
      depth: 1                        # Shallow clone (default: 1)
      recurseSubmodules: true         # Clone submodules recursively
    mountPath: private-source

  - name: auto-synced-repo
    type: Git
    git:
      repository: https://github.com/org/repo.git
      ref: main
      sync:
        enabled: true
        interval: "5m"
        policy: HotReload    # HotReload (update in-place) or Rollout (rolling restart)
    mountPath: synced-repo
```

See [Git Auto-Sync](git-auto-sync.md) for sync policy details.

#### Git Secret Formats

For private repositories, create a Secret with authentication credentials:

**HTTPS Token Authentication:**
```bash
kubectl create secret generic github-git-credentials \
  --from-literal=username=x-access-token \
  --from-literal=password=ghp_YourGitHubPAT
```

Only `http(s)` repositories are supported, authenticated with a personal access token (no SSH keys).

See [Security - Git Authentication](../security.md#git-authentication-for-private-repositories) for provider-specific username formats.

### Runtime Context

Adds a short, static explanation of the kubeadp platform to the run: what a Job is, where the work happens (the run's worktree in a named project) and how to talk to the platform. It carries no per-run dynamic data:

```yaml
contexts:
  - name: platform-info
  type: Runtime
```

With a `mountPath` the text is written to that path in the worktree; without one it is appended to the run's prompt. No other sub-fields are needed.

### URL Context

Fetch content from a remote HTTP/HTTPS URL:

```yaml
contexts:
  - name: openapi-spec
    type: URL
    url:
      source: https://api.example.com/openapi.yaml
    mountPath: specs/openapi.yaml
```

#### URL Context with Authentication and TLS

```yaml
contexts:
  - name: internal-api-docs
    type: URL
    url:
      source: https://internal.example.com/api-docs.json
      headers:
        X-API-Key: "my-api-key"
        Authorization: "Bearer my-token"
      secretRef:
        name: url-credentials    # Secret with basic auth keys
      insecureSkipTLSVerify: false # Skip TLS verification (default: false)
      timeout: 30                  # Request timeout in seconds (default: 30)
    mountPath: api-docs/
```

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `url.source` | string | (required) | HTTP/HTTPS URL to fetch |
| `url.headers` | map[string]string | - | Custom HTTP headers |
| `url.secretRef.name` | string | - | Secret for authentication (keys: `username`, `password` for Basic Auth) |
| `url.insecureSkipTLSVerify` | bool | false | Skip TLS certificate verification |
| `url.timeout` | int32 | `30` | Request timeout in seconds |

## Validation Rules

Each context type has specific required fields:

- **Text**: `text` is required
- **ConfigMap**: `configMap` is required
- **Git**: `git` and `mountPath` are required
- **URL**: `url` (with `source`) is required
- **Runtime**: No additional fields required