# Projects

A **Project** (`kubeadp.io/v1alpha1`, namespaced) holds what the runs of a project work with — contexts, skills, grants, instructions, credentials, ExternalSecrets and hindsight — while its Git repositories and plugins go into the shared Agent pod. Every Agent names at least one project (`spec.projects`, required); there is no default project, so the Projects must exist before the Agent is created.

## Spec

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: platform
spec:
  displayName: Platform tooling
  description: Shared contexts and credentials for the platform team
  repos:
    - name: platform-docs            # also the directory name under the workspace
      description: Docs repository
      git:
        repository: https://git.example.com/org/platform-docs.git
        ref: main
  contexts: []        # Text/ConfigMap/Git/URL/Runtime contexts for every run of the project
  skills: []          # SKILL.md sources from Git repositories
  plugins: []         # OpenCode plugins
  credentials:        # environment variables passed to job sandboxes
    - name: gh-token
      secretRef: {name: platform-secrets, key: token}
      env: GH_TOKEN
  externalSecrets:    # requires External Secrets Operator in the cluster
    - name: gh-token
      storeRef:
        name: vault           # a SecretStore or ClusterSecretStore
        kind: ClusterSecretStore
      data:
        - secretKey: token
          key: platform/gh-token
  hindsight:
    bank: platform    # Hindsight memory bank for this Project's jobs and sessions (defaults to Project name)
```

- `repos[].name` is also the directory name of the checkout under the workspace (DNS-like, at most 63 characters).
- Each `externalSecrets` entry creates an `ExternalSecret` owned by the Project; the resulting Secret is named `<project>-<name>` (default store kind `ClusterSecretStore`, `refreshInterval` 1h).
- `hindsight.bank` defines the Hindsight memory bank for every Job and AgentSession of the Project (when empty, the normalized Project name is used). There are no default banks on Agents, templates, or cluster config, and no overrides on Jobs or sessions. The effective bank is reported in `status.hindsightBank` on the Project and on each Job and AgentSession.

## Injection into Agents

The Project's own status is maintained by its controller (the `Valid` condition reports `Valid` or `InvalidConfiguration`). The Project's repositories and plugins go into the shared Agent pod; the rest of the Project configuration (contexts, skills, grants, instructions, credentials, ExternalSecrets, hindsight) is handed to the single run that names the project. `Project.status.agents` lists the attached Agents.

## The projects directory

Inside an Agent workspace, repository checkouts live under `projects/`:

- `<workspaceDir>/projects/<name>` holds the checkout of every Git context with a relative, single-component mount path. A Project without repositories gets one empty repository `<workspaceDir>/projects/<project>` (created once by the server pod with an empty initial commit on `main`); an existing directory is never deleted or changed.
- A legacy checkout at the old direct path `<workspaceDir>/<name>` (including the old `<workspaceDir>/workspace`) is moved into the projects directory on the next server start; the data is preserved and the old path is kept as a **symlink**, so existing absolute references keep working. Sub-path and absolute mount paths are unchanged, and a context mount path that would collide with the projects directory itself is rejected.
- Which projects are listed: the checkouts under `projects/` plus explicitly configured projects. A stray git directory in the workspace root is not a project, and an existing `projects/workspace` repository is listed like any other repository. Each listed project shows its path and its source (the repository URL without credentials, or "created in the workspace").

## Which project a job runs in

The project is resolved per job:

1. `spec.project` on the Job (a plain name, not a path) must name a Project attached to the Agent; otherwise the Job fails with condition reason `ProjectNotAttached`.
2. The Job's repository is resolved from the Project: `spec.repository` when set, else the Project's only repository, else (a Project without repositories) the Project's own name. When the Project has several repositories and none is named, the Job fails with condition reason `RepositoryRequired`.

Every job runs in a Project, so every job shows its project.

## REST API

The server exposes read endpoints for Projects, their repositories, and repository branches (authorized via `projects` `list`/`get`):

- `GET /api/v1/namespaces/{namespace}/projects` — lists Projects in the namespace (`name`, `displayName`, `description`, `repos`, `agents`, `valid`).
- `GET /api/v1/namespaces/{namespace}/projects/{name}` — returns a single Project (`404` when missing).
- `GET /api/v1/namespaces/{namespace}/projects/{name}/repos/{repo}/branches` — lists branches (`branches`, `default`) by querying a Ready Agent hosting jobs attached to the Project (`409` `no_ready_agent` when none is available).
