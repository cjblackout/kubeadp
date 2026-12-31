# Git Sync (repo-sync)

Git contexts are cloned when the Agent pod starts and, with `sync.enabled`, kept current while it runs. This enables GitOps workflows where pushing to Git updates what the Agent sees, without restarting the pod.

## How it works

- A `repo-sync` init container (`kubeadp-agent repo-sync --once`) clones every Git context before the server starts. A Git host that is down does not stop an Agent that already has the checkout: it starts with it, and the sidecar keeps retrying. A repository without any checkout does stop the start.
- A `repo-sync` sidecar (`kubeadp-agent repo-sync --loop`) then fetches each repository on its own period and updates the checkout in place. There is no `git-sync` container.
- The controller renders the sidecar's configuration from the Agent's Git contexts into the ConfigMap `<agent>-repo-sync`, mounted at `/etc/kubeadp-agent/repo-sync.toml`. When the configuration changes, the pod template hash changes and the Deployment rolls.
- The Git token comes from the context's `secretRef` (key `password`, optionally `username`); the sidecar only reads, it never pushes. See [Private repositories](#private-repositories).
- Contexts with `sync.enabled: false` are refreshed once a day.

## Configuration

```yaml
spec:
  contexts:
  - name: team-prompts
    type: Git
    git:
      repository: https://github.com/org/prompts.git
      ref: main
      sync:
        enabled: true
        interval: 5m        # default 5m, minimum 30s
        policy: HotReload   # default
    mountPath: prompts/
```

| Field | Meaning |
|-------|---------|
| `sync.enabled` | Fetch periodically while the pod runs |
| `sync.interval` | Fetch period (default 5m, minimum 30s) |
| `sync.policy` | `HotReload` (default). `Rollout` is accepted for compatibility with older manifests and behaves the same |

Environment and volume overrides for the sidecar are set under `podSpec.systemContainers.repoSync` (see [Pod configuration](pod-configuration.md)).

## Agents Hosting Sessions

An Agent hosting sessions (`spec.hosts: [sessions]`) uses the same sidecar for the repositories of its sessions; see [Agent roles](agent-roles.md).

## Private repositories

A Git context with `secretRef` authenticates over HTTPS with a token: the Secret needs the key `password` (a personal access token) and may have `username` (any name is accepted by the usual hosts; default `git-sync`). Only `http(s)` repositories are supported (no SSH keys).

One Agent can use **several Git hosts**: each host has its own Secret, for example GitHub and GitLab.

```yaml
contexts:
- name: app
  type: Git
  git: {repository: https://github.com/org/app.git, secretRef: {name: github-token}}
  mountPath: app/
- name: infra
  type: Git
  git: {repository: https://gitlab.example.com/org/infra.git, secretRef: {name: gitlab-token}}
  mountPath: infra/
```

Two Secrets for the same host are ambiguous and refused (one Secret per Git host). The controller derives a credential per host and uses it in two places:

- the `repo-sync` containers get each repository's token (`token_env` per repository in `repo-sync.toml`);
- the **worker** gets the same credentials for its own fetches. Before a job starts, the worker refreshes a project's private mirror from the project's `origin`, which fails for a private repository without them. The worker reads `KUBEADP_GIT_CREDENTIALS` (host and variable names, never tokens) and the `KUBEADP_GIT_TOKEN_<n>` / `KUBEADP_GIT_USERNAME_<n>` variables, and hands them to git as a credential helper scoped to that host. The worker's git ignores all config files by design, and job processes inside the sandbox never see these variables.
