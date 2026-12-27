# Upgrading to 2026.12.2

This guide covers upgrading kubeadp from `2026.12.1` to `2026.12.2`.

:::warning Without a change to your manifests
- Contexts, skills and MCP servers of Agents and templates, and `worker.sandbox` allow-lists, are dropped by the API server when the object is next written. Copy them to the Project first. See [Settings Moved to Projects, Sessions and Jobs](#breaking-change-settings-moved-to-projects-sessions-and-jobs).
:::

2026.12.1 is the oldest version an upgrade starts from. Upgrade an older installation to 2026.12.1 first.

## Breaking Change: The Model Is Mandatory

Every new Job, CronJob template and AgentSession names its model in `spec.model`; a create without one is refused (REST: HTTP 400, code `model_required`). Stored objects keep working until their spec is changed.

| Removed | Use |
| --- | --- |
| `spec.worker.defaultModel` of Agents and templates | `spec.model` of the Job, CronJob template or AgentSession |
| `workerDefaults.defaultModel`, `jobDefaults.model` of `KubeadpConfig` | the same |
| annotation `kubeadp.io/model` | the same |

The tracker bridge needs `model` for every entry of `tracker.config.agents`. `kubeadp-cli job start` and `session apply` need `--model`. `kubeadp-cli worker models` lists the models of an Agent.

The other `jobDefaults` of `KubeadpConfig` (`effort`, `sandbox`, `proxy`, `hindsight`), which had no effect before, now apply to every Job that sets none of its own.

CronJobs without a model:

```bash
kubectl get cronjobs.kubeadp.io -A -o json | jq -r '.items[] | select(.spec.jobTemplate.spec.model | not) | [.metadata.namespace, .metadata.name] | @tsv'
```

## Left-Over Default Projects

Earlier versions created a Project `default` for Agents without one. An Agent now names its Team and its Projects itself and nothing is created for it. Delete a left-over Project that no Agent uses:

```bash
kubectl get projects.kubeadp.io -A -o json | jq -r '.items[] | select(.metadata.name == "default" and .spec.description == "Created for Agents without a Project") | [.metadata.namespace, .metadata.name] | @tsv'
```

## Terms of Service of the Engine

Jobs accept the terms of their engine. A session accepts them with `AgentSession.spec.acceptTerms`, which is mandatory and `true` by default; with `false` an Antigravity session does not start. Sharing usage data with the provider is separate and off by default (`Agent.spec.engineTerms.dataSharing`). See [Engine setup](../features/engine-setup.md).

## Breaking Change: Settings Moved to Projects, Sessions and Jobs

An Agent is the place runs share. What a run works with now belongs to the Project (for all its runs) or to the single `Job`, `CronJob` template or `AgentSession`, and is handed to that run only.

| Old field (`Agent`, `AgentTemplate`) | New place |
| --- | --- |
| `spec.contexts` | `Project.spec.contexts`, `Job.spec.contexts`, `AgentSession.spec.contexts`; Git repositories the Agent keeps in sync: `Project.spec.repos` |
| `spec.skills` | `spec.skills` of Project, Job or AgentSession |
| MCP servers in `spec.config` | `spec.mcpServers` of Project, Job or AgentSession |
| `spec.worker.sandbox.roPaths` | `spec.grants.roPaths` of Project, Job or AgentSession |
| `spec.worker.sandbox.envAllow` | `spec.grants.env` of Project, Job or AgentSession |
| `spec.credentials` that are not the sign-in of the engine | `spec.credentials` of Project, Job or AgentSession |
| `spec.orchestrator.instructions.sessionsFrom` | `AgentSession.spec.instructions` |
| `spec.worker.remoteControl` | `AgentSession.spec.remoteControl` (on by default for Claude Code and Antigravity; jobs have none) |
| `AgentSession.spec.grants.team` | Removed; a session starts jobs through the kubeadp server with its own `spec.access` |
| `spec.orchestrator.adoption` | Removed |
| `quota.provider.onStale` | Removed; a quota that cannot be read starts no job |

Before the upgrade, list the Agents and templates that use these fields:

```bash
kubectl get agents,agenttemplates -A -o json | jq -r '.items[]
  | select(.spec.contexts or .spec.skills or .spec.worker.sandbox or .spec.worker.remoteControl or .spec.orchestrator.instructions.sessionsFrom)
  | [.kind, .metadata.namespace, .metadata.name] | @tsv'
```

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: web-app
spec:
  repos:
    - name: web-app
      git:
        repository: https://github.com/example/web-app.git
        ref: main
  contexts:
    - name: standards
      type: Text
      text: "Follow the coding standards of the team."
  credentials:
    - name: github-token
      secretRef: {name: github-creds, key: token}
      env: GH_TOKEN
  grants:
    roPaths: [/etc/ci-kubeconfig]
    env: [CI_KUBECONFIG]
```

Whoever writes `spec.credentials` needs the right to `get` the named Secret.

## Breaking Change: Folders of the Workspace

Repositories, jobs and sessions now lie in the folder of their Project. Details: [Folders of a Project](../features/projects.md#folders-of-a-project).

| 2026.12.1 | 2026.12.2 |
| --- | --- |
| `/workspace/projects/<repository>` | `/workspace/<project>/contexts/<repository>`; the old path is a link |
| `/workspace/<repository>` (link) | not created any more; an existing link stays, unless a Project has that name: then it is the folder of the Project |
| `/workspace/.agent-jobs/<repository>/<id>`, branch `agent-run/<id>` | `/workspace/<project>/jobs/<id>`, branch `job/<id>` |
| `/workspace/sessions/<name>` | `/workspace/<project>/sessions/<id>`, branch `session/<id>` |
| job id: 8 characters | 12 characters |

**Before the upgrade**

- Search instruction files, prompts and scripts for `/workspace/<repository>` and replace it with `/workspace/<project>/contexts/<repository>`.
- Rename Projects called `projects` or `sessions`; the names are reserved.

**What stays as it is**

- Existing jobs keep their folder, their branch `agent-run/<id>` and their id, also for a retry.
- Existing sessions keep their folder `/workspace/sessions/<name>`, their files, uncommitted changes and conversation. They only get an id.
- When two Projects have a repository of the same name, `/workspace/projects/<name>` is not linked.

**Write access to `/workspace`.** `spec.grants.rwPaths: [/workspace]` on an AgentSession opens the folders of all jobs and sessions and the source of every repository to it. A session with a repository of its own needs no such grant: its folder is always writable and `contexts/` readable. Remove the grant when you create the session again.

**Old checkouts.** repo-sync downloads every repository once into a new folder. The one of 2026.12.1 stays in `/workspace/.roots`, because sessions may have attached worktrees to it. Remove it when only its own checkout is listed:

```bash
kubectl -n <namespace> exec deploy/<agent>-server -c repo-sync -- sh -c '
  for r in /workspace/.roots/*; do
    grep -q "root = \"$r\"" /etc/kubeadp-agent/repo-sync.toml && continue
    echo "unused: $r"; git -C "$r" worktree list
  done'
# then, for a listed folder without worktrees outside of it:
kubectl -n <namespace> exec deploy/<agent>-server -c kubeadp-agent -- rm -rf /workspace/.roots/<name>
```

**Sessions with `spec.repo`** keep working, as an own clone outside the Project. To use the repository of the Project: push the work of the session, delete the AgentSession and create it again without `spec.repo`; `spec.repository` is needed when the Project has several. The credential of `spec.repo` was only used for the first clone, so nothing changes for a push.

## Every Run Has Its Own Home

Each job and each session now has its own home directory and its own `/tmp`; it does not see the home of the Agent or of another run. Files that programs of a run expect in the home (for example `~/.config/...`) must be created by the run, come from a context, or be mounted outside the home and granted with `spec.grants`. The sign-in of the engine is provided to every run. Package caches such as `~/.cache/pip` stay shared.

## Breaking Change: `executorImage` Removed

In `2026.12.2`, the separate executor image concept has been removed. Every Agent now runs a single image: `spec.kubeadpImage` (defaulting to the `kubeadp-agent` image pinned by the operator release). That image carries `kubeadp-agent`, `kubeadp-cli`, and all bundled CLI engines, and runs workers and orchestrators directly.

### What was removed

- `Agent.spec.executorImage` and `AgentTemplate.spec.executorImage`
- The `kubeadp-init` init container that copied binaries into `/tools`
- The controller flag `--default-executor-image` and env var `KUBEADP_DEFAULT_EXECUTOR_IMAGE`
- The Helm chart value `agent.executorImage`
- The `agents/devbox` image (`ghcr.io/cjblackout/kubeadp-devbox`)

Objects already stored in the cluster keep working; the field is ignored. Remove it from your manifests before you apply them again: clients that validate strictly, such as `kubectl apply`, refuse an unknown field.

### Custom tools

If you previously used a custom `executorImage` to add tools, build your image `FROM` the `kubeadp-agent` image and set `spec.kubeadpImage`:

```dockerfile
FROM ghcr.io/cjblackout/kubeadp-agent:2026.12.2

USER root
RUN apt-get update && apt-get install -y --no-install-recommends my-tool \
    && rm -rf /var/lib/apt/lists/*
```

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: my-agent
spec:
  kubeadpImage: my-registry.example.org/kubeadp-agent-custom:2026.12.2
  workspaceDir: /workspace
  teamRef: {name: platform}
  projects: [{name: web-app}]
```

## Breaking Change: `serviceAccountName` Removed

In `2026.12.2`, `Agent.spec.serviceAccountName` and `AgentTemplate.spec.serviceAccountName` have been removed. The operator now always creates and owns a dedicated ServiceAccount `kubeadp-agent-<name>` for every Agent and runs the Agent's server pod with it. Token automount is disabled, so pods never receive a Kubernetes token unless a manifest itself mounts one via `podSpec`.

### What was removed

- `Agent.spec.serviceAccountName`
- `AgentTemplate.spec.serviceAccountName`

Objects already stored in the cluster keep working; the field is ignored. Remove it from your manifests before you apply them again: clients that validate strictly, such as `kubectl apply`, refuse an unknown field.

### Move role bindings to the per-Agent account

Permissions you granted by binding Roles to a custom ServiceAccount must move to the operator-managed account `kubeadp-agent-<name>`:

```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: my-agent-extra
  namespace: default
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: my-agent-extra
subjects:
  - kind: ServiceAccount
    name: kubeadp-agent-my-agent   # was: your custom ServiceAccount
    namespace: default
```

The account name is length-bounded: for long Agent names it is truncated with a hash suffix. List the operator-managed accounts of a namespace with:

```bash
kubectl get serviceaccount -l app.kubernetes.io/managed-by=kubeadp-operator
```

Restart the Agent deployments after upgrading so pods run under the new account (`kubectl rollout restart deployment/<agent>` or let the operator roll them with the new image). Until a pod is re-rolled it still runs under its old ServiceAccount and its A2A mesh requests are refused.

## Breaking Change: Kubernetes Access Belongs Only to Sessions and Jobs

In `2026.12.2`, Kubernetes access rights are granted to `AgentSession`, `Job`, and `CronJob` objects only. The following fields and endpoints have been removed:

- `Agent.spec.access` and `Agent.status.access` (and the `PUT /api/v1/namespaces/{ns}/agents/{name}/access` REST endpoint)
- `AgentSession.spec.grants.serviceAccount` (sessions no longer mount the Agent pod's ServiceAccount token directory; use `AgentSession.spec.access` instead)

The operator-managed ServiceAccount `kubeadp-agent-<name>` stays for the Agent pod and its A2A identity, but kubeadp binds no roles to it.

### Automatic cleanup on upgrade

When an Agent is reconciled after the upgrade, the controller deletes all operator-owned `Role`, `ClusterRole`, `RoleBinding`, and `ClusterRoleBinding` objects left over from a previous `Agent.spec.access` (identified strictly by kubeadp owner labels). Bindings you created yourself without those labels are never touched. The `kubeadp.io/access` finalizer and stale `AccessGranted` condition are removed once nothing is left.

### Find affected Agents and sessions before the upgrade

```bash
# Agents with spec.access set
kubectl get agents -A -o json | jq -r '.items[] | select(.spec.access != null) | [.metadata.namespace, .metadata.name] | @tsv'

# Sessions with spec.grants.serviceAccount enabled
kubectl get agentsessions -A -o json | jq -r '.items[] | select(.spec.grants.serviceAccount == true) | [.metadata.namespace, .metadata.name] | @tsv'
```

### Move `spec.access` from an Agent to its sessions and jobs

Copy the `roles` or `rules` block from the Agent onto each `AgentSession`, `Job`, or `CronJob.spec.jobTemplate` that actually needs those permissions, then remove `spec.access` from your Agent manifest:

{/* example: old */}
```yaml
# Before (removed in 2026.12.2)
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: my-agent
spec:
  workspaceDir: /workspace
  access:
    roles:
      - kind: Role
        name: configmap-reader
        namespace: default
```

