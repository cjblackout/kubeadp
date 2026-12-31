---
title: Projects and teams
description: "Group Agents into Teams and bundle repositories, contexts, credentials, and memory defaults into Projects."
sidebar_position: 5
---

# Projects and teams

Every `Agent` must belong to one `Team` (`spec.teamRef`) and attach to at least one `Project` (`spec.projects`). Create both before creating the Agent, otherwise the Agent cannot reconcile. Use a **Team** to group Agents that share ownership and messaging boundaries, and use a **Project** to share repositories, contexts, skills, credentials, sandbox grants, and memory defaults across every run of attached Agents.

## Create a Team

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Team
metadata:
  name: platform
  namespace: platform
spec:
  displayName: Platform
  description: Agents maintaining shared infrastructure.
  a2a:
    enabled: true
```

Run `kubectl get team platform` and confirm `Ready` shows `True`. Setting `a2a.enabled: false` compiles into deny rules that block all messaging for members of that Team, overriding any `A2APolicy` allow rule.

## Create a Project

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
      baseBranch: main
      git:
        repository: https://github.com/example/web-app.git
        ref: main
        sync:
          enabled: true
          interval: 300s
```

Run `kubectl get project web-app` and confirm `Valid` is `True`. A Project without `repos` gets an empty repository named after the Project (`contexts/<project>`). When such a Project later gets a repository of the same name, `repo-sync` replaces the empty repository with it. A folder that holds work (commits, branches, a stash, worktrees or files) is kept: the log of `repo-sync` names what it holds, and Jobs and Sessions on that repository are refused until you move the folder to another place. When you remove the only repository of a Project and it had the name of the Project, the Project gets an empty repository again; existing Jobs and Sessions keep their history. When a Project defines multiple repositories, Jobs must set `spec.repository` or they fail with `RepositoryRequired`.

## Common Project and Team settings

| Setting | Default | Situation to change it |
| --- | --- | --- |
| `Team.spec.a2a.enabled` | `true` | Isolate a Team completely from all messaging regardless of `A2APolicy`. |
| `Project.spec.repos[].git.sync.enabled` | `false` | Keep repository checkouts updated automatically via the `repo-sync` sidecar. |
| `Project.spec.repos[].git.sync.interval` | `300s` | Sync faster for busy repositories (minimum `30s`) or slower to reduce Git load. |
| `Project.spec.repos[].baseBranch` | Remote default | Start Jobs from a branch other than the repository's default (for example `develop`). |
| `Project.spec.contexts` | Empty | Provide shared files, URLs, or ConfigMaps to every run of attached Agents. |
| `Project.spec.credentials` | Empty | Attach namespace Secrets to runs without mounting them into Agent pods. |
| `Project.spec.externalSecrets` | Empty | Sync secrets from External Secrets Operator (`<project>-<name>`). |
| `Project.spec.grants` | Unset (default sandbox paths only) | Grant default sandbox paths or env vars (`env`, `roPaths`, `rwPaths`) to Project runs. |
| `Project.spec.hindsight` | Unset (inherits Agent/cluster memory setting; bank defaults to Project name) | Enable memory, customize the bank name, or tune `turnSync`. |

For private Git repositories, see [Private repositories](./private-repositories.md).

## Limits

- `Project.spec.repos[].name` must be a valid DNS label (`<= 63` chars).
- Project names `projects` and `sessions` are reserved.
- A `Git` context under `spec.contexts` with a `secretRef` is valid only when a repository under `spec.repos` reads the same host with the same Secret. Otherwise the Project is `Valid=False` with reason `GitSecretUnresolved`, and runs of that context fail with `ContextError` until the repository is added to `spec.repos` or the `secretRef` is removed.
- A `sync` of a `Git` context under `spec.contexts` is not honoured (a run fetches the repository once when it starts). The Project is `Valid=False` with reason `GitSyncIgnored` until the repository is moved to `spec.repos` or the `sync` is removed.
- A Job targeting a `spec.project` not attached to its Agent fails with `ProjectNotAttached`.
- `Project.spec.externalSecrets` requires the External Secrets Operator in the cluster.
- You cannot delete a Team while any Agent still references it.

## Related pages

- [Manage Agents](./agents.md)
- [Private repositories](./private-repositories.md)
- [Messaging policies](./messaging-policies.md)
- [Memory (Hindsight)](./memory.md)
- [Workspace layout](../concepts/workspace-layout.md)
