---
title: Changes in 2026.12.2
description: "Complete topic-by-topic reference of old vs new fields, paths, and behaviors when upgrading from 2026.12.1 to 2026.12.2."
---

# Changes in 2026.12.2

This reference pairs every breaking change and behavior change in `2026.12.2` with its `2026.12.1` equivalent. Follow the ordered steps in [Upgrade to 2026.12.2](./upgrade-2026.12.2.md) when performing the upgrade.

## The model is mandatory

Every new `Job`, `CronJob` template, and `AgentSession` must set `spec.model`; creation without one is refused (REST HTTP `400`, code `model_required`). Stored objects continue running until their spec is modified.

| Removed (`2026.12.1`) | New (`2026.12.2`) |
| --- | --- |
| `Agent` / `AgentTemplate` `spec.worker.defaultModel` | `spec.model` on the `Job`, `CronJob` template, or `AgentSession` |
| `KubeadpConfig` `workerDefaults.defaultModel` and `jobDefaults.model` | `spec.model` on the `Job`, `CronJob` template, or `AgentSession` |
| Annotation `kubeadp.io/model` | `spec.model` on the `Job`, `CronJob` template, or `AgentSession` |

- The tracker bridge requires `model` on every entry in `tracker.config.agents`.
- `kubeadp-cli job start` and `session apply` require `--model`. Use `kubeadp-cli agent models <agent>` to list models.
- Other `KubeadpConfig.spec.jobDefaults` fields (`effort`, `sandbox`, `proxy`, `hindsight`), which previously had no effect, now apply to every Job that does not set them itself.

## Left-over default Projects

Earlier versions created a `Project` named `default` (`spec.description: "Created for Agents without a Project"`) for Agents without one. Agents now explicitly name their Team and Projects, and nothing is auto-created. Delete unused `default` Projects after upgrading.

## Terms of service of the engine

Jobs always accept the terms of their engine. Sessions use `AgentSession.spec.acceptTerms` (mandatory, default `true`); with `false`, an Antigravity session does not start. Usage data sharing is separate and off by default (`Agent.spec.engineTerms.dataSharing`). See [Engines and models](./engines-and-models.md).

## Settings moved to Projects, Sessions, and Jobs

An Agent is the shared host; per-project and per-run settings now live on the `Project`, `AgentSession`, or `Job` (`CronJob` template).

| Old (`Agent` / `AgentTemplate`) | New (`2026.12.2`) |
| --- | --- |
| `spec.contexts` | `Project.spec.contexts`, `Job.spec.contexts`, `AgentSession.spec.contexts`; synced Git repos move to `Project.spec.repos` |
| `spec.skills` | `spec.skills` on `Project`, `Job`, or `AgentSession` |
| MCP servers in `spec.config` | `spec.mcpServers` on `Project`, `Job`, or `AgentSession` |
| `spec.worker.sandbox.roPaths` | `spec.grants.roPaths` on `Project`, `Job`, or `AgentSession` |
| `spec.worker.sandbox.envAllow` | `spec.grants.env` on `Project`, `Job`, or `AgentSession` |
| `spec.credentials` that are not engine sign-in | `spec.credentials` on `Project`, `Job`, or `AgentSession` |
| `spec.orchestrator.instructions.sessionsFrom` | `AgentSession.spec.instructions` |
| `spec.worker.remoteControl` | `AgentSession.spec.remoteControl` (on by default for Claude Code and Antigravity; Jobs have none) |
| `AgentSession.spec.grants.team` | Removed; sessions start Jobs through the server using `spec.access` |
| `spec.orchestrator.adoption` | Removed |
| `quota.provider.onStale` | Removed; an unreadable quota starts no Job |

Whoever writes `spec.credentials` must hold `get` on the referenced Secret. Credentials in `https://user:password@...` URLs for Git repositories, URL contexts, and skills are rejected by the API server; move them into `secretRef`.

## Folders of the workspace

Repositories, Jobs, and Sessions now live under their Project folder. See [Workspace layout](../concepts/workspace-layout.md).