```yaml
# After: declare access on the Session or Job instead
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: my-session
spec:
  agentRef:
    name: my-agent
  project: web-app
  model: opencode/big-pickle
  access:
    roles:
      - kind: Role
        name: configmap-reader
        namespace: default
```

## Breaking Change: Agent Templates Are Types of Agents

An `AgentTemplate` now stands for one engine and one role, and it can be reserved for a team or a project. See [Agent Templates](../features/agent-templates.md) for the rules. Check three things before the upgrade:

- **Engine and role.** Set `spec.engine` on every template. A template without it counts as one for the default engine (`opencode`), so an Agent with another engine that uses it gets `TemplateValid=False`: its pod keeps running, but receives no update until it has a template for its engine. Find such Agents with:

  ```bash
  kubectl get agents -A -o json | jq -r '.items[] | select(.spec.templateRef and .spec.engine) | [.metadata.namespace, .metadata.name, .spec.engine, .spec.templateRef.name] | @tsv'
  ```

- **`teamRef` of a template.** It was ignored; now it reserves the template for that team. Remove it where other teams use the template.
- **Lists.** `credentials`, `plugins`, `extraPorts` and `imagePullSecrets` of an Agent are added to those of its template instead of replacing them. Name the entries an Agent must not take in `spec.templateRef.omit`.

