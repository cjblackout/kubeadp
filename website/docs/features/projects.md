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
    - name: platform-docs            # also the name of its folder in contexts/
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

- `repos[].name` is also the name of the folder in `contexts/` (DNS-like, at most 63 characters).
- Each `externalSecrets` entry creates an `ExternalSecret` owned by the Project; the resulting Secret is named `<project>-<name>` (default store kind `ClusterSecretStore`, `refreshInterval` 1h).
- `hindsight.bank` defines the Hindsight memory bank for every Job and AgentSession of the Project (when empty, the normalized Project name is used). There are no default banks on Agents, templates, or cluster config, and no overrides on Jobs or sessions. The effective bank is reported in `status.hindsightBank` on the Project and on each Job and AgentSession.

## Injection into Agents

The Project's own status is maintained by its controller (the `Valid` condition reports `Valid` or `InvalidConfiguration`). The Project's repositories and plugins go into the shared Agent pod; the rest of the Project configuration (contexts, skills, grants, instructions, credentials, ExternalSecrets, hindsight) is handed to the single run that names the project. `Project.status.agents` lists the attached Agents.

## Folders of a Project

Every Project of an Agent has a folder in the workspace:

| Folder | Content | Written by |
| --- | --- | --- |
| `<workspaceDir>/<project>/contexts/<context>` | Files of a repository of the Project, always at the latest synced commit | repo-sync only; read-only for jobs and sessions |
| `<workspaceDir>/<project>/jobs/<id>` | Git worktree of a job, on the branch `job/<id>` | the job |
| `<workspaceDir>/<project>/sessions/<id>` | Git repository of a session, on the branch `session/<id>` | the session |

- `<id>` is 12 random hexadecimal characters: `status.jobId` of a Job, `status.id` of an AgentSession. The object name stays the address in `kubectl`, `kubeadp-cli` and messaging.
- A Project without repositories gets an empty one, `<workspaceDir>/<project>/contexts/<project>`, with one commit on `main`. An existing one is never changed.
- Two Projects of an Agent may use the same repository name.
- The project names `projects` and `sessions` are reserved (condition `Valid=False`).
- `<workspaceDir>/projects/<name>`, the path of a repository in 2026.12.1, is a link to its folder, unless several Projects have a repository of that name.

## How Jobs and Sessions Use a Repository

repo-sync fetches every repository of the Project from the Git server (`repos[].git.sync`) into one local repository, the source. Only repo-sync writes to it. Jobs and sessions read its objects instead of storing them again, so a further session needs its files and about 1 MB for Git, and no request to the Git server beyond those of repo-sync.

| | Job | Session |
| --- | --- | --- |
| Gets | a worktree | a repository of its own |
| Starts from | `spec.gitRef`, default `baseBranch` of the repository | `spec.baseBranch`, default `baseBranch` of the repository |
| Commits are stored in | the job store of the repository (`<workspaceDir>/.agent-repos`) | the folder of the session |
| Git commands | everything that concerns its worktree and branch: `commit`, `rebase`, `merge`, `cherry-pick`, `commit --amend` | all, also other branches, `worktree add`, `git config`, `stash` |
| Not possible | `git worktree add`, `git config`, renaming or deleting branches | changes to the source, jobs or other sessions |
| Deleted with | the Job (unless `kubeadp.io/retain-worker-job: "true"`) | the AgentSession |

**New commits.** At its start, a job or session asks repo-sync for the latest commits. While a session runs, new commits of the Git server appear in it as `origin/<branch>`, without a request to the Git server. Its files and branches change only when the session takes them over:

```bash
git rebase origin/main     # or: git merge origin/main
```

Base work on `origin/main` rather than on a local `main`: the local branch does not move by itself.

**Two sessions, one branch.** Every session can check out any branch, also the same one. They notice each other when they push: the second push is refused until the session has taken over the commits of the first, as with two clones on two computers.

**Files.** The Files tab of a job or session shows its folder, without `.git`; on the command line `kubeadp-cli job files|cat` and `kubeadp-cli session files|cat` (right `jobs/files`, `agentsessions/files`).

**Push.** Jobs and sessions push with their own credentials (`spec.credentials` of the Project, Job or AgentSession), not with the credential of repo-sync.

**Several repositories.** A Project with several repositories needs `spec.repository` on the Job or AgentSession. The others are readable in `contexts/`.

:::caution
Deleting an AgentSession deletes its folder. Push commits that are needed later.
:::

After `git cherry-pick --abort`, a job shows the state of the aborted cherry-pick until its next commit; `git cherry-pick` prints an error about a file it may not delete, although the commit was made.

## Which Project a Job or Session Runs In

The project is resolved per run:

1. `spec.project` on the Job (a plain name, not a path) must name a Project attached to the Agent; otherwise the Job fails with condition reason `ProjectNotAttached`.
2. The Job's repository is resolved from the Project: `spec.repository` when set, else the Project's only repository, else (a Project without repositories) the Project's own name. When the Project has several repositories and none is named, the Job fails with condition reason `RepositoryRequired`.

3. An AgentSession is resolved the same way when it is created and keeps the result in its status (`repository`, `branch`, `baseBranch`, `workDir`); without a repository it stays `Pending` with `ConfigValid=False` and the same reasons. Later changes of the Project do not move it.

## REST API

The server exposes read endpoints for Projects, their repositories, and repository branches (authorized via `projects` `list`/`get`):

- `GET /api/v1/namespaces/{namespace}/projects` — lists Projects in the namespace (`name`, `displayName`, `description`, `repos`, `agents`, `valid`).
- `GET /api/v1/namespaces/{namespace}/projects/{name}` — returns a single Project (`404` when missing).
- `GET /api/v1/namespaces/{namespace}/projects/{name}/repos/{repo}/branches` — lists branches (`branches`, `default`) by querying a Ready Agent attached to the Project (`409` `no_ready_agent` when none is available).