| `2026.12.1` | `2026.12.2` |
| --- | --- |
| `/workspace/projects/<repository>` | `/workspace/<project>/contexts/<repository>` (old path is a symlink) |
| `/workspace/<repository>` (link) | No longer created; existing link stays unless a Project has that name |
| `/workspace/.agent-jobs/<repository>/<id>`, branch `agent-run/<id>` | `/workspace/<project>/jobs/<id>`, branch `job/<id>` |
| `/workspace/sessions/<name>` | `/workspace/<project>/sessions/<id>`, branch `session/<id>` |
| Job id: 8 characters | 12 characters |

- Existing Jobs keep their folder, branch `agent-run/<id>`, and id (including retries).
- Existing sessions keep `/workspace/sessions/<name>`, files, uncommitted changes, and conversation; they only receive an id.
- When two Projects contain a repository of the same name, `/workspace/projects/<name>` is not linked.
- `spec.project` must name a `Project` object; repository names accepted in `2026.12.1` are refused for new Jobs and retries of finished Jobs.
- Project names `projects` and `sessions` are reserved and must be renamed.
- `AgentSession.spec.grants.rwPaths: [/workspace]` opens all Jobs, Sessions, and repository sources; remove it when recreating sessions because a session's own folder is already writable and `contexts/` is readable.
- `repo-sync` clones into a new folder while `2026.12.1` checkouts stay in `/workspace/.roots` until no worktrees reference them.
- Sessions with `spec.repo` keep working as standalone clones outside the Project. To move to the Project repository, push work, delete the session, and recreate it without `spec.repo` (add `spec.repository` if the Project has multiple repositories).

## Every run has its own home

Every Job and AgentSession now receives its own private home directory and `/tmp`; it cannot see the Agent's home or another run's home. Create files such as `~/.config/...` inside the run, supply them as a context, or mount them outside `HOME` and grant them via `spec.grants`. Engine sign-in state and shared package caches (such as `~/.cache/pip`) remain available.

## `executorImage` removed

The separate executor image concept is removed; every Agent runs a single `spec.kubeadpImage` bundling `kubeadp-agent`, `kubeadp-cli`, and all engines.

- Removed: `Agent.spec.executorImage`, `AgentTemplate.spec.executorImage`, `kubeadp-init`, `--default-executor-image`, `KUBEADP_DEFAULT_EXECUTOR_IMAGE`, Helm `agent.executorImage`, and `ghcr.io/cjblackout/kubeadp-devbox`.
- Rebuild custom tools `FROM ghcr.io/cjblackout/kubeadp-agent:2026.12.2` and reference them via `spec.kubeadpImage`.

## `serviceAccountName` removed

`Agent.spec.serviceAccountName` and `AgentTemplate.spec.serviceAccountName` are removed. The operator always creates `kubeadp-agent-<name>` (truncated with a hash suffix for long names) with token automount disabled.

- Retarget custom `RoleBinding` subjects from your old ServiceAccount to `kubeadp-agent-<name>` (`kubectl get serviceaccount -l app.kubernetes.io/managed-by=kubeadp-operator`).
- Restart Agent deployments after upgrading so pods adopt the new account; until restarted, A2A mesh requests are refused.

## Sessions no longer get the account of the Agent

`AgentSession.spec.grants.serviceAccount` is removed. Every Job and AgentSession runs with its own ServiceAccount and receives only the rights declared in `spec.access` (see [Run access](./run-access.md)).

## Agent templates are types of Agents

- Set `spec.engine` on every `AgentTemplate`. A template without `spec.engine` resolves to `opencode`, so Agents with another engine receive `TemplateValid=False` (pod keeps running without updates).
- `AgentTemplate.spec.teamRef` now **reserves** the template for that Team instead of being ignored. Remove it if other Teams share the template.
- Lists (`credentials`, `plugins`, `extraPorts`, `imagePullSecrets`) on an Agent are combined with the template instead of replacing it. Exclude inherited entries with `spec.templateRef.omit`.
- `spec.workspaceDir` is optional everywhere (default `/workspace`). Move repeated template settings into `KubeadpConfig.spec.agentDefaults`.