`spec.workspaceDir` is optional everywhere (default `/workspace`), and settings all templates repeat can move to `KubeadpConfig.spec.agentDefaults`.

## Breaking Change: Jobs No Longer Use `templateRef`

In `2026.12.2`, a Job always runs on an Agent: `spec.agentRef` is required (and immutable), and the Job CRD no longer has `spec.templateRef`, `status.templateRef`, or `status.podName`. An `AgentTemplate` is now only the base configuration of an Agent (`Agent.spec.templateRef`); a Job no longer references a template to run an ephemeral Pod.

Migrate Jobs and Cron Jobs that use `templateRef`:

1. Create an `Agent` from the `AgentTemplate` (set `spec.templateRef` on it and any fields the ephemeral Job used directly).
2. Set `spec.agentRef` on the `Job` — and on a Cron Job's `spec.jobTemplate` — to that Agent.
3. Delete any **finished** Jobs that still carry `spec.templateRef` and no `spec.agentRef` before the upgrade: they cannot be updated to the new schema, and on Kubernetes older than 1.30 a stored Job with unknown fields blocks the CRD upgrade. On 1.30 and newer the fields are pruned automatically, but the missing `agentRef` still fails validation, so delete finished template Jobs either way.

Also remove `podSpec.systemContainers.openCodeInit` and `podSpec.systemContainers.gitInit` from `Agent` and `AgentTemplate` manifests before you apply them again: those keys no longer exist in the CRD, and strict clients such as `kubectl apply` refuse an unknown field. The remaining keys are `contextInit`, `repoSync`, and `pluginInit`.

