# kubeadp — Specification

This document states what kubeadp is meant to do and the rules every part follows. The program in the agent container has its own detailed specification in [src/kubeadp-agent/SPEC.md](src/kubeadp-agent/SPEC.md).

## 1. Principles

### 1.1 The console can do everything the Kubernetes objects can

Anything that can be configured through a kubeadp object can be configured in the console, but in a more coherent and friendlier way.

- **Complete.** Every field of every kubeadp object has a control in the console. A field without one is a defect, not a limitation. The coverage test in `ui/src/forms` compares the forms with the CRD schemas and lists what is missing.
- **Coherent.** The console follows what a person wants to do, not the structure of the YAML. Settings that belong together are edited together, on the page of the object they affect. Related objects are linked in both directions.
- **Friendly.** Words instead of field names, choices instead of free text, sensible defaults, checks before saving, and errors that say what to do. The console states when a change takes effect and whether something restarts.
- **Same rules.** The console has no powers of its own. It writes the same objects as `kubectl`, and the API server and the admission rules decide in both cases. A change made with one is visible in the other.
- **Raw view as an addition.** The YAML of an object can always be seen and edited, but it is never the only way to change a field.
- **Honest.** What the user may not change is shown read-only with the reason. State shown in the console comes from the object's status.

### 1.2 What kubeadp is

kubeadp runs AI coding agents as Kubernetes workloads. The Kubernetes API is the only control plane: every agent, job and session is an object that `kubectl`, the console and the REST API can read and write. The system has no external databases; state lives in etcd and in the agent pods.

- Every capability is a Kubernetes object. There is no second registry of truth.
- Agents run as Deployments. A job runs on the worker of its Agent; the operator submits it to that worker. Deleting an object removes its workload.
- One controller (the operator) reconciles the objects; one server (the dashboard) exposes the REST API and the console; one binary (`kubeadp-agent`) runs inside every agent pod.
- Every rule in this document is testable against the running system; section 12 names the tests that prove each group of rules.

### 1.3 Naming

- Resource group `kubeadp.io`, version `v1alpha1`.
- User-facing text says **Antigravity**, never an abbreviation.
- An **Agent** is the running unit; an **AgentTemplate** is a reusable base configuration. A **Job** is one unit of work. An **AgentSession** is an interactive session on an Agent that hosts sessions.

### 1.4 Capitalisation in the console

- **Title Case** for everything that names a thing or an action: page titles, headings, navigation, tabs, buttons, menu entries, table columns, field labels, badges, dialog titles. Articles, conjunctions and prepositions of up to four letters stay lower case (a, an, the, and, or, of, to, in, on, for, with, by, from, per, via), except as the first or last word: "Delete Project", "Add to Team", "Time to Live".
- **Sentence case** for everything that is read as a sentence: descriptions, help texts, placeholders, tooltips, empty states, notices, errors, questions in dialogs. A full sentence ends with a full stop.
- **Proper names and abbreviations keep their own spelling**: Kubernetes, GitHub, OpenCode, Claude Code, Antigravity, API, URL, ID, YAML, JSON, CPU, A2A, OIDC, CIDR, MCP.
- **Objects are written as words**: Agent Template, Cron Job, Agent Session, A2A Policy, Service Account. The spelling of the kind (`CronJob`) appears only in YAML and commands.
- **Values of the user are shown exactly as stored**: names, namespaces, model ids, paths, labels, branches, commands.
- The text itself has the right case. Styles never change it (no `uppercase` or `capitalize`). Values of the API such as `self-terminated` or `claude-code` are shown through one shared table of labels ("Self-Terminated", "Claude Code").

### 1.5 Technical language

- The console uses established technical terms, labels, values and tables. It never paraphrases configuration as prose.
- Help text is at most one short line and states a fact the label does not. No paragraphs, no explanation of how the product works; that belongs into the documentation.
- The tone is formal. Labels are nouns or established terms, never a question or a half sentence: Scope, Cluster-Wide, Maximum Runtime, Idle Timeout, Retry Backoff, Termination Grace Period, Retention, Refresh Interval, Deletion Policy, Concurrency Policy, Optional Reference. Help texts use the same words for the same thing: `Immutable after creation.`, `Default: ...` for an empty field, `Select` for a choice, `Unlimited` or `Disabled` for zero.
- The repositories and all other inputs of a project are called Contexts and stand in one list. The API keeps them apart (`spec.repos`, `spec.contexts`).
- Empty states: a title and at most one short line.
- An agent hosts jobs, sessions or both; the console shows what the agent hosts without a "worker" or "orchestrator" prefix. A page shows only what applies to what the agent hosts.

### 1.6 Lists and navigation

- **Lists instead of cards.** Every resource list page (Jobs, Cron Jobs, Sessions, Agents, Templates, Projects, Teams) uses one shared table component (`ResourceTable`): one row per object, the name links to the detail page, sortable columns, filter, state, age, and icon row actions on the right with Delete last (deletions use the shared `ConfirmDialog`). A Namespace column is shown only when all namespaces are selected. Filters and sort state persist in URL search parameters. On phones each row becomes a compact two-line entry (name and state, then key values) without horizontal scrolling.
- **Structure of a form.** Every create and edit form has the same order: first the sections everybody fills in (`FormShell` sections without a `group`), always open, in the order a person decides: what, where, how. Below them the optional sections, closed and in named groups; each title says how many of its values are set. A few rarely used fields of a list entry stand in its Advanced part (`AdvancedPart`); no section is called Advanced. The bar with the button names what is still missing (each name leads to its field) and, once nothing is, what will be created.
- **Fields.** Every field has a label, its default as placeholder or in the hint, its unit in the control (durations have a number and a unit) and an example where the format is not obvious. What exists in the cluster is chosen from a list, with *Other* for a name that does not exist yet. The display name comes first and the object name follows it until it is changed by hand. A wrong character is reported while typing, a missing value after the first try to save; the message stands at the field and says how to fix it. An optional section with a wrong field opens by itself.
- **Lists in a form.** Entries stand in a table and are added in a panel below it (`ItemEditorTable`). A form is not sent while an entry is open, so nothing typed is lost.
- **Dialogs.** A dialog has one task: a title with the verb, one line on what happens, the fields, and a button that repeats the verb. The error of a refused request stands in the dialog and the input stays.
- **Names.** A job and a session show only their display name (without one, the object name) and their state in lists and headers. Object name, job ID, origin and the rest stand in the overview or the settings.
- **Filters.** Every filter has the buttons Apply and Clear, always visible; text, dropdowns and switches take effect together with Apply (or Enter) and are kept in the link. Text boxes and dropdowns never end in dots.
- **Controls.** Dropdowns, multiple choices, suggestions, menus and checkboxes are the components of the console (`Select`, `MultiSelect`, `ChipMultiSelect`, `DropdownMenu`, `Checkbox`) with one style for the open list (`lib/menuStyles.ts`); controls of the browser are not used.
- **Choice or text.** A value that the cluster or a fixed set determines is a dropdown: namespaces, agents, projects, teams, Secrets and ConfigMaps and their keys, secret stores, volumes, classes and drivers, models, branches, worktrees of jobs, capabilities, file modes. "Other" takes a value that is not listed, for example without the permission to read the list. A text box is for a value only the user knows: names, addresses, paths, commands, free text. Secrets and ConfigMaps that kubeadp, Helm or Kubernetes create for themselves are not offered.
- **One place to create.** The + in the page header creates; an empty list says what belongs there and has no second button.
- **Phone rows.** The state is at the end of the first line, or on the last line of its own; it never moves with the length of the other values.
- **Facts carry their label.** A page names its object once, by the display name (the object name is the tooltip). Its namespace stands once, as the labelled chip `FactChip` under the title; not in the breadcrumb, not in lists of one namespace, not in form footers. Values of a different kind never stand side by side without labels. The values of a list row, except the name and the state, are the same `FactChip`: with the label on a phone ("Engine | OpenCode"), only the value in a table, where the column header is the label.
- **Selection.** Jobs, sessions, projects and teams have a Select button beside the +. Only while it is on the rows have checkboxes and a bar with the count and one `Actions` menu for the selected rows; every action asks first.
- **Buttons.** Primary buttons have one colour. A page creates objects with one red button that is only a plus, the first of the actions; its tooltip says `New <Object>`, or `Create` when a menu offers several kinds. Delete (red), Suspend (yellow), Resume (green), Stop, Refresh, Raw and Edit are icon buttons with a tooltip. The run actions of a job are one `Actions` menu. Stop, Kill, Clean and every deletion ask first.
- **Namespace of a form.** A form starts in the namespace of the filter and does not ask for it; under All Namespaces it asks and starts with the last one that was selected. A missing value reads `<Field> is required.` in every form. Cancel in a changed form asks before the input is lost.
- **Search.** `Ctrl+K` or the button in the header searches agents, jobs, cron jobs, sessions, templates, projects and teams of all namespaces the caller may list.
- **Sidebar with collapsible sections.** Navigation is generated from one configuration list (`NAV_SECTIONS` in `Layout.tsx`): Dashboard alone at the top, then **Work** (Jobs, Cron Jobs, Sessions), **Agents** (Agents, Templates, Messaging), **Organisation** (Projects, Teams), and **System** at the bottom (Logs, Roles, Configuration). Sections can be collapsed with the choice remembered in `localStorage`; the section containing the open page is always expanded. The collapsed icon rail displays the same groups with dividers and tooltips. Page addresses stay unchanged, and page titles and breadcrumbs match the sidebar labels.