## Jobs no longer use `templateRef`

`Job.spec.agentRef` is required and immutable. `Job.spec.templateRef`, `Job.status.templateRef`, and `Job.status.podName` are removed. Create an `Agent` from the template and point `Job.spec.agentRef` (and `CronJob.spec.jobTemplate.spec.agentRef`) to it. Delete finished template Jobs before applying CRDs.

Also remove `podSpec.systemContainers.openCodeInit` and `podSpec.systemContainers.gitInit` from Agents and templates; remaining keys are `contextInit`, `repoSync`, and `pluginInit`.

## Team fields trimmed

`Team.spec` now holds only `displayName`, `description`, and `a2a.enabled`:

- Removed: `spec.suspend`, `spec.defaults` (including `projects` and `quota`), `spec.a2a.maxMessageBytes`, and `spec.a2a.rateLimit`.
- `spec.a2a.enabled: false` is now enforced as deny rules blocking team members from messaging, replying to, or seeing each other in the directory regardless of `A2APolicy` allows.

## The memory bank is the bank of the Project

The memory bank always resolves from `Project.spec.hindsight.bank` (or the normalized Project name). Every `AgentSession` needs `spec.project` set.

Removed fields and flags:
- `spec.worker.hindsight.bank` (`Agent`, `AgentTemplate`) and `spec.workerDefaults.hindsight.bank` (`KubeadpConfig`)
- `spec.jobDefaults.hindsight.bank` (`KubeadpConfig`)
- `spec.hindsight.bank` (`Job`, `AgentSession`) and `spec.jobTemplate.spec.hindsight.bank` (`CronJob`)
- `status.hindsightBank`, `status.hindsightBankSource`, and condition `MemoryBankResolved` (`Agent`)
- `status.hindsightBankSource` (`Job`, `AgentSession`)
- `--hindsight-bank` CLI flag, `[worker] hindsight_bank` config key, and global `AGENT_RUN_HINDSIGHT_BANK`

## Sessions no longer recall memory

Sessions no longer recall Hindsight memory for themselves; they save the real user text and final assistant answer at the end of every turn when Project memory is enabled.

- `AgentSession.spec.hindsight.autoRecall` is removed.
- Turn saving off with `turnSync: false` on the session, Project, or worker.
- Jobs still recall at start/retry and save at completion.

## The Registry resource is removed

The `Registry` resource (`registries.kubeadp.io`) is removed. Delete it after upgrading: `kubectl delete crd registries.kubeadp.io`.

## Run access (`spec.access`)

`AgentSession`, `Job`, and `CronJob` (`jobTemplate`) gained `spec.access` and `status.access`. The chart adds `controller.access.grantAny` (default `false`), `controller.access.grantableRoles` (default `[]`), and `controller.access.apiAudiences` (for custom issuers such as EKS/GKE), plus `GET /api/v1/namespaces/{namespace}/access/roles`. See [Run access](./run-access.md).

## `spec.role` replaced by `spec.hosts`

| Old (`2026.12.1`) | New (`2026.12.2`) |
| --- | --- |
| `role: worker` | `hosts: [jobs]` |
| `role: orchestrator` | `hosts: [sessions]` |
| Unset / dropped | `hosts: [jobs, sessions]` |

- For an existing Agent without `spec.hosts`, template `spec.hosts`, or `status.hosts` whose Deployment exists, the controller reads `KUBEADP_ROLE` once (`worker` → `[jobs]`, `orchestrator` → `[sessions]`), writes `spec.hosts`, and emits `HostsMigrated`.
- `spec.orchestrator` is renamed to `spec.sessions` (kept deprecated for this release when `spec.sessions` is unset, raising `DeprecatedOrchestrator`). Setting both `spec.sessions` and `spec.orchestrator` is rejected.
- `AgentTemplate.spec.hosts` is a default, not a restriction (`RoleMismatch` removed). Changing it while workloads remain sets `HostsChangeBlocked=True`.
- `Team.status.orchestrators` is replaced by `jobAgents` and `sessionAgents`; members report `hosts`.

## Removed and moved fields