## Breaking Change: Team Fields Trimmed

Several `Team` fields were removed because they had no effect. `Team.spec` now holds only `displayName`, `description`, and `a2a` (`enabled`). Removed:

- `spec.suspend` — teams are not suspendable; suspend an Agent instead.
- `spec.defaults` — entirely dropped, including the former `projects` and `quota` defaults. A `Project` is no longer blocked from deletion when a `Team` default referenced it.
- `spec.a2a.maxMessageBytes` and `spec.a2a.rateLimit` — there is no team-level size limit or rate limit; the messaging policy lives in `A2APolicy` objects.

`spec.a2a.enabled` remains and is now enforced: a `Team` with `a2a.enabled: false` compiles to built-in deny rules, so its members cannot message, reply to or see each other in the directory, regardless of any `A2APolicy` allow rule.

Existing `Team` objects that still carry the removed fields keep working: the structural schema drops the unknown fields silently.

## Breaking Change: The Memory Bank Is the Bank of the Project

- **Removed memory bank defaults and overrides**: The memory bank of a job or session is now always the bank of its Project (`Project.spec.hindsight.bank`, or the normalized Project name when empty). The following fields and flags have been removed:
  - `spec.worker.hindsight.bank` on `Agent` and `AgentTemplate`, and `spec.workerDefaults.hindsight.bank` on `KubeadpConfig`
  - `spec.jobDefaults.hindsight.bank` on `KubeadpConfig`
  - `spec.hindsight.bank` on `Job` and `AgentSession`, and `spec.jobTemplate.spec.hindsight.bank` on `CronJob`
  - `status.hindsightBank`, `status.hindsightBankSource`, and condition `MemoryBankResolved` on `Agent`
  - `status.hindsightBankSource` on `Job` and `AgentSession`
  - `--hindsight-bank` CLI flag, `[worker] hindsight_bank` config key, and `AGENT_RUN_HINDSIGHT_BANK` as a global worker fallback
  Existing objects keep working after the CRD update: removed fields are silently dropped by the schema. Move any custom bank name to `Project.spec.hindsight.bank`. Every `AgentSession` needs `spec.project` set so its memory bank can be resolved.

## Breaking Change: Sessions No Longer Recall Memory

Sessions no longer recall Hindsight memory for themselves; at the end of every turn they save the real user text with the final assistant answer. This is on by default once the Project has memory enabled.

- `AgentSession.spec.hindsight.autoRecall` is removed (silently dropped, no longer does anything).
- Turn saving off with `AgentSession.spec.hindsight.turnSync: false` (or the Project/worker `turnSync`).
- Jobs are unchanged: they still recall at the start and on retry, and save at the end.

No migration is needed beyond the CRD update. Remove `autoRecall` from console- or API-created `AgentSession` manifests so strict clients such as `kubectl apply` do not refuse the unknown field.

## Breaking Change: The Registry Resource Is Removed