## 2. Objects and how they relate

### 2.1 Agent

An Agent is one AI agent service: a Deployment plus a Service running `kubeadp-agent`. Agents live in user namespaces, not in `kubeadp-system`.

Key spec fields (all validated by the CRD schema and the console):

| Field | Rule |
|---|---|
| `engine` | One of `opencode`, `antigravity`, `claude-code`. Selectable only on Agent/AgentTemplate — never per Job, never per session. |
| `engineTerms` | Optional data-sharing choice of the engine (`dataSharing`, default `false`). Inherited from AgentTemplate; Agent wins. |
| `hosts` | Subset of `jobs` and `sessions` (default both). Mutable; removing a host waits until no matching Job or AgentSession remains (condition `HostsChangeBlocked`). |
| `teamRef` | Required. Puts the Agent into a Team (§2.8). |
| `templateRef` | The template this Agent is an instance of (§2.2). |
| `projects` | At least one project reference (required, no default; the Projects must exist before the Agent is created) (§2.7). |
| — | Every Agent runs with its own ServiceAccount `kubeadp-agent-<name>`; the account cannot be chosen in the spec. |
| `workspaceDir` | Absolute path (starts with `/`). |
| `kubeadpImage`, `profile` | Container image running the daemon and optional agent profile. |
| `caBundle` | Custom CA bundle from a ConfigMap or Secret. |
| `port` | Server port, default 4096. |
| `persistence` | PVCs are always created; defaults 1 Gi sessions, 10 Gi workspace. |
| `suspend`, `standby` | Manual and automatic suspend (§3.1). |
| `plugins`, `config`/`configRef`, `credentials` | Injection into jobs and sessions; `config` (inline JSON) and `configRef` (ConfigMap) are mutually exclusive. Contexts, skills, MCP servers, instructions and grants belong to the Project, the Job, the Cron Job and the Agent Session (§2.7). |
| `maxConcurrentJobs` | Job start gate; unlimited when unset. |
| `quota` | Start-rate quota and provider quota (§6). |
| `compaction` | Conversation compaction (`auto`, `thresholdTokens`, `keepTokens`, `model`, `instructions`, `beforeRetry`) for every session and job on every engine; fields resolve per field Agent > template > `agentDefaults` > built-in; `beforeRetry` defaults to true (a job is never restarted without compaction unless asked). A job overrides one run with `spec.compaction.beforeRetry`, read at retry time (a change on a finished Job is honoured on the next retry). Engines that cannot apply a field report `CompactionPartlySupported` (`True` naming the unsupported fields). A refused compaction (antigravity) restores the job to its pre-retry state (a done job stays done) and names `--compact off` as the way out; an antigravity compaction answered as a text prompt is retried up to 3 times first. |

Agent status carries: `deploymentName` (`{agent}-server`), `serviceName` (`{agent}`), `url`, `ready`, `suspended`, `idleSince`, `hosts`, the effective `engine`, `worker` (the daemon's own view: capacity, disk, toolchains, models, quota, projects, instructions), `quota`, `team` (group, secret name, members), `inherited`, `orchestrator`, and `hindsightMemory` (last successful save, items waiting, last error, mirroring the worker's `hindsight_memory`).

Conditions on an Agent: `Ready`, `WorkerReachable`, `WorkerSyncStale`, `InstructionsLoaded`, `MountsVisible`, `StorageBounded` (a volume holds more than its claim size — `status.capacity`, else `spec.resources.requests` — measured hourly), `StorageExpansion` (PVC expansion progress or blocker; removed when sizes match), `TemplateValid`, `SandboxReady` (while `False`, new Jobs stay `Queued`), `EngineSetupRequired` (`True` with `SetupRequired`/`SetupBlocked` or `False` with `Ready` when reported by `engine_setup`), `CompactionPartlySupported`, `HostsChangeBlocked`, `DeprecatedOrchestrator`, `QuotaOK`/`QuotaWarning`/`QuotaDenied`, `A2AReady`, `UpdatePending` and `ReconcileError`. The `Ready` condition follows `status.ready`: a currently failing init container overrides it with reason `InitFailed` and the termination message (an init container that failed and then succeeded again in the same pod, and terminating or replaced pods, do not count); otherwise it is `True` with reason `Ready`, or `False` with reason `Suspended`, `DeploymentNotFound`, `DeploymentNotReady` or `WorkerNotReady`, mirroring why `status.ready` is false. A changed pod template of an Agent waits while jobs run (`UpdatePending`, at most `spec.updatePolicy.maxWait`, default 60m, inherited from the template); meanwhile new Jobs stay `Queued`, and the annotation `kubeadp.io/update-now` ends the wait. `WorkerReachable` is the single reachability source for the Job and AgentSession controllers.

### 2.2 AgentTemplate

An AgentTemplate is a type of Agent (engine, default `hosts`, and the settings that belong to them, including `kubeadpImage` and `caBundle`); an Agent is an instance of it. A template without a scope is for every Agent of its namespace; `spec.teamRef` or `spec.projectRef` (not both) reserves it for the members of one Team or Project. Engine and scope must agree, otherwise the Agent gets `TemplateValid=False` (`TemplateNotFound`, `EngineMismatch`, `OtherTeam`, `OtherProject`) and its running pod stays unchanged. `spec.hosts` on a template is a default, not a restriction.

Order of values: Agent, template, `KubeadpConfig.spec.agentDefaults`, built-in default. Lists with named entries (credentials, plugins, extraPorts, imagePullSecrets) are combined and the Agent's entry wins; `spec.templateRef.omit` leaves entries of the template out. `config`/`configRef` of the Agent replace the template's completely; blocks such as `podSpec`, `quota` and `persistence` are merged field by field. `status.inherited` lists every inherited value and its source.

### 2.3 Job

A Job is one unit of work, bound one-to-one to a job on the Agent's worker. `spec.agentRef` is required and immutable; a Job that names no Agent fails with reason `AgentRequired`. The operator submits the job to the Agent's worker over its API; the worker's job id appears in `status.jobId`.
A Job may carry `spec.displayName` (optional human-readable name, at most 128 chars, changeable at any time without restarting the Job). A console or API create that sends a display name and no name lets the server derive the object Name (`<display name as DNS label>-<agent name>`, shortened with a hash suffix past 63 chars); an explicit name is kept as-is.

A Job has no engine of its own — it uses the engine of its Agent.

A Job and a CronJob template name their model (`spec.model`, mandatory). Neither the Agent nor the cluster configuration has a default model. A review or fork of a job keeps the model of that job unless the request names another.

Phases: `Pending`, `Queued`, `Running`, `Completed`, `Failed`. Conditions: `Queued`, `ConfigValid`, `Succeeded`, `Stopped`, `JobLost`, `JobStalled`, `ActionQueued`, `AgentAvailable`, `QuotaDenied`, `MemoryReady`, `WorkerReachable`, `WorkerSyncStale`, `ReconcileError`.