| Old field | New place / status |
| --- | --- |
| `spec.agentImage`, `spec.attachImage`, `spec.command` (`Agent`, `AgentTemplate`) | Removed; use `spec.kubeadpImage` |
| `spec.worker.defaultEngine` (`Agent`, `AgentTemplate`) | `spec.engine` (safeguard sets `EngineValid=False` / `EngineChanged` if unset and mismatched) |
| `KubeadpConfig.spec.workerDefaults.defaultEngine` | `KubeadpConfig.spec.agentDefaults.engine` |
| `spec.worker.maxParallel` (`Agent`, `AgentTemplate`, `KubeadpConfig.spec.workerDefaults.maxParallel`) | `spec.maxConcurrentJobs` |
| `spec.worker.jobsDirName`, `spec.worker.reposRoot` (`Agent`, `AgentTemplate`, `workerDefaults`) | Removed |
| `spec.webTerminal` (`Agent`, `AgentTemplate`) | Removed |
| `spec.orchestrator.webTerminal` (`Agent`, `AgentTemplate`) | Removed (`ttyd` removed; use session terminal bridge) |
| `spec.orchestrator.supervisor.legacySessionPrefix` (`Agent`, `AgentTemplate`) | Removed |
| `spec.orchestrator.supervisor.claudeConfigDir` (`Agent`, `AgentTemplate`) | Removed |
| `spec.worker.defaultBaseBranch` (`Agent`, `AgentTemplate`, `workerDefaults`) | `Project.spec.repos[].baseBranch` |
| `Agent.spec.share` | `AgentSession.spec.share` (leftover Agent share Secrets are deleted on reconcile) |

`spec.worker.proxy` is kept because it supports `secretKeyRef` (`ValueOrSecretRef`).

### Find objects using removed fields

```bash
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

kubectl get kubeadpconfig cluster -o json | jq -r 'select(
  .spec.workerDefaults.defaultEngine != null or
  .spec.workerDefaults.maxParallel != null or
  .spec.workerDefaults.jobsDirName != null or
  .spec.workerDefaults.reposRoot != null or
  .spec.workerDefaults.defaultBaseBranch != null
) | .metadata.name'
```

## OpenCode 2.6.7

The `kubeadp-agent` image bundles OpenCode `2.6.7` (previously `2.5.1`):

- First start upgrades each Agent's session database. This is **not reversible**: after rolling back to `2026.12.1`, old OpenCode may fail to read sessions. Back up the `sessions` volume first.
- Subagents may start their own subagents by default (two levels instead of one).
- OpenCode GUI plugins and the `opencode serve` web interface changed; the dashboard and `kubeadp-cli` are unaffected.

## Per-volume persistence deletion policy

`spec.persistence.sessions.deletionPolicy` and `spec.persistence.workspace.deletionPolicy` (`Delete` or `Retain`) replace the deprecated top-level `spec.persistence.deletionPolicy` (kept as fallback). Order: `agent.<vol> > agent.deletionPolicy > template.<vol> > template.deletionPolicy > Delete`.

## `kubeadp-cli` server-only commands

`kubeadp-cli` now calls the kubeadp server REST API using object names and caller rights instead of direct Agent worker URLs (`127.0.0.1:4096` / `8002`):

| Old command | New command |
| --- | --- |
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

Inside an Agent, session, or job pod, `kubeadp-cli` automatically reads `KUBEADP_SERVER`, `KUBEADP_SERVER_CA_FILE`, and `KUBEADP_TOKEN_FILE` without `auth login`.

## Compaction before a retry is on by default

Retries now compact the conversation first unless turned off via `Agent.spec.compaction.beforeRetry` (inherited from template, then `KubeadpConfig.spec.agentDefaults.compaction`), `Job.spec.compaction.beforeRetry`, `compact: false` on a retry request, or `kubeadp.io/retry-compact=false`. The value is read at retry time (a change to a finished Job is honoured on the next retry). If the compaction is refused, the retry does not start and the job is left in the state it had before the retry (a done job stays done); an antigravity compaction answered as a plain text prompt is retried up to three times first. See [Compaction](./compaction.md).