In `2026.12.2`, the `Registry` resource (`registries.kubeadp.io`, the catalog of images, skills and plugins) has been removed. After the update, delete the CRD definition:

```bash
kubectl delete crd registries.kubeadp.io
```

This deletes all `Registry` objects.

## New: Run Access (`spec.access`)

Agents, AgentSessions and Jobs can now declare Kubernetes access for their run through a per-run ServiceAccount. This is additive; existing objects are unaffected unless they set `spec.access`.

## Breaking Change: `spec.role` Replaced by `spec.hosts`

`Agent.spec.role`, `Agent.status.role`, and `AgentTemplate.spec.role` have been removed and replaced by `spec.hosts` (a set containing `jobs`, `sessions`, or both) and `status.hosts` (the effective value). `Agent.spec.role` is no longer immutable: you can add or remove workloads later. Removing `jobs` is refused while running or queued Jobs exist on the Agent; removing `sessions` is refused while AgentSessions exist on it.

### Mapping from `spec.role` to `spec.hosts`

| Old value | New value |
| --- | --- |
| `role: worker` | `hosts: [jobs]` |
| `role: orchestrator` | `hosts: [sessions]` |
| unset (or dropped during upgrade) | `hosts: [jobs, sessions]` |

When upgrading from a release that used `spec.role`, the API server drops the removed field. To preserve each existing Agent's behavior and messaging rights without manual action:

- If an Agent has no `spec.hosts`, no template `spec.hosts`, and no `status.hosts` yet, and its Deployment already exists, the controller reads `KUBEADP_ROLE` from the Deployment once (`worker` -> `[jobs]`, `orchestrator` -> `[sessions]`), writes that value into `spec.hosts`, and records a `HostsMigrated` event.
- A new Agent (or a suspended Agent without a Deployment) with no `spec.hosts` and no template `spec.hosts` defaults to `[jobs, sessions]`.
- An `AgentTemplate` whose old default `role: worker` is dropped has no `spec.hosts` default.

No action is needed during the upgrade. To let an upgraded Agent host both workloads, set `spec.hosts: [jobs, sessions]` explicitly.

### `spec.sessions` and Deprecated `spec.orchestrator`

`spec.orchestrator` on `Agent` and `AgentTemplate` is renamed to `spec.sessions`. As the only deprecated field retained for this release, the controller continues to read `spec.orchestrator` when `spec.sessions` is unset so upgraded objects do not lose their instructions or supervisor settings. When `spec.orchestrator` is in use, the controller sets the `DeprecatedOrchestrator` condition. Validation rejects setting both `spec.sessions` and `spec.orchestrator` at the same time. Move any settings from `spec.orchestrator` to `spec.sessions` before the next release.

### Templates and Teams

- `AgentTemplate.spec.hosts` is a default for Agents using the template, not a restriction. A single template can serve Agents hosting `jobs`, `sessions`, or both. `RoleMismatch` is removed.
- If a template changes `spec.hosts` in a way that would remove `jobs` or `sessions` while an Agent inheriting it still has matching workloads, the Agent keeps its current `status.hosts` and sets `HostsChangeBlocked=True`.
- `Team.status.orchestrators` is replaced by `Team.status.jobAgents` and `Team.status.sessionAgents`, and each team member reports `hosts` instead of `role`.


- **CRDs**: `agents`, `agentsessions`, `jobs` (and `cronjobs` via `spec.jobTemplate`) gained `spec.access` and `status.access`. Apply the updated CRDs (step 1) for these fields to be accepted.
- **Operator**: the controller now creates and corrects the `RoleBinding`/`ClusterRoleBinding` objects and, for own rules, the `Role`/`ClusterRole` objects. Its RBAC gains `roles`/`clusterroles` and `rolebindings`/`clusterrolebindings` and `subjectaccessreviews`. The clusterrole manifests in the chart are updated for you by `helm upgrade`.
- **New Helm values**: `controller.access.grantAny` (default `false`) and `controller.access.grantableRoles` (default `[]`) control what the operator may grant. `grantAny: true` makes the operator as powerful as a cluster administrator, so leave it `false` unless you need it. On a cluster with its own service account issuer (EKS, GKE and others) set `controller.access.apiAudiences` to the issuer, so runs with access can get their token.
- **New endpoint**: `GET /api/v1/namespaces/{namespace}/access/roles` lists the roles you may grant to a run. The web user clusterrole is updated to allow it.

