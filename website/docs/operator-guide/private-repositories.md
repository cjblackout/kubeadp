---
title: Private repositories
description: "Authenticate private Git repositories per host using Kubernetes Secrets and HTTPS personal access tokens."
---

# Private repositories

Private Git repositories require an HTTPS token stored in a Kubernetes Secret in the same namespace as the `Project` or `Job`. kubeadp passes one credential per Git host to both the `repo-sync` sidecar and the worker so fetches succeed without storing tokens in Git config files or exposing them inside the run sandbox. If you omit `secretRef` on a private repository, cloning fails with an authentication error.

## Create a Git credential Secret

Use a scoped Personal Access Token (PAT) with read access (or push access only if Jobs push branches). Never place tokens inline in manifests.

```bash
kubectl create secret generic github-git-credentials \
  -n platform \
  --from-literal=username=x-access-token \
  --from-literal=password=ghp_YourGitHubPAT
```

The command prints `secret/github-git-credentials created`.

| Git provider | `username` value | Token type in `password` |
| --- | --- | --- |
| GitHub | `x-access-token` | Personal Access Token (fine-grained or classic) |
| GitLab | `oauth2` | Personal or Project Access Token |
| Bitbucket | `x-token-auth` | App password or access token |
| Azure DevOps | `pat` | Personal Access Token |

The `username` key is optional when your Git server ignores it.

## Attach the Secret to a Project repository

Reference the Secret with `git.secretRef` inside `Project.spec.repos`:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: web-app
  namespace: platform
spec:
  displayName: Web App
  repos:
    - name: web-app
      git:
        repository: https://github.com/org/private-repo.git
        ref: main
        secretRef:
          name: github-git-credentials
        sync:
          enabled: true
          interval: 300s
```

When the Agent starts, the `repo-sync` init container tries every repository before the worker becomes ready. A repository that cannot be cloned (for example a missing credential) does not stop the Agent: the Agent starts with the repositories it has, that Project is refused until its repository can be cloned, and the Agent reports it with the `RepositoriesReady` condition (reason `RepositoryUnavailable`). The sidecar keeps retrying with its backoff, so fixing the Secret (or rolling the pod for a change `repo-sync` has not reloaded yet) lets the repository be cloned and the Project becomes usable without a restart of the Agent.

## How per-host credentials work

The operator groups Git credentials by host and supplies one token per repository to `repo-sync` and the worker. The worker ignores local `.gitconfig` files by design and never adds Git tokens to the run sandbox environment allow-list.

## Submodules

Set `git.recurseSubmodules: true` on a `Project.spec.repos` entry to have `repo-sync` initialize and update submodules recursively in each checkout, using the repository's clone depth and credentials. Submodule URLs are validated against the allowed network protocols (`https://`, `http://`, `ssh://`, `git://`, SSH SCP syntax, or relative `./`/`../` URLs; `file://`, `ext::`, and paths outside the checkout are rejected), and repository credentials are sent only to the repository's own host. If a submodule cannot be fetched or fails validation, the sync fails with the submodule name and reason while the previous checkout stays active.

Job worktrees and session folders populate submodules offline from the checkout prepared by `repo-sync`, without receiving repository credentials or needing network access. When `recurseSubmodules` is `false` (default), `repo-sync` makes no extra Git calls for submodules.

## Limits

- Git contexts require `https://` URLs; SSH clone URLs are not supported by `git.secretRef`.
- Each referenced Secret must exist in the same namespace as the `Project` (or `Job` for ad-hoc Git contexts).
- Rotating a token updates the Secret; restart or roll the Agent pod if `repo-sync` has not reloaded the new Secret yet.

## Related pages

- [Projects and teams](./projects-and-teams.md)
- [Network](./network.md)
- [Sandbox and pod security](./sandbox-and-pod-security.md)