Start options in the spec map one-to-one to worker start options: `project`, `repository`, `gitRef`, `model`, `effort` (`low`/`medium`/`high`/`max`), `sandbox`, `addDirs` (max 32), `plan`, `printTimeout`, `hindsight`, `proxy`, `fromWorktree`, `fromPatch`, `maxRuntime`, `timeout`, `contexts` (inline files, Git repositories and URLs that become part of the job's worktree or prompt; see `Job.Spec` in `api/v1alpha1/job_types.go`). Per-run fields include `stallPolicy`, `grants`, `skills`, `mcpServers`, `instructions`, `compaction` (`beforeRetry`), `credentials` (max 12), and `access`.

Job status also reports the effective Hindsight bank (`hindsightBank`, always the bank of its Project) and the job's own observed `hindsightMemory` (bank, last successful save, waiting items, last error) mirrored from the worker API on every sync.

### 2.4 CronJob

A CronJob creates Jobs on a schedule. `schedule` (cron), `timeZone`, `concurrencyPolicy` (default `Forbid`), `startingDeadlineSeconds`, `maxRetainedJobs` (blocks creation, does not delete; default 10), `skipOnFailure`, `suspend`, `jobTemplate`. A manual trigger is the annotation `kubeadp.io/trigger=true` or `POST /trigger`. Generated Jobs are named `{cronjob}-{unix-timestamp}` and labelled `kubeadp.io/cronjob={name}`. A CronJob never deletes Jobs; cleanup is a KubeadpConfig rule (§2.9).

### 2.5 AgentSession

An AgentSession is a supervised interactive session on an Agent that hosts sessions. Rules:

- An Agent hosts jobs, sessions or both (`spec.hosts`, default both). Sessions exist only on Agents that host sessions, jobs run only on Agents that host jobs.
- `spec.agentRef` is immutable; the session name must not look like a worker id (8 or 12 hexadecimal characters are forbidden).
- A session may carry `spec.displayName` (optional human-readable name, at most 128 chars, changeable at any time without restarting the session). A console or API create that sends a display name and no name lets the server derive the object Name (`<display name as DNS label>-<agent name>`, shortened with a hash suffix past 63 chars and so never a bare 8-hex or 12-hex run id); an explicit name is kept as-is.
- Sandbox grants require `sandbox: true`; grant paths are absolute and never `/`, `/proc`, `/dev` and never contain `...`.
- `start`, `stop`, `restart`, log, files, cat, message and the terminal subresource follow the daemon's session API (see [src/kubeadp-agent/SPEC.md](src/kubeadp-agent/SPEC.md) §4, §5.4).
- Engine and repository settings include `baseBranch`, `sessionId` (engine conversation ID), `remoteName`, `remoteControl`, and `claudeArgs`.
- Supervisor tuning fields: `readinessPollSecs`, `hangTimeoutSecs`, `killGraceSecs`, `maxCrashes`, `crashWindowSecs`, and `failedCooldownSecs`.
- `spec.share` enables a shareable terminal link at `/s/{token}` (condition `ShareReady`, §8.5).
- A session always runs the engine of its Agent.
- A session names its model (`spec.model`, mandatory).
- The memory bank of a job or session is always the bank of its Project (`Project.spec.hindsight.bank`, or the Project name when empty). There are no default banks and no overrides. A running job or session keeps its bank until it ends or is retried. Status reports `hindsightBank` and the session's own observed `hindsightMemory` (bank, last successful save, waiting items, last error) mirrored from the sessions API.
- Sessions never recall Hindsight memory for themselves: a turn's start only records the real user text, and the end of the turn saves that text with the final assistant answer. Saving is on by default once the Project has memory enabled (`turnSync` can switch it off). The end of a session saves the turns that were not saved before; `autoRetain` decides this on its own (default: the value of `turnSync`). `tag` is set on every saved document (session > Project > Agent). Jobs, by contrast, still recall at the start (and on retry) and save at the end; see [src/kubeadp-agent/SPEC.md](src/kubeadp-agent/SPEC.md) §13.
- Address and API key of the memory come from the merged worker configuration (Agent > AgentTemplate > KubeadpConfig `workerDefaults.hindsight`), for jobs and sessions alike; without an address the agent uses its built-in one. The condition `Memory` of a session follows the observed saves: `Configured`, `NotEnabled`, `NothingSavedYet` (`Unknown`: no address is configured and no turn has been saved yet), `AddressMissing` (`False`: the built-in address fails; the message names the fields to set) and `SavesFailing`. It never stops the session.

### 2.6 A2APolicy

An A2APolicy is a namespaced set of ordered messaging rules. Each rule has `effect: allow|deny`, `from`/`to` selectors (team, agent, role, principalKind `agent|session|job`, labels, SPIFFE id — at least one field), the actions it covers (`send`, `reply`, `read-task`, `list`, `interrupt`, `jobs:start`, `jobs:control`), an optional CEL `when` expression over request, sender and target, and an optional TTL. Evaluation: deny wins; a request matching no allow is denied. Status: `Ready` condition, `bundleRevision`, `error`.

### 2.7 Project

A Project is a namespaced bundle of shared agent configuration: `displayName`, `description`, `repos`, `contexts`, `skills`, `mcpServers`, `plugins`, `credentials`, `grants`, `instructions`, `externalSecrets`. Every Agent names at least one project (`spec.projects`, required; there is no default, so the Projects must exist before the Agent is created). The controller maintains only the `Valid` condition; the Agent controller takes over the Project's repositories and plugins, and every run of an attached Agent gets the Project's contexts, skills, MCP servers, instructions and grants (a same-named entry of the run wins). `Valid` is `False` with reason `GitSecretUnresolved` when a Git context names a Secret that no repository under `spec.repos` uses for the same host, and with reason `GitSyncIgnored` when a Git context has `sync` enabled (a sync is honoured only for repositories under `spec.repos`; a run fetches the repository of a context once when it starts). A run of a Git context whose Secret is unresolved fails with `ContextError` naming `spec.repos` of the Project as the remedy. Job project resolution: `spec.project` must name a Project attached to the Agent; the repository comes from the Project (`spec.repository`, else the Project's only repository, else the empty repository named after the Project).

### 2.8 Team

A Team is a namespaced record of a group of Agents: `displayName`, `description`, `a2a` (enabled). Agents reference it with `spec.teamRef`. The controller maintains status only (`Ready`, `MembersReady`, `A2AReady`); a finalizer blocks deletion while members exist. Every Agent has its own API token Secret (`<name>-kubeadp`, key `api-token`) read only by the controller, the server and that Agent; there is no shared team Secret. The team is the default messaging domain of the A2A mesh (§7), which authenticates through the server as the central authority.

| Caller | Target | Credential | Allowed Endpoints |
|---|---|---|---|
| Controller / kubeadp server | Agent `/api/v1/*` and `/api/v1/a2a/deliver` | That Agent's own `<agent>-kubeadp` `api-token` | All operator routes on that Agent only (`401` for any other Agent's token) |
| Run (session or job) | kubeadp server `POST /api/v1/namespaces/{ns}/jobs` | Run's pod-bound `kubeadp-mesh` ServiceAccount token | Create jobs in its own namespace, impersonating the run SA (`jobs:start` + `create jobs`; restricted options/contexts checked) |
| Run (session or job) | kubeadp server `/api/v1/a2a/v1/{directory,messages,read,audit}` | Agent's pod-bound `kubeadp-mesh` token | A2A mesh routes authorized by `A2APolicy` |
| Run (session or job) | Own Agent HTTP listener (`127.0.0.1`) | None | No route: a run token is not accepted (`401`). Hooks and MCP tools of a run use the Unix delivery socket |
| User / `kubeadp-cli` | kubeadp server `/api/v1/*` | Kubernetes bearer token or OIDC cookie + CSRF header | Routes authorized by `SubjectAccessReview` |
| Probes | Agent `/healthz`, `/readyz` | None | Liveness and readiness only |

### 2.9 KubeadpConfig

A cluster-scoped singleton named `cluster`: `clusterDomain`, `systemImage` (image for internal containers), `workerDefaults` (cluster-wide worker settings, lowest stall-policy precedence), `jobDefaults` (effort, sandbox, proxy and memory of Jobs whose own spec and Agent set none), `observability` (OpenTelemetry tracing configuration), `a2a.audit.enabled` (A2A audit recording, default off), `ttlSecondsAfterFinished` and `maxRetainedJobs` (per-namespace Job cleanup).

### 2.10 Annotations and Labels

User-facing annotations and labels on kubeadp objects:

| Key | Kind | Meaning |
|---|---|---|
| `kubeadp.io/stop` | annotation | Stop a running Job (`"true"`). |
| `kubeadp.io/retry`, `kubeadp.io/retry-prompt`, `kubeadp.io/retry-compact` | annotation | Retry a Job with a nonce, optional prompt, and optional compaction override. |
| `kubeadp.io/trigger` | annotation | Trigger a CronJob immediately (`"true"`). |
| `kubeadp.io/update-now` | annotation | End an Agent's `UpdatePending` wait. |
| `kubeadp.io/retain-worker-job` | annotation | Keep the worker job on Job deletion (`"true"`). |
| `kubeadp.io/last-connection-active` | annotation | Heartbeat keeping a standby Agent awake during terminal attach. |
| `kubeadp.io/project` | annotation / label | Project fallback annotation or project label linking resources. |
| `kubeadp.io/quota-override`, `kubeadp.io/quota-audit` | annotation | Admit a Job start despite a provider quota violation (`"true"`), or record quota audit decisions. |
| `kubeadp.io/tracker-task`, `kubeadp.io/tracker-url`, `kubeadp.io/tracker-reported` | annotation | External tracker link and write-back state (§13). |
| `kubeadp.io/adopted` | label | Marks a Job adopted from an existing worker job. |
| `kubeadp.io/quota-warning` | label | Marks a Job held by a provider quota warning. |
| `kubeadp.io/origin`, `kubeadp.io/origin-session` | label | Origin metadata for a Job started from another run or session. |
| `kubeadp.io/forked-from`, `kubeadp.io/reviewed-from` | label | Source Job of a fork or review Job. |

Controller-managed hashes, timestamps and boot ID annotations are internal and are not set by users.

## 3. Lifecycle

### 3.1 Agent lifecycle

- Creating an Agent creates a Deployment and a Service; the pod runs `kubeadp-agent run` with `KUBEADP_HOSTS` listing what it hosts (`jobs`, `sessions`, or `jobs,sessions`). Owner references tie pod resources to the Agent.
- Changing spec data that the pod consumes rolls the pod; injected ConfigMaps (repo-sync, instructions) are data-owned by the controller.
- `spec.suspend: true` scales the Deployment to zero; `suspend: false` restores it. `standby.idleTimeout` auto-suspends after idle; any new job auto-resumes. An active web terminal or CLI attach prevents auto-suspend through the heartbeat annotation `kubeadp.io/last-connection-active`.
- Deleting an Agent removes its access bindings, then its server pod, and only then the rest (finalizer `kubeadp.io/agent`, at most 90 s if the pod does not end). Its volumes go with it, or stay with `persistence.deletionPolicy: Retain`. Its sessions are deleted; a running Job whose Agent stays missing fails with reason `AgentNotFound`.

### 3.2 Job lifecycle

1. `Pending` — controller decisions (quota gate, reachability gate, submission to the worker).
2. `Queued` — held by the controller until the Agent has capacity (`maxConcurrentJobs`) or its start-rate quota allows the start.
3. `Running` — the worker runs the engine; `status.startTime` starts any `spec.timeout` clock.
4. `Completed` or `Failed` — terminal; conditions say how it ended. A non-done ending carries its cause: the worker records one line on the job row (the engine's error text, or `stopped by user` / `timed out (max runtime reached)` for a stopped or timed-out job), and the terminal `Succeeded`/`Stopped` condition message appends it after `Job finished with status <status>` / `Job stopped with status <status>`. `kubeadp-cli job get` and `job result` of such a Job exit `1` and print the cause; a done Job exits `0`.

Rules that must always hold:

- A Job that was submitted to the worker but whose start has not answered yet (for example because the Agent is still preparing it — memory recall, worktree — longer than the operator's submit timeout) stays `Pending` with `Ready` reason `AgentPreparing`, and the operator re-checks it quickly (every 2 s) instead of the bounded backoff of other transient submit errors (`SubmitRetrying`). The repeated start request carries the same idempotency key, and the Agent answers it at once — idempotent when the job was already launched or reached a final state, `409 start_in_progress` while it is still preparing.
- A non-terminal Job whose worker is unreachable is re-checked with bounded backoff (max 30 s), never dropped.
- A stalled job (no progress for the stall threshold — default 20 m — and no busy child) is retried with backoff (default 2 retries); after the last retry it fails with reason `JobStalled`. Policy precedence: Job > Agent/template > KubeadpConfig `workerDefaults` > built-in defaults.
- A Job the worker no longer knows fails with worker status `lost` (condition `JobLost`). A job or retry that is still starting its engine counts as alive.
- A Job that ended `self-terminated` (or was given up as `lost`) because its Agent restarted is compared with its worker job after the restart: when the worker runs the job again, the Job returns to `Running` with the `Ready` reason `JobResumed` — the `completionTime` is removed, the first `startTime` is kept, and the timeout and stall clocks go on. The comparison is triggered by a change of the Agent's server pod and by the periodic re-check inside the 24 h reopen window (immediately after a controller restart). A Job the user stopped or killed, or that ended `done` or `failed`, is never reopened, and a Job whose worker job stays ended keeps its state.
- A retry request that waits (`ActionQueued`) for a job the worker runs again is answered as done by the resumed run; no second turn starts. A retry with a prompt delivers the prompt to the running job as a message, once; while that fails the request stays queued. The Job counts against the capacity of the Agent once.
- Exceeding `spec.timeout` stops the worker job and completes the Job with condition `Stopped`, reason `Timeout`; the worker enforces the same timeout one minute later as a backstop.
- `kubeadp.io/stop=true` stops a running Job; `kubeadp.io/retry=<nonce>` (with `kubeadp.io/retry-prompt`) retries it.
- `spec.actionRequests` (append-only, max 100, executed once per id) drive worker actions: retry, kill, interrupt, pause, resume, message, compact, fork, revert, unrevert, commit, discard, review, clean. The controller mirrors results into `status.actions`.
- Pausing a Job stops the running turn via interrupt (preserving the worktree and conversation), stores `run_meta.paused` and `paused_at`, reports worker status `paused` (non-terminal), frees the parallel slot, pauses stall and timeout clocks, holds messages in the queue until resume, and survives worker restarts. Resuming needs a free slot (same rules as retry) and delivers held messages once in order.
- Deleting a Job kills and cleans the worker job (finalizer `kubeadp.io/worker-job`); the annotation `kubeadp.io/retain-worker-job: "true"` keeps it. A down worker does not block deletion: the job id is stored in `kubeadp.io/pending-job-cleanups` on the Agent (bounded, survives operator restarts) and cleaned once the worker is reachable again. Only ids bound to a deleted Job are queued; retained, adopted, foreign jobs, and shared worktrees are never cleaned.

### 3.3 Session lifecycle

- Creating an AgentSession assigns `status.id` (12 random hexadecimal characters), resolves the repository of its Project once and records folder, repository, branch and base branch in the status; the agent creates the repository and starts the session. Without an unambiguous repository the session stays `Pending` (`ConfigValid=False`, reason `RepositoryRequired`). A session waits for its folder: it never starts in another one, and an Agent created together with a session starts once.
- The log of a session is a list of events (start, exit with its reason, turns, compaction, sign-in, Remote Control), keeps the newest 2000 and survives a restart of the Agent. The output of the terminal is not part of it.
- A `spec.instructions` change rolls the pod of the session, as does `spec.repo` of 2026.12.1, whose clone init container keeps the folder in step with the setting: an unchanged repository is left untouched; a clone from before the marker (2026.12.x) records the requested ref and touches nothing; a changed url moves the old clone aside in the same directory (named with the time, never deleted) and clones the new one, named on the `RepositoryInSync` condition (reason `MovedAside`) and in one event; a changed ref is fetched and checked out only when nothing can be lost (no uncommitted changes, no untracked files, no commit that no remote branch has, also not on the local branch the switch would reset), otherwise nothing is changed and `RepositoryInSync` stays `False` (reason `RefChangeBlocked`) naming the reason and the way out. Deletion removes the session from the daemon and deletes its folder. While the agent is suspended or its worker unreachable the daemon cannot confirm the removal, so the session stays in phase `Pending` (`Supervised=False`, reason `DeleteWaitingForAgent`) until the agent is back and has confirmed it; when the agent is deleted or gone, its sessions are released at once without waiting.
- Terminal cockpit: `GET /api/v1/namespaces/{ns}/agentsessions/{name}/terminal` is a WebSocket bridge to the daemon (read-only with `get`, read-write with `update`).
- Session and job state survive a pod restart only with Agent persistence enabled.

## 4. Engines and what each supports

Three engines ship: **Antigravity**, **Claude Code** and **OpenCode**. The worker exposes the same HTTP surface for every engine; what an engine cannot do natively is emulated where possible. A route that an engine does not support answers `501` with `code: unsupported`. The capability table per engine (authoritative in [src/kubeadp-agent/SPEC.md](src/kubeadp-agent/SPEC.md) §3.5):

| Surface | Antigravity | Claude Code | OpenCode |
|---|---|---|---|
| job start/status/list/kill/retry/events/result | native | native | native |
| workspace ops (diff, commit, files, todo…) | native | native | native |
| sessions (start/stop/restart/log/message) | emulated | native | emulated |
| interrupt, pause, fork, revert | emulated | emulated | emulated |
| compact | native | native | native |
| A2A message injection (`hook`, `tool_result`, `idle_turn`) | native | native | native |
| permissions endpoint | unsupported | unsupported | unsupported |
| native engine login (§8.3) | yes | yes | yes |

The conformance suite (§12) runs the same cases against every engine and must pass for a new engine to be registered.

### 4.1 Engine setup

Agents run headlessly: no session or job may wait silently at an interactive prompt of its engine. Jobs always accept the terms of their engine. A session accepts them with `AgentSession.spec.acceptTerms` (mandatory, default `true`); only a refusal is rendered (`accept_terms: false`), and an Antigravity session with it does not start. When `spec.engineTerms` is set on the Agent or its template, the operator forwards `engine_terms.data_sharing`; when unset, the key is not emitted. When `engine_setup` is omitted or empty in `GET /api/v1/info`, no `EngineSetupRequired` condition is set.

## 5. Workspace and Git sync

Every Project of an Agent has a folder in the workspace:

- `<workspaceDir>/<project>/contexts/<context>` holds the files of a Project repository at its latest synced commit (written by `repo-sync` only, read-only for jobs and sessions).
- `<workspaceDir>/<project>/jobs/<id>` is a job's Git worktree on branch `job/<id>`.
- `<workspaceDir>/<project>/sessions/<id>` is a session's own Git repository on branch `session/<id>`.
- `<id>` is 12 random hexadecimal characters (`status.jobId` on a Job, `status.id` on an AgentSession).
- A Project without repositories gets an empty repository `<workspaceDir>/<project>/contexts/<project>` with one commit on `main`. The project names `projects` and `sessions` are reserved (`Valid=False`). When the Project later gets a repository of that name, `repo-sync` replaces the folder with its link only when it is untouched; any other folder is kept and the sync fails with the cause and the remedy. Until then a Job or Session on that repository is refused. When the Project loses that repository, it gets an empty one again; the source of the removed one is not changed.
- `<workspaceDir>/projects/<name>` (the 2026.12.1 repository path) is kept as a symlink to the new folder unless several Projects share that repository name.
- `repo-sync` fetches every repository into one source repository (only `repo-sync` writes to it; no object is ever deleted). Jobs borrow objects through `<workspaceDir>/.agent-repos/<project>/<context>.git` and sessions borrow from the source.
- When `git.recurseSubmodules` is `true`, `repo-sync` validates `.gitmodules` (allowed protocols and in-checkout paths only; credentials stay scoped to the repository host) and initializes submodules recursively with the repository's depth before flipping the symlink; on failure the previous checkout stays active. Job worktrees and session folders populate submodules offline from the synced checkout without repository credentials. When `false`, no extra Git call is made.
- A Project's Git contexts are cloned by an init container and kept current by a `repo-sync` sidecar (default period 300 s, minimum 30 s, policy `HotReload`); tokens come from the Git context's `secretRef` and are never on the sandbox allow-list.
- One credential per Git host: repo-sync gets a per-repository token; the worker gets its own credential set for fetches.
- A fork creates a real git worktree at the source HEAD and a finished job record pointing back (`forked_from`).

## 6. Quota

Two independent quota layers exist:

- **Start-rate quota** (per Agent, `spec.quota`): `maxJobStarts` jobs per `windowSeconds` (max 86 400). Denied starts record condition `QuotaDenied`. `status.jobStartHistory` lists recent starts. A namespace admin can override via the `quota-override` route.
- **Provider quota** (worker-side): the daemon tracks provider usage (five-hour and weekly windows), reports it through `GET /api/v1/quota`, refreshes on demand (rate-limited), and enforces a mode `off|audit|warn|strict` with pacing, reserves and staleness rules (see [src/kubeadp-agent/SPEC.md](src/kubeadp-agent/SPEC.md) §5a). A snapshot past its window reset is stale: the worker marks it, the operator mirrors it into `status.quota`/`status.worker.quota` and evaluates only the windows that are still running; a stale or unreadable provider quota never starts a Job — `Warn` holds it (starting it by itself when a refresh brings the current period and the quota allows it) and `Strict` refuses the start — and the dashboard and `quota show` display it as stale until a refresh replaces it.

## 7. Messaging between agents

Agents exchange messages over the A2A mesh (full rules in [src/kubeadp-agent/SPEC.md](src/kubeadp-agent/SPEC.md) §7):

- Identity: every Agent, session and job is a mesh principal with a ServiceAccount; tokens are audience `kubeadp-mesh`, verified by the operator (`TokenReview`) against the policy bundle.
- Authorization: the operator compiles all A2APolicy objects plus built-in team rules into one policy bundle; deny wins, no matching allow is a deny. Members of the same team send, reply and read each other's tasks through the controller-created team policy, but a Team with `spec.a2a.enabled: false` compiles to deny rules that stop those actions regardless of any allow rule.
- Sending: the `mcp-a2a` tool set inside the agent harness (send_message, reply, get_task, wait_message). Messages are direct (one named recipient), never broadcast. Sends are relayed through the operator at `POST /api/v1/a2a/v1/messages`: the server checks the sending run belongs to the authenticated Agent, resolves the target run, applies policy, stamps the sender, writes audit and hands the message to the receiving Agent's worker over its `a2a.deliver` capability.
- Delivery: messages queue in the recipient's inbox and are injected at the next safe boundary (hook, tool result, idle turn). Nothing is killed to deliver a message; interrupt escalation is a policy action and is stripped from peer sends.
- Limits: message text max 8192 bytes, 8 queued messages/8 KiB per recipient, 30 messages per minute per sending run and per receiving run (300 per Agent), hop cap 4, inbox TTL 3600 s.
- Audit: metadata-only, off by default (`KubeadpConfig.spec.a2a.audit.enabled`), 14-day retention, streamed to the operator, readable at `GET /api/v1/a2a/v1/audit`.

## 8. Identity, login, authorization and sandbox

### 8.1 Caller identity

- REST callers authenticate with a Kubernetes bearer token (TokenReview) or, when `server.auth.oidc` is enabled, an external OIDC id token. The plain review without audiences runs first; a token it does not accept is reviewed once more with audience `kubeadp-server` and admitted only if that review authenticates and reports exactly that audience — this is the token the controller projects into every Agent for the control plane. Tokens of any other audience (such as `kubeadp-mesh`) stay refused. The server acts as the caller (impersonation) and checks every route with a SubjectAccessReview.
- Mesh principals authenticate with their ServiceAccount tokens (audience `kubeadp-mesh`) on the operator A2A routes (`/api/v1/a2a/v1/*`) only; on the Agent `/api/v1` API every mesh token is refused (`401 unauthorized`), and cross-job worktree reads go through `POST /api/v1/a2a/v1/read`.

### 8.2 Authorization

- Every REST route has exactly one rule in the route authorization table (default deny). A route without a rule is refused. 401 for unauthenticated callers, 403 for callers without permission.
- The console user sees the full-screen login until the server accepts the caller.
- A refused list is not announced as a notice; the page shows one line with the missing right, and a list over all namespaces leaves out the namespaces the caller may not read. Changes and reads of one object still announce a refusal.

### 8.3 Engine login

- Antigravity, Claude Code and OpenCode all support native interactive login through the worker (`/api/v1/auth/*` routes and `kubeadp-cli job auth`); one flow per engine at a time.
- The sign-in belongs to the Agent, one per engine; sessions and jobs hold copies. A sign-in or a renewal, wherever it happens, reaches the Agent and all its runs within seconds; the newest valid one wins, and an empty, expired or older copy never replaces it.
- A signed-out session reports `EngineSignedOut`. A Claude Code session that lost its sign-in (an authentication error, or Remote Control off for 30 s after it was on) restarts once when it is idle and the Agent has a newer sign-in, and continues its conversation. An Antigravity session that waits at the sign-in screen, or whose Agent was signed out, restarts the same way.
- Signing out on the Agent removes the sign-in from all its runs.

### 8.4 Sandbox

- Job and session commands can run sandboxed (`spec.sandbox`, `spec.sandbox: true` for session grants). Backends: the host runtime, gVisor or Kata, detected per node.
- Sandboxed processes see a reduced filesystem (read-only root, hide paths) and a filtered environment (allow-list; operator tokens, Git credentials and root-key-style files are hard-denied). The default read-only list is `/usr`, `/lib`, `/lib64`, `/bin`, `/sbin`, `/etc`, `/opt/tools` and — on OpenCode Agents — the prebaked dependency tree `/opt/opencode-deps`, which the seeded opencode config dir links into instead of copying (missing read-only paths are skipped with a note and never fail the start). Network isolation is opt-in (`relay` mode); pod NetworkPolicies restrict cluster egress.
- In `relay` mode a run's egress goes through a filtered proxy that runs in a separate process in the Agent pod's network namespace (never inside a run namespace), refuses loopback and link-local destinations, holds no run credential, and dies with the launcher that started it; the launch fails closed if the proxy does not come up. Helper processes a run spawns (for example `git` in a worktree) do not mount the run's message-socket or per-run credentials folders, so a job ending while a helper runs cannot fail the helper. Leftover per-run message-socket folders are swept by the daemon at startup and periodically; the folder of a running job or session is never removed.
- The API bearer file and all mesh token material are hidden from sandboxed agents and cannot be re-exposed via grants.
- Every run (`AgentSession` or `Job`, including Jobs created from a `CronJob`) receives short-lived tokens of its own ServiceAccount through the daemon: a private per-run directory on a tmpfs (directory `0700`, files `0600`) with `server-token` (audience `kubeadp-server`, the credential the run's `kubeadp-cli` presents on the operator REST API, exported as `KUBEADP_TOKEN_FILE`) and, for a run with granted `spec.access`, `token`, `ca.crt` and a `kubeconfig` using `tokenFile` (audience of the API server, mounted read-only into the run with `KUBECONFIG` set). Agents themselves never carry `spec.access` or `status.access`; their `kubeadp-agent-<name>` ServiceAccount is used only for the pod and its A2A identity. The controller issues (3600 s) and renews the tokens (at one third of the lifetime left, or at once on a daemon boot change) and revokes the Kubernetes API token when access is refused, removed or the run ends (the run keeps its server token); the refused or revoked state stays visible on the `AccessToken` condition (`AccessRefused` with the reason, `Revoked`) until the access is granted again. A failed request for the server token never blocks or delays a start of a run without `spec.access` (the condition reads `ServerTokenPending`, the token arrives later) and never delays the revocation of the Kubernetes token. The chart's admission policy lets the controller's ServiceAccount mint `TokenRequest`s with the single `kubeadp-server` audience only for `kubeadp-session-*` and `kubeadp-job-*` ServiceAccounts. The token values never appear in logs, conditions, events, API responses or the state database; a daemon without the `access.token` capability receives nothing and the run's `AccessToken` condition reads `False` (`Unsupported`); a daemon without the `access.server_token` capability (2026.12.2) receives the payload only while `spec.access` is granted, exactly as in 2026.12.2. The run's environment is set at start from what the run is entitled to (for jobs the delivery marker, for sessions the operator's access flag), not from which file is present, so after a pod roll the exports exist before the token is delivered again.

### 8.5 Share links

- `AgentSession.spec.share.enabled: true` generates a cryptographic token stored in a Secret `{session}-share`; the terminal page lives at `/s/{token}` outside the login. Optional `expiresAt`, `allowedIPs`, and `readOnly` (default `true`). CLI: `kubeadp-cli session share/unshare`.

## 9. REST API and CLI

### 9.1 REST API

The server listens on port 2746 (in-cluster `kubeadp-server`). Route groups (details in `internal/server/authz.go`):

- `namespaces`, `jobs` (CRUD + `name-preview`, `access`, `stop`, `logs`, session, per-action subresources, `quota-override`, inspections: export, diff, files, cat, job-log, report, events, todo, permissions). The job `diff` is served from the worker up to 16 MiB; above the limit the server answers 413 naming the limit and the ways to see the changes (the file list for the changed files, the full patch on the Agent with the worker-plane `kubeadp-cli job diff <job-id>`), and the console shows that message in the Diff tab.
- `cronjobs` (CRUD + suspend, resume, trigger, history), `agenttemplates` (CRUD), `agents` (CRUD + suspend, resume, update-now, terminal, pods, pods/logs, quota get/refresh, worker proxy reads and mutations), `agentsessions` (list/create/get/patch/delete + `name-preview`, `access`, start, stop, restart, log, files, cat, message, share, terminal).
- `projects` (CRUD + repo branches, contexts), `teams` (CRUD + member move), `a2apolicies` (CRUD + `a2a/can-message`), `access/roles`, `access/discovery`, `roles` and `clusterroles` (CRUD + `available`), `config` (get/put/patch), `system/logs`, `schemas/{kind}`, `references/{kind}`, `storageclasses`.
- A2A mesh: `GET /api/v1/a2a/v1/directory` (`?watch=1` SSE), `POST /api/v1/a2a/v1/messages` (mesh token only; server-side relay that checks the run, applies policy, stamps the sender, writes audit and delivers to the receiving Agent), `POST /api/v1/a2a/v1/audit` (mesh token only), `GET /api/v1/a2a/v1/audit` (user read), `GET /api/v1/a2a/v1/policy` (bundle pull for 2026.12.1 agents).
- Writing Agents and Agent Templates: `POST` creates from a manifest (`metadata.name`, `spec`), `PUT` replaces the spec with the one of a manifest (YAML editor), `PATCH` changes only the fields it names (`{"generation": n, "spec": <JSON merge patch>}`, 409 when the object has a newer generation). A field the API does not know is refused with 400, never dropped. The forms of the console use `PATCH`, so a field a form does not show is never changed by saving it.
- `/api/v1/info` and `/api/v1/features` are authenticated but need no RBAC rule; `/metrics` is auth-gated.

### 9.2 kubeadp-cli

One binary, two planes:

- **Cluster plane** (talks to the operator): `get`, `describe`, `list` (agents, jobs, templates, sessions, projects, teams, cronjobs; `-o table|wide|yaml|json|name`; `--all-namespaces` except projects/teams; `--watch`), `config` (contexts), `auth` (login), plus one group per object (`agent`, `cronjob`, `session` including `files`, `cat`, `share`/`unshare`, `team`, `template`), `a2a` (directory, policies, audit), `job` (start, list, get, logs, watch, wait, diff, result, files, cat, export, commit, discard, clean, review, message, retry, stop, delete, interrupt, pause, fork, compact, revert, todo, quota-override), `completion`, `version`. The `job get`/`job result` of a job that did not complete exit `1` and print the recorded cause; `get jobs` derives the STATUS cell from the worker status (a failed or stopped job is not shown as `Completed`) and `get agents` reports server readiness. Global flags: `--server`, `--token`, `--namespace`, `--agent`.
- **Worker plane** (talks to the agent's own API, locally or through the operator with `--agent`): `init`, `start`, `status`, `log`, `diff`, `list`, `projects`, `info`, `models`, `quota`, `clean`, `kill`, `retry`, `repair`, `gc`, `wait`, `result`, `review`, `commit`, `files`, `cat`, `archive`, `discard`, `export`, `auth`, `interrupt`, `pause`, `fork`, `compact`, `revert`, `todo`. The server renders the same output as the local CLI, byte-identical.

## 10. Console page by page

The console covers every object (§1.1). Pages:

| Page | Content |
|---|---|
| Login | Full-screen login until the server accepts the caller (§8.2). |
| Dashboard | Namespace overview: agents, jobs, sessions at a glance. |
| Agents (list/create/detail/edit) | Agent table with columns Name, Engine, Hosts, Jobs, Sessions, State, Team, Projects, Age; create/edit forms that offer only the templates that fit; detail with tabs for worker status, conditions, quota history, jobs, terminal. Each row suspends/resumes (directly left of delete) and deletes. |
| Agent Templates | List/create/detail/edit, with who can use the template. |
| Jobs (list/create/detail) | Job table with phase, worker job id, age and selection (stop, delete); create with project, engine-agnostic options, contexts; detail with log (data/control planes), diff, files, results, the Actions menu (message, retry, fork…), events. |
| CronJobs | Table with schedule, suspend, last/next run; create/edit; trigger (a play icon button) triggers a new job, suspend/resume (directly left of delete), history. |
| Sessions | Session table with a colored state dot next to the name (green running, yellow stopped, red failed, grey pending; the word is the dot's tooltip and screen-reader label), project, engine, agent, age, selection (start, stop, restart, delete), and start, stop, restart, delete per row; create; detail with terminal (read-only/read-write), log (events, without terminal output), files (the folder of the session; files belong to a session or a job, never to the agent), share link, settings, access. Share (a share icon, the terminal link for people without an account) and Open Remote Control (opens the session in the engine's app, only while remote control is on) are separate buttons. |
| Projects | Project list with selection (delete)/create/detail/edit: display name, repos, contexts (rows show name and type only and open for the rest), skills, MCP servers, plugins, credentials, instructions, sandbox grants, external secrets. |
| Teams | Team list with selection (delete)/create/detail/edit: members with readiness and A2A settings; member move. |
| Messaging | Access policies for traffic between agents, sessions and jobs: the rule table (with the fixed default deny row), the principal directory, the audit log, Test Access and the rule form. |
| Logs | Control-plane logs for this release. Sources: the Controller, Server and Tracker of this release, and the agents of the namespace (all together or one). One read-only terminal screen for the selected sources (several at once): one log in a single time order across all sources (unstructured lines stay with the entry that started them; reconnecting a stream never shows a line twice), in-screen search, Follow (keeps the screen at the end of the log; switching it off or scrolling up freezes the screen: new lines are counted beside *Paused* and shown when following resumes), Max Lines (200 to 5000, default 1000: loaded per source, kept per level so debug lines never push out warnings, and shown), Clear Screen, Copy and Download of the shown lines (a message is shortened to 1000 characters on the screen only), and Job and Session links in the text. Filters kept in the link and combined with AND: Source (multi-select), Level (minimum, default Info), Object, Job, Session, Time Range, Text (plain or regular expression) and Field (key=value); active filters show as removable chips and a counter shows the shown of the loaded lines. A Previous Container toggle appears for a single selected pod that has restarted. The entry is shown only to callers that may read at least one source; the release pods stay for administrators. |
| Config | KubeadpConfig view/edit (cluster singleton). |
| Roles | Native Kubernetes Role and ClusterRole objects labelled `kubeadp.io/role=true`: single-request list (`GET /api/v1/roles`) across permitted namespaces with a scope filter; reads use the server account with `kubeadp.io` RBAC; detail showing the rules, who uses the role, and the raw object; create/edit forms showing the fixed `kubeadp.io/role=true` label, the shared rule editor and the *Available for Access* switch. |
| Share Terminal | Standalone terminal page for session share links (no login). |

Form coverage is machine-checked (§12): every CRD field must have a control, be on the list of fields that are not user-configurable, or be on the list of known gaps. A new field that is on none of them fails the coverage test. The known gaps (`ui/src/forms/COVERAGE.md`) are the actions of a job, which the Actions menu starts, and a few fields that are edited in the raw view.

Wherever the console displays an engine name (`Claude Code`, `Antigravity`, `OpenCode`), it uses `EngineLabel` (or `EngineLogo` inside select/multi-select options) with single-color `1em` `currentColor` marks from `ui/src/assets/engines/paths.ts`. A model is chosen from a dropdown of the models its Agent knows (`ModelPicker`, with `Other` for a name).

## 11. Installation, upgrade, release

### 11.1 Installation

- Prerequisites: Kubernetes 1.28+, containerd with cgroups v2, Helm 3.8+; a default StorageClass for PVCs.
- Install with one Helm release: `helm upgrade --install kubeadp ./charts/kubeadp -n kubeadp-system --create-namespace --skip-crds -f values.yaml`, then `kubectl apply --server-side -f charts/kubeadp/crds/`. Helm does not upgrade CRDs — they are always applied manually.
- Key values: `controller.image.tag`, `server.enabled` + `server.image.tag` + `server.auth.enabled` (+ OIDC), `rbac.examples.enabled` (viewer/operator/admin ClusterRoles), `agent.image` (kubeadp-agent, pinned by digest in released charts).
- Provider credentials are referenced with `secretKeyRef` — never inline in CRDs.

### 11.2 Upgrade

- `helm list` → read the release notes of the target version (breaking changes!) → `helm upgrade` → apply CRDs manually → verify pods.
- An upgrade, a rollback and a second upgrade to the same version keep every object with its `spec`. Work that is in progress continues afterwards. An upgrade that fails leaves the installed version working, and the next upgrade succeeds.
- An uninstall removes the objects of the Helm release. CRDs stay, and with them every kubeadp object; no object hangs in deletion.

### 11.3 Release

- Calendar versioning `YYYY.M.N`, computed by CI on push to `main`: git tag = image tag = chart version = chart appVersion = Go and kubeadp-cli binary version. PR builds get throwaway tags only.
- The kubeadp-agent image is versioned separately (`YYYY.MM.X`) and released versions are pinned by digest in the chart and in the controller's fallback image.
- Every GitHub Release carries all artifacts as files: operator image and agent image (multi-arch OCI archives), Helm chart, `kubeadp-cli` for linux/amd64 and linux/arm64, `SHA256SUMS` over all of them. It is published only when none is missing.

## 12. Tests that prove the rules

### 12.1 Two kinds of tests

- **Gates** need no deployed product: Go unit and integration tests, Rust tests, types, tests and build of the console. They run before an image is built.
- **Tests on a deployed release** are everything else. One command runs them: `tests/kubeadp-test`. It is the only way to start them, by hand, in CI and for a release candidate.

| Rule group | Proven by |
|---|---|
| CRD validation, defaults, immutability, status | gate: `make test`, `make integration-test` (envtest) |
| Form ↔ CRD field coverage | gate: `ui/src/forms/coverage.ts` against the CRD schemas |
| Agent program rules | gate: [src/kubeadp-agent/SPEC.md](src/kubeadp-agent/SPEC.md) §12 |
| Engine parity | gate: agent conformance suite `tests/conformance.rs`; deployed: every case on every engine |
| Operator behavior end to end (agents, jobs, actions, sessions, teams, projects, A2A, REST, resilience) | `kubeadp-test`: journeys, scenarios, worlds, stress |
| REST route authorization (default deny, per-route verbs) | `kubeadp-test`: route table against every role |
| Console (pages, forms, states, terminals, theme, accessibility, screenshots) | `kubeadp-test`: console, visual; desktop and mobile, light and dark |
| Installation, upgrade, rollback, uninstall (§11) | `kubeadp-test`: lifecycle |
| Stability over time (memory, processes, files, schedules, renewals) | `kubeadp-test`: long run of one day |

### 12.2 kubeadp-test

- Commands: `list`, `run`, `status`, `causes`, `show`, `watch`, `stop`, `clean`, `check` (without a cluster), `doctor` (is the cluster ready).
- Selection, freely combined: suite, section, single case, point that is proven, engine, runtime, role, device, theme, state of the last run, files changed since a git ref, time available, stored profile. `run` without a selection runs nothing and lists the sections; `--all` runs everything.
- A test that passed on the installed build is not repeated unless asked for. A stopped run continues where it ended.
- A test that was selected and did not run is listed with its reason. Exit codes: `0` all selected tests passed, `1` a test failed, `2` wrong use or the cluster is not ready, `3` stopped or incomplete.
- `status` gives the one figure of coverage, from the records of the runs.

### 12.3 Tests are stateless, the command holds the state

**Tests.** A test knows nothing about the installation, the run or other tests. It gets what it needs as input (address, credentials, namespace, engine, runtime), creates its own objects, checks, and removes them. It can run alone, in any order, in parallel and repeatedly, with the same result. It installs nothing, stores nothing between runs and does not read results of another test. A test that changes something for the whole cluster declares it, puts it back, and the command runs it alone.

**Command.** `kubeadp-test` alone installs and uninstalls, and alone keeps the state, in its own state folder (`--state-dir`): the cluster, the installed build, the run and its current step, the saved values, the result of every test.

A new run (`run`) starts from a clean installation of the release candidate:

| The command finds on the cluster | It does |
|---|---|
| product not installed | install |
| product installed | save values and foreign objects, uninstall, install |
| incomplete installation (failed or pending release, remains) | the same, the remains are listed |

- What is installed is always read from the cluster, never taken from the state folder alone.
- An installation that is not in the state folder is not the command's own: it is replaced only with `--allow-reinstall <release>`.
- `run --continue` goes on with the current run after an interruption, or adds tests to it, without a new installation. Every step can be repeated without harm. One run at a time per cluster.
- At the end the release candidate stays installed, with the saved values and foreign objects put back.
- Results belong to the build: a new installation of the same build does not discard them.

### 12.4 Any Kubernetes cluster

The tests assume a Kubernetes cluster (version as in §11.1) and an account that may install the product. Nothing else: no name of a cluster, node, domain, storage class, runtime or release stands in a test. Everything further is added when a selected test needs it.

- **Declared needs.** A test declares what it needs (`needs`): a service, or an ability of the cluster. The command adds up the needs of the selection, provides them before the first test and removes them at the end.
- **Services** are provided by the command in a namespace of their own: model endpoint, OpenID Connect provider, memory server, Git server, webhook receiver, container registry, MCP server. Each is a stand-in by default; the environment file can name a real one instead. Tests get the address as input and do not know which it is.
- **Abilities of the cluster** are detected, never assumed: storage class and its access modes, volume expansion, gVisor or another runtime class, enforced network policies, metrics, processor architecture, number of nodes, quota, egress. What can be added without changing a node, the command adds when it is needed and permitted; the rest is reported by `doctor`.
- **A missing ability** is never a silent skip: the tests that need it are listed as not run, with the ability. A release needs every test to have passed; the results of several clusters for the same build count together.
- **Environment file** (`--env`, optional): Helm values of the cluster, real services, image mirror, limits. Without one the command uses the defaults of the chart and what it detects. `env import` writes one from an existing installation. It lies outside the repository and refers to secrets (environment variable, file, Secret on the cluster), it never contains them.
- **Order of the Helm values**: defaults of the chart, environment file, values that a test group declares. Image versions always come from the selected release candidate.
- **Secrets** appear in no log, result or state folder. A Secret that exists only on the cluster stays there during a new installation.
- **Dependencies of the environment** are pinned by version and digest and can all be taken from a mirror.

### 12.5 Helm lifecycle

The suite `lifecycle` covers every stage of Helm and runs before all other suites. The command carries out the stages: installation of the previous release, upgrade while a job and a session work, rollback, second upgrade, uninstall with objects present, new installation of the candidate. After each stage it runs the same stateless checks; what was there before the stage is handed to them as input.

- After every installation, upgrade and rollback all workloads are ready, every object from before still has its `spec`, and a job and a session work on every engine.
- Wrong values are refused with a clear message and leave nothing half installed.
- The candidate stays installed at the end; the other suites run on this installation. After a failure or a stop it is installed again, or the run ends with exit code `3` and says so.

### 12.6 Condition for a release

A release candidate passes the lifecycle, every other suite and the long run on the deployed candidate. A failing case blocks the release. No case is skipped without a named, open issue.

## 13. Task-tracker bridge

- Subcommand `kubeadp tracker-bridge` (package `internal/tracker`) connects an external task tracker (currently Vikunja REST API v1) to kubeadp Jobs without keeping state of its own.
- Config YAML is strictly decoded and validated at startup; tokens and webhook secret come from files and are never logged.
- Link annotations on Jobs: `kubeadp.io/tracker-task`, `kubeadp.io/tracker-url` (exposed on `JobResponse` and rendered in the console only for `http`/`https` URLs), and `kubeadp.io/tracker-reported`.
- Assignment events (`task.assignee.created`) from `allowedAuthors` (and never from configured bot users) create one Job per `(task, agent)` with a deterministic DNS-safe name and plain-text framed description.
- Comment events (`task.comment.created`) from `allowedAuthors` append a single `message` (while running) or `retry` (when finished) entry to `spec.actionRequests` keyed by the comment ID. When `spec.actionRequests` already holds 100 entries, the bridge posts one notice comment and returns `200`.
- Write-back watches linked Jobs, sets the label first (idempotent; `403` on labels is logged once without blocking the comment), then posts one comment (final report truncated to 4 KiB) on `Running`, `Completed`, `Failed`, and `Stalled`, and finally merge-patches only `kubeadp.io/tracker-reported`. A `404` from the tracker records the state and stops write-back. It never closes tasks.
- HTML descriptions and comments are converted to plain text using the `golang.org/x/net/html` tokenizer (dropping `script`/`style` content, keeping block line breaks, nested lists, code blocks, and literal `a < b`).
- Health checks live on the controller-runtime manager (`healthz.Ping` for `/healthz`, cache sync for `/readyz`). The webhook server runs as a `manager.Server` runnable that waits for cache sync before serving, with `WriteTimeout` derived strictly above `--http-timeout`.
- Webhook limits: HMAC-SHA256 verification (`X-Vikunja-Signature`, `401` on bad signature), `204` on unknown events, max 1 MiB body, timeouts on all requests, and no redirects to other hosts.
- Chart (`tracker.enabled`, default `false`) deploys a single-replica Deployment (`replicas: 1`, `strategy: Recreate`, controller image, `checksum/config` annotation, directory config mount), Service, ConfigMap, ServiceAccount, and one namespaced Role/RoleBinding per configured namespace with only `get`, `list`, `watch`, `create`, `update`, and `patch` on `jobs.kubeadp.io`.

## 14. Agent daemon logging

- The `kubeadp-agent` daemon processes (`run`, `worker`, `orchestrator`, `repo-sync`) emit structured JSON lines to stderr via `tracing` with fields `time` (RFC 3339 UTC), `level`, `component`, optional `job` or `session`, `message`, and additional flattened fields. Command-line tools keep plain output.
- Minimum log level is controlled by `KUBEADP_LOG_LEVEL` (default `info`, falling back to `RUST_LOG`).
- Engine events, prompts, answers, tool input/output, A2A text, and terminal output are never written to the daemon log. Error texts carry the masked cause chain (up to 4 KiB, line breaks escaped). Job and session lifecycle events are logged with their identifier.
- The console Agent Logs tab and Logs page read the pod log directly and render it in the shared read-only terminal screen, with the filters kept in the page link.