See [Run Access (spec.access)](../security.md#run-access-specaccess) for the full reference.

## Breaking Change: Duplicate and Unused Fields Removed, `baseBranch` and `share` Moved

### Action Required Before Upgrading: `worker.defaultEngine`

An `Agent` or `AgentTemplate` from an earlier release that sets only `spec.worker.defaultEngine` without `spec.engine` (or a `KubeadpConfig` that sets `spec.workerDefaults.defaultEngine` without `spec.agentDefaults.engine`) silently loses that field when the API server applies the new CRD schema. Without a safeguard, that would switch the Agent to `opencode` inside the home directory of another engine.

As a safety net, the controller now refuses to roll an Agent pod when `spec.engine` is unset and `status.engine` differs from the engine the Agent now resolves to; it sets the condition `EngineValid=False` (reason `EngineChanged`) explaining which `spec.engine` value to set.

Before upgrading, find every object that sets only `worker.defaultEngine` (or `workerDefaults.defaultEngine`):

```bash
# Agents with worker.defaultEngine and no spec.engine
kubectl get agents -A -o json | jq -r '.items[] | select(
  (.spec.engine == null or .spec.engine == "") and
  (.spec.worker.defaultEngine != null and .spec.worker.defaultEngine != "")
) | "\(.metadata.namespace)/\(.metadata.name) -> set spec.engine: \(.spec.worker.defaultEngine)"'

# AgentTemplates with worker.defaultEngine and no spec.engine
kubectl get agenttemplates -A -o json | jq -r '.items[] | select(
  (.spec.engine == null or .spec.engine == "") and
  (.spec.worker.defaultEngine != null and .spec.worker.defaultEngine != "")
) | "\(.metadata.namespace)/\(.metadata.name) -> set spec.engine: \(.spec.worker.defaultEngine)"'

# KubeadpConfig cluster default
kubectl get kubeadpconfig cluster -o json | jq -r 'select(
  (.spec.agentDefaults.engine == null or .spec.agentDefaults.engine == "") and
  (.spec.workerDefaults.defaultEngine != null and .spec.workerDefaults.defaultEngine != "")
) | "\(.metadata.name) -> set spec.agentDefaults.engine: \(.spec.workerDefaults.defaultEngine)"'
```

Set `spec.engine` on every listed `Agent` and `AgentTemplate`, and set `spec.agentDefaults.engine` on `KubeadpConfig/cluster`, **before** applying the new CRDs.

### Removed and Moved Fields

A removed field in a stored object is dropped silently by the Kubernetes API server when the object is updated. Existing Agent share links stop working after the upgrade; leftover Agent share Secrets labeled `kubeadp.io/share-token=true` with `kubeadp.io/agent-name` are deleted automatically on reconcile.

| Old Field | New Place | Notes / Example |
| --- | --- | --- |
| `spec.agentImage` (`Agent`, `AgentTemplate`) | Removed | Deprecated and ignored; the `kubeadp-agent` image bundles all engines. Use `spec.kubeadpImage`. |
| `spec.attachImage` (`Agent`, `AgentTemplate`) | Removed | Deprecated and ignored. |
| `spec.command` (`Agent`, `AgentTemplate`) | Removed | Deprecated and ignored; `kubeadp-agent` starts the engine. |
| `spec.worker.defaultEngine` (`Agent`, `AgentTemplate`) | `spec.engine` | Single source of truth. Example: `spec: { engine: claude-code }`. The operator still sends `[worker] default_engine`. |
| `KubeadpConfig.spec.workerDefaults.defaultEngine` | `KubeadpConfig.spec.agentDefaults.engine` | Cluster-wide default engine before `opencode`. Example: `agentDefaults: { engine: claude-code }`. |
| `spec.worker.maxParallel` (`Agent`, `AgentTemplate`, `KubeadpConfig.spec.workerDefaults.maxParallel`) | `spec.maxConcurrentJobs` | Single source of truth. Example: `spec: { maxConcurrentJobs: 4 }`. The operator still sends `[worker] max_parallel`. |
| `spec.worker.jobsDirName` (`Agent`, `AgentTemplate`, `KubeadpConfig.spec.workerDefaults.jobsDirName`) | Removed | Removed from the CRD. |
| `spec.worker.reposRoot` (`Agent`, `AgentTemplate`, `KubeadpConfig.spec.workerDefaults.reposRoot`) | Removed | Removed from the CRD. |
| `spec.webTerminal` (`Agent`, `AgentTemplate`) | Removed | No longer disables the authenticated pod-exec terminal tab. |
| `spec.orchestrator.webTerminal` (`Agent`, `AgentTemplate`) | Removed | `ttyd` is no longer started by the operator. Use the session terminal bridge. |
| `spec.orchestrator.supervisor.legacySessionPrefix` (`Agent`, `AgentTemplate`) | Removed | No longer injected into the supervisor environment. |
| `spec.orchestrator.supervisor.claudeConfigDir` (`Agent`, `AgentTemplate`) | Removed | No longer written to the supervisor `config.json`. |
| `spec.worker.defaultBaseBranch` (`Agent`, `AgentTemplate`, `KubeadpConfig.spec.workerDefaults.defaultBaseBranch`) | `Project.spec.repos[].baseBranch` | Precedence for a Job: `Job.spec.gitRef` > `Project.spec.repos[].baseBranch` > remote default branch. Example: `repos: [{ name: api, baseBranch: develop, git: { repository: https://... } }]`. |
| `Agent.spec.share` (`Agent`) | `AgentSession.spec.share` | Opens the terminal of one `AgentSession` via `/s/{token}`. Read-only by default (`readOnly: true`). Set `readOnly: false` to allow typing. |

`spec.worker.proxy` is **kept** because it supports `secretKeyRef` (`ValueOrSecretRef`) for proxy URLs stored in Kubernetes Secrets, which `spec.proxy` does not support.

### Find objects still using any removed field

```bash
# Agents
kubectl get agents -A -o json | jq -r '.items[] | select(
  .spec.agentImage != null or .spec.attachImage != null or .spec.command != null or
  .spec.webTerminal != null or .spec.share != null or
  .spec.worker.defaultEngine != null or .spec.worker.maxParallel != null or
  .spec.worker.jobsDirName != null or .spec.worker.reposRoot != null or
  .spec.worker.defaultBaseBranch != null or
  .spec.orchestrator.webTerminal != null or
  .spec.orchestrator.supervisor.legacySessionPrefix != null or
  .spec.orchestrator.supervisor.claudeConfigDir != null
) | "\(.metadata.namespace)/\(.metadata.name)"'

# AgentTemplates
kubectl get agenttemplates -A -o json | jq -r '.items[] | select(
  .spec.agentImage != null or .spec.attachImage != null or .spec.command != null or
  .spec.webTerminal != null or
  .spec.worker.defaultEngine != null or .spec.worker.maxParallel != null or
  .spec.worker.jobsDirName != null or .spec.worker.reposRoot != null or
  .spec.worker.defaultBaseBranch != null or
  .spec.orchestrator.webTerminal != null or
  .spec.orchestrator.supervisor.legacySessionPrefix != null or
  .spec.orchestrator.supervisor.claudeConfigDir != null
) | "\(.metadata.namespace)/\(.metadata.name)"'

# KubeadpConfig
kubectl get kubeadpconfig cluster -o json | jq -r 'select(
  .spec.workerDefaults.defaultEngine != null or
  .spec.workerDefaults.maxParallel != null or
  .spec.workerDefaults.jobsDirName != null or
  .spec.workerDefaults.reposRoot != null or
  .spec.workerDefaults.defaultBaseBranch != null
) | .metadata.name'
```

## Order of Steps

### 1. Apply 2026.12.2 CRDs

Helm does not upgrade CRDs automatically. Apply the updated CRDs before running `helm upgrade`:

```bash
kubectl apply --server-side -f charts/kubeadp/crds/
```

### 2. Migrate any `Agent` / `AgentTemplate` / Helm values

- Remove `spec.executorImage` from `Agent` and `AgentTemplate` manifests.
- Move credentials out of `https://user:password@…` addresses of Git repositories, URL contexts and skills into `secretRef`; the API server refuses such an address.
- Move contexts, skills, MCP servers, sandbox allow-lists and run credentials from Agents to Projects, sessions and jobs (see above).
- Remove `spec.access` from `Agent` manifests and move those permissions to the `AgentSession`, `Job`, or `CronJob` objects that need them; remove `spec.grants.serviceAccount` from `AgentSession` manifests (see above).
- Remove `spec.serviceAccountName` from `Agent` and `AgentTemplate` manifests, and retarget your RoleBindings to the operator-managed account `kubeadp-agent-<name>` (see above).
- Give Agents of different engines or roles different templates, and set `spec.engine` on each template (see above).
- Migrate removed/duplicate fields (`worker.defaultEngine` → `spec.engine` / `agentDefaults.engine`, `worker.maxParallel` → `maxConcurrentJobs`, `worker.defaultBaseBranch` → `Project.spec.repos[].baseBranch`, `Agent.spec.share` → `AgentSession.spec.share`, and remove `agentImage`, `attachImage`, `command`, `webTerminal`, `worker.jobsDirName`, `worker.reposRoot`, `legacySessionPrefix`, `claudeConfigDir`).
- If you relied on custom tools from an executor image, rebuild the image `FROM ghcr.io/cjblackout/kubeadp-agent:2026.12.2` and reference it with `spec.kubeadpImage`.
- Remove `agent.executorImage` from your Helm values file (if set) and any `--default-executor-image` / `KUBEADP_DEFAULT_EXECUTOR_IMAGE` overrides.
- Migrate `templateRef` Jobs to an Agent (`spec.agentRef` is now required) and remove `podSpec.systemContainers.openCodeInit` / `gitInit` (see the breaking-change section above).
- After the update, delete the Registry CRD definition: `kubectl delete crd registries.kubeadp.io` (this deletes all `Registry` objects).

### 3. Upgrade Operator and Agent Images

```bash
helm upgrade kubeadp oci://ghcr.io/cjblackout/helm-charts/kubeadp \
  --version 2026.12.2 \
  --namespace kubeadp-system
```

## OpenCode 2.6.7

The `kubeadp-agent` image now bundles OpenCode 2.6.7 (previously 2.5.1). No configuration change is needed. What changes for you:

- The first start upgrades the session database of the Agent. This upgrade cannot be undone: after a rollback to `2026.12.1` the old OpenCode may not read the sessions. Back up the sessions volume first if you need them.
- Subagents may start their own subagents by default (two levels instead of one).
- OpenCode GUI plugins and the web interface of `opencode serve` changed; the dashboard and `kubeadp-cli` are not affected.

## Per-Volume Persistence Deletion Policy

`Agent` and `AgentTemplate` now support setting the deletion policy per volume via `spec.persistence.sessions.deletionPolicy` and `spec.persistence.workspace.deletionPolicy` (`Delete` or `Retain`). The existing top-level `spec.persistence.deletionPolicy` is deprecated but remains valid as a fallback for any volume that does not set its own value, so existing resources keep their behavior across the upgrade.

Effective precedence is: `agent.<volume>.deletionPolicy`, then `agent.deletionPolicy`, then `template.<volume>.deletionPolicy`, then `template.deletionPolicy`, then `Delete`. Saving the Agent or Agent Template form writes the per-volume fields instead of the deprecated top-level field (leaving them omitted when inherited from a template).

## `kubeadp-cli` Server-Only Commands

`kubeadp-cli` now talks to the kubeadp server REST API using object names and the caller's own rights. Direct calls against an Agent pod (`127.0.0.1:4096` / `8002`) with worker job IDs are replaced by the corresponding operator server commands:

| Old command (direct Agent worker) | New command (through kubeadp server) |
|---|---|
| `kubeadp-cli --remote http://127.0.0.1:4096 job start <project> <prompt>` | `kubeadp-cli --agent <agent> job start <project> <prompt>` |
| `kubeadp-cli --remote http://127.0.0.1:4096 job status <job-id>` | `kubeadp-cli get job <job-name>` |
| `kubeadp-cli --remote http://127.0.0.1:4096 job log <job-id>` | `kubeadp-cli job logs <job-name>` |
| `kubeadp-cli --remote http://127.0.0.1:4096 job diff <job-id>` | `kubeadp-cli job diff <job-name>` |
| `kubeadp-cli --remote http://127.0.0.1:4096 job result <job-id>` | `kubeadp-cli job result <job-name>` |
| `kubeadp-cli --remote http://127.0.0.1:4096 job files <job-id>` | `kubeadp-cli job files <job-name>` |
| `kubeadp-cli --remote http://127.0.0.1:4096 job cat <job-id> <path>` | `kubeadp-cli job cat <job-name> <path>` |
| `kubeadp-cli --remote http://127.0.0.1:4096 job wait <job-id>` | `kubeadp-cli job wait <job-name>` |
| `kubeadp-cli --remote http://127.0.0.1:4096 job retry <job-id>` | `kubeadp-cli job retry <job-name>` |
| `kubeadp-cli --remote http://127.0.0.1:4096 job review <job-id>` | `kubeadp-cli job review <job-name>` |
| `kubeadp-cli --remote http://127.0.0.1:4096 quota show` | `kubeadp-cli agent quota <agent>` |
| `kubeadp-cli --remote http://127.0.0.1:4096 worker models` | `kubeadp-cli agent models <agent>` |

Inside an Agent, session, or job pod, `kubeadp-cli` automatically reads `KUBEADP_SERVER`, `KUBEADP_SERVER_CA_FILE`, and `KUBEADP_TOKEN_FILE`; no `auth login` is needed.

## Compaction Before a Retry Is On by Default

A kubeadp job is now compacted before it is restarted by a retry unless you
turn it off explicitly. This is governed by `beforeRetry` on
`Agent.spec.compaction` (on by default, inherited from the AgentTemplate, then
`KubeadpConfig.spec.agentDefaults`), by `Job.spec.compaction.beforeRetry`, or
by `compact: false` on a single retry request (or the
`kubeadp.io/retry-compact=false` annotation). A retry whose compaction fails
does not start and shows the error; only turning compaction off on the retry or
the job starts the job without compaction.

See the [Compaction](../features/compaction.md) reference for the full field
table and the per-engine support matrix.
