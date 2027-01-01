# Command line

Reference for the `kubeadp-cli` commands, generated from the command definitions in `src/kubeadp-agent`. The CLI is bundled with the Agent image and also available standalone.

```
kubeadp-cli [GLOBAL OPTIONS] <command> [OPTIONS] <arguments>
```

## Global options

Available on every command.

| Option | Default | Description |
|---|---|---|
| `--json` | — | Print JSON output instead of human-readable text |
| `-y, --yes` | — | Skip interactive confirmation prompts on destructive commands |
| `--server <SERVER>` | — | kubeadp server base URL |
| `--token <TOKEN>` | — | Bearer token for kubeadp server authentication |
| `-n, --namespace <NAMESPACE>` | — | Target Kubernetes namespace (overrides active context) |
| `--agent <AGENT>` | — | Target Agent name when creating jobs or sessions |

## Commands

## get

Get cluster resources (agents, jobs, templates, sessions, projects, teams, cronjobs)

| Option | Default | Description |
|---|---|---|
| `<RESOURCE>` | — | Resource type (agents, jobs, templates, sessions, projects, teams, cronjobs) |
| `<NAME>` | — | Optional resource name |
| `-o, --output <OUTPUT>` | `Table` | Output format one of: table, wide, json, yaml, name |
| `-A, --all-namespaces` | — | List across all namespaces |
| `-w, --watch` | — | Watch for changes (polling) |

## describe

Describe a cluster resource

| Option | Default | Description |
|---|---|---|
| `<RESOURCE>` | — | Resource type (agents, jobs, templates, sessions, projects, teams, cronjobs) |
| `<NAME>` | — | Resource name |
| `-o, --output <OUTPUT>` | `Yaml` | Output format one of: table, wide, json, yaml, name |

## list

List cluster resources

| Option | Default | Description |
|---|---|---|
| `<RESOURCE>` | — | Resource type (agents, jobs, templates, sessions, projects, teams, cronjobs) |
| `-o, --output <OUTPUT>` | `Table` | Output format one of: table, wide, json, yaml, name |
| `-A, --all-namespaces` | — | List across all namespaces |

## config

Manage CLI configuration and contexts

### config context

Manage named contexts

#### config context list

List configured contexts

#### config context use

Switch the active context

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

#### config context add

Add or update a context

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |
| `--server <SERVER>` | — | — |
| `--namespace <NAMESPACE>` | `default` | — |
| `--auth-method <AUTH-METHOD>` | `token` | — |
| `--ca-bundle <CA-BUNDLE>` | — | — |
| `--use-now` | — | — |

#### config context delete

Delete a context

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

### config view

Print the current configuration

## auth

Authenticate with the kubeadp server

### auth login

Verify credentials against the server and save a context

| Option | Default | Description |
|---|---|---|
| `<SERVER>` | — | kubeadp server URL (e.g. https://kubeadp.example.org) |
| `--name <NAME>` | — | Context name to save (defaults to the server host) |
| `--namespace <NAMESPACE>` | `default` | Default namespace for this context |
| `--ca-bundle <CA-BUNDLE>` | — | Optional path to a PEM CA bundle for TLS verification |
| `--auth-method <AUTH-METHOD>` | `token` | Authentication method (token, kubeconfig, oidc, none) |
| `--token-file <TOKEN-FILE>` | — | Read the bearer token from a file; the context keeps the path, not the token cannot be combined with `--token-stdin` |
| `--token-stdin` | — | Read the bearer token from stdin (never stored in config.toml) cannot be combined with `--token-file` |

### auth status

Show resolved credential status

### auth token

Show resolved credential source (token is redacted)

### auth whoami

Show current principal and server auth mode

### auth logout

Clear the active context

## agent

Agent operations (including info, models, projects, quota, gc, repair, init, auth)

### agent suspend

Suspend an agent

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

### agent resume

Resume a suspended agent

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

### agent quota

Show an agent's quota

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

### agent quota-refresh

Refresh an agent's quota

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

### agent info

Show an agent's worker info and capabilities

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

### agent models

List the models an agent can use

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

### agent projects

List the projects configured on an agent

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

### agent gc

Garbage collect stale terminal jobs on an agent

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |
| `--older-than <OLDER-THAN>` | — | Age threshold duration (e.g. 14d, 48h, or number of days like 14) |
| `--project <PROJECT>` | — | Filter GC to a specific project |
| `--max-jobs <MAX-JOBS>` | — | Maximum number of terminal jobs to retain; prunes oldest beyond this limit |
| `--dry-run` | — | Print what would be deleted without actually deleting anything |
| `--purge-logs` | — | Also delete job log files (default retains logs for non-Done jobs) |

### agent init

Run worker runtime initialization on an agent

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |
| `--from-env <FROM-ENV>` | — | Read named environment variable from the server's own environment |
| `--to <TO>` | — | Destination path to write environment variable value with mode 0600 |
| `--hindsight-url <HINDSIGHT-URL>` | — | Configure Hindsight API URL in config file |
| `--hindsight-api-key <HINDSIGHT-API-KEY>` | — | Configure Hindsight API key in config file |
| `--hindsight-profile <HINDSIGHT-PROFILE>` | — | Configure Hindsight profile name in config file |

### agent repair

Repair all orphaned git worktrees on an agent

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |
| `<JOB-ID>` | — | The job to repair (full id or a unique prefix). |
| `--all` | — | Repair every job whose worktree is dangling. cannot be combined with `--job-id` |

### agent auth

Manage an agent's engine authentication

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |
| `<ACTION>` | — | Optional action: status (default), methods, start, code, cancel |
| `--code <CODE>` | — | Auth code (for action=code) |

### agent auth-cancel

Cancel an in-progress engine authentication flow on an agent

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

### agent attach

Open a shell on an agent (Ctrl-] detaches)

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

## cronjob

CronJob operations

### cronjob trigger

Trigger a cronjob immediately

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

### cronjob suspend

Suspend a cronjob

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

### cronjob resume

Resume a cronjob

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

## session

AgentSession operations

### session ls

List sessions in the namespace

### session get

Get a session by name

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

### session apply

Apply/create a session on an agent

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | Object name of the session; optional when --display-name is given, the server derives it from the display name |
| `--display-name <DISPLAY-NAME>` | — | Human-readable display name shown in the console and CLI; when set (and no object name is given) the server derives the object name from it |
| `--project <PROJECT>` | — | Project the session works in; must be attached to the agent |
| `--repository <REPOSITORY>` | — | Repository of the project; required when the project has several |
| `--base-branch <BASE-BRANCH>` | — | Branch the session starts from (default: the branch of the repository in the project) |
| `--model <MODEL>` | — | Model of the session (`agent models` lists the ones the agent knows) |

### session delete

Delete a session

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

### session start

Start a session

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

### session stop

Stop a session

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

### session restart

Restart a session

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

### session logs

Print session logs

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

### session files

List the files in the folder of a session

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |
| `<PATH>` | — | Path inside the folder |
| `--depth <DEPTH>` | — | Levels to list (1 to 4, default 1) |

### session cat

Print a file of the folder of a session

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |
| `<PATH>` | — | Path inside the folder |
| `--lines <LINES>` | — | Lines to print, for example 10:40 |
| `--max-bytes <MAX-BYTES>` | — | Maximum number of bytes to read |

### session message

Send a message to a session

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |
| `<MESSAGE>` | — | — |

### session attach

Attach to a session's terminal, read-only by default (Ctrl-] detaches)

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |
| `--write` | — | Type into the session; requires update on agentsessions/terminal |

### session share

Enable or update a share link for a session (read-only by default)

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | Session object name |
| `--expires-in <EXPIRES-IN>` | — | Expiry duration (e.g. 1h, 24h); omit to keep existing expiry, "0" to remove it |
| `--allowed-ip <ALLOWED-IP>` | — | Allowed IP address or CIDR range (repeatable); omit to keep the existing list |
| `--allow-typing` | — | Allow everybody with the link to type into the session terminal |
| `-o, --output <OUTPUT>` | `text` | Output format (text or json) |

### session unshare

Disable the share link for a session

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | Session object name |
| `-o, --output <OUTPUT>` | `text` | Output format (text or json) |

## team

Team inspection operations

### team ls

List teams in the namespace

### team describe

Describe a team

| Option | Default | Description |
|---|---|---|
| `<GROUP>` | — | — |

## template

AgentTemplate operations

### template get

Get agent templates (list or by name)

| Option | Default | Description |
|---|---|---|
| `<RESOURCE>` | — | Resource type (agents, jobs, templates, sessions, projects, teams, cronjobs) |
| `<NAME>` | — | Optional resource name |
| `-o, --output <OUTPUT>` | `Table` | Output format one of: table, wide, json, yaml, name |
| `-A, --all-namespaces` | — | List across all namespaces |
| `-w, --watch` | — | Watch for changes (polling) |

### template describe

Describe an agent template

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | Resource name |
| `-o, --output <OUTPUT>` | `Yaml` | Output format one of: table, wide, json, yaml, name |

## a2a

A2A mesh operations (directory, policies, audit)

### a2a directory

List A2A mesh directory principals

| Option | Default | Description |
|---|---|---|
| `-o, --output <OUTPUT>` | `Table` | one of: table, wide, json, yaml, name |

### a2a policies

Manage A2APolicy resources

#### a2a policies list

List A2APolicies in the namespace

| Option | Default | Description |
|---|---|---|
| `-o, --output <OUTPUT>` | `Table` | one of: table, wide, json, yaml, name |

#### a2a policies get

Get a single A2APolicy by name

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |
| `-o, --output <OUTPUT>` | `Json` | one of: table, wide, json, yaml, name |

#### a2a policies delete

Delete an A2APolicy by name

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

### a2a audit

View A2A audit log

| Option | Default | Description |
|---|---|---|
| `--limit <LIMIT>` | `100` | Maximum number of audit rows to return |
| `-o, --output <OUTPUT>` | `Table` | one of: table, wide, json, yaml, name |

## job

Job lifecycle and inspection commands (by Job object name)

### job start

Start a new Job on an agent (creates a Job object via the kubeadp server)

| Option | Default | Description |
|---|---|---|
| `<PROJECT>` | — | Project directory name under workspace_root |
| `<PROMPT>` | — | Prompt text (the CLI shim resolves `@<file>` prompts locally and sends the file contents as literal text). |
| `--idempotency-key <IDEMPOTENCY-KEY>` | — | Optional idempotency key for deduplicating repeated start requests. |
| `--ref <REF>` | — | Branch or ref to create worktree from (default: HEAD) |
| `--model <MODEL>` | — | Model of the job (`agent models` lists the ones the agent knows) required |
| `--effort <EFFORT>` | — | Reasoning effort (low\|medium\|high) one of: low, medium, high |
| `--sandbox` | — | Run the job in sandbox mode with terminal restrictions |
| `--add-dir <ADD-DIR>` | — | Additional directories to add to the workspace (repeatable; absolute paths on the server). |
| `--print-timeout <PRINT-TIMEOUT>` | — | Optional time limit for print mode |
| `--hindsight <on\|off>` | — | Hindsight long-term memory for this job: `on` enables it using the server's configured recall/retain defaults, `off` disables it entirely (no recall, no retain) even when the server config would enable it. Absent: the server's configured defaults apply. one of: on, off |
| `--hindsight-query <HINDSIGHT-QUERY>` | — | Hindsight recall query for this job (replaces the full prompt as the query; at most 2000 characters) |
| `--hindsight-turn-sync <HINDSIGHT-TURN-SYNC>` | — | — |
| `--compact-before-retry <COMPACT-BEFORE-RETRY>` | — | Whether the agent should compact the conversation before a retry of this job (stored on the job; unset = agent default). |
| `--proxy <PROXY>` | — | Override proxy settings for this run (&lt;url&gt; or "none" to disable proxy) |
| `--from-worktree <FROM-WORKTREE>` | — | Launch the agent in an existing git worktree of the same repository (no new worktree is created; absolute path on the server). cannot be combined with `--git-ref` |
| `--from-patch <FROM-PATCH>` | — | Create the worktree, then apply this git patch file to it before launching (absolute path on the server; the API server materializes `from_patch_content` from the request into a temp file). cannot be combined with `--from-worktree` |
| `--plan` | — | Run a read-only investigation: the agent must not modify files (plan mode). The job and its log are kept after `kubeadp-cli job result`; remove it explicitly with `kubeadp-cli job clean <name>` or let `kubeadp-cli agent gc <agent>` reclaim it later. |
| `--max-runtime <MAX-RUNTIME>` | — | Maximum runtime for this job (same duration syntax as `wait --timeout`, e.g. `30m` or `2h`): when the job's wall time since start exceeds it, the server terminates it (job ends `killed`). Unset by default (no limit); wins over the server-wide `AGENT_RUN_MAX_RUNTIME` default. |
| `--engine <engine>` | — | Engine to run this job with. One of: `antigravity` (the default), `opencode`, `claude-code`. An unregistered engine id is refused. |
| `--repository <REPOSITORY>` | — | Repository of the project; required when the project has several |
| `--wait` | — | Wait for the job to reach a terminal state (exit 0: Completed, 2: other terminal, 3: timeout) |
| `--timeout <TIMEOUT>` | — | Timeout used with --wait (e.g. 60s, 30m, 2h) |
| `--dry-run` | — | Print the request body without creating the Job |
| `-o, --output <OUTPUT>` | `Json` | Output format one of: table, wide, json, yaml, name |

### job list

List Jobs

| Option | Default | Description |
|---|---|---|
| `--project <PROJECT>` | — | Filter jobs by project name |
| `--engine <ENGINE>` | — | Only show jobs that run on this engine (`antigravity` is the default for rows recorded before engine selection existed, so `--engine antigravity` matches both explicit antigravity jobs and legacy rows). An unknown engine is an error listing the valid names. |
| `--status <STATUS>` | — | Only show jobs in this status (repeatable; each value may be comma-separated, e.g. --status running --status done,failed). Valid values: running, done, failed, self-terminated, killed, incomplete, quota-exhausted (an unknown status is an error). |
| `-o, --output <OUTPUT>` | `Table` | Output format one of: table, wide, json, yaml, name |
| `-A, --all-namespaces` | — | List across all namespaces |

### job get

Get a Job by name; a job that did not complete prints its cause and exits 1

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | Job object name |
| `-o, --output <OUTPUT>` | `Table` | Output format one of: table, wide, json, yaml, name |

### job logs

Stream or print a Job's logs

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | Job object name |
| `-f, --follow` | — | Follow log output live (SSE stream); exit codes: 0 = Completed, 2 = other terminal, 3 = timeout |
| `--timeout <TIMEOUT>` | — | Stop following after this duration if the job is still running (exit code 3) |
| `--color <COLOR>` | `auto` | Colorize output: auto\|always\|never |

### job watch

Stream a Job's events live (SSE); exit 0 = Completed, 2 = other terminal, 3 = timeout

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | Job object name |
| `--timeout <TIMEOUT>` | — | Stop watching after this duration if the job is still running (exit code 3) |

### job wait

Wait for Job(s) to reach a terminal state; exit 0 = Completed, 2 = other terminal, 3 = timeout

| Option | Default | Description |
|---|---|---|
| `<JOB-IDS>` | — | Job ID(s) to wait for (unique prefixes are resolved) |
| `--any` | — | Satisfied as soon as ANY of the given jobs is terminal (default for a single ID) cannot be combined with `--all` |
| `--all` | — | Satisfied only when ALL of the given jobs are terminal (default for multiple IDs) cannot be combined with `--any` |
| `--timeout <TIMEOUT>` | — | Give up after a duration (e.g. 30m, 2h); by default wait indefinitely |

### job diff

Show git diff inside the Job's worktree

| Option | Default | Description |
|---|---|---|
| `<JOB-ID>` | — | Short unique job ID |
| `--base` | — | Diff against base branch instead of worktree HEAD |
| `--only <ONLY>` | — | Restrict the diff to these paths (repeatable; git pathspecs relative to the worktree root, so a directory name covers everything below it) |
| `--exclude <EXCLUDE>` | — | Exclude matching paths from the diff (repeatable; git pathspecs relative to the worktree root; matched as git `:(exclude)` patterns) |
| `--stat` | — | Print one line per changed file (status, size in bytes, path) instead of the unified diff text |

### job result

Print the final report (result) of a finished Job; a job that did not complete exits 1 and prints the recorded cause

| Option | Default | Description |
|---|---|---|
| `<JOB-ID>` | — | Job ID |

### job files

List files in a Job's worktree

| Option | Default | Description |
|---|---|---|
| `<JOB-ID>` | — | Short unique job ID |
| `<PATH>` | — | Path to list (relative to the worktree; defaults to the worktree root) |
| `--depth <DEPTH>` | — | How many levels deep to list (clamped to 1..=4) |

### job cat

Print a file from a Job's worktree

| Option | Default | Description |
|---|---|---|
| `<JOB-ID>` | — | Short unique job ID |
| `<PATH>` | — | File to print (relative to the worktree) |
| `--lines <A:B>` | — | 1-based inclusive line range `A:B`; either side may be omitted (`10:40`, `50:`, `:20`) |
| `--max-bytes <MAX-BYTES>` | — | Maximum number of file bytes to output (default 1048576, hard cap 8388608) |

### job export

Export a Job's committed result (patch or tar)

| Option | Default | Description |
|---|---|---|
| `<JOB-ID>` | — | Short unique job ID |
| `-m, --message <MESSAGE>` | — | Commit uncommitted (selected) changes first, with this message |
| `--only <ONLY>` | — | Export only the changes under these paths (repeatable; git pathspecs) |
| `--exclude <EXCLUDE>` | — | Exclude changes matching these globs (repeatable; git pathspecs) |
| `--out <OUT>` | — | Local file to write (default `./<job-id>.patch` or `./<job-id>.tar`) |
| `--tar` | — | Export a tar of the changed files instead of a git-format-patch |
| `--allow-large` | — | Allow exports larger than the 50 MiB default cap |
| `--force` | — | Overwrite an existing `--out` file |

### job commit

Commit uncommitted changes in a Job's worktree

| Option | Default | Description |
|---|---|---|
| `<JOB-ID>` | — | Job ID |
| `-m, --message <MESSAGE>` | — | Commit message (defaults to a summary derived from the job's prompt) |
| `--only <ONLY>` | — | Commit only these paths (repeatable; git pathspecs relative to the worktree root); all other changes -- including untracked files -- are left uncommitted. Without the flag the whole worktree is committed. |
| `--exclude <EXCLUDE>` | — | Exclude matching paths from the commit (repeatable; git pathspecs relative to the worktree root; matched as git `:(exclude)` patterns) |

### job discard

Discard untracked files in a Job's worktree

| Option | Default | Description |
|---|---|---|
| `<JOB-ID>` | — | Short unique job ID |
| `<PATH>` | — | Untracked file(s) to delete (repeatable; relative to the worktree root; explicit paths only -- no globs, no absolute paths, no `..`) |

### job clean

Clean a Job's worktree and metadata

| Option | Default | Description |
|---|---|---|
| `<JOB-ID>` | — | Short unique job ID |
| `--force` | — | Force removal even if worktree contains uncommitted/untracked files or is running |
| `--purge-log` | — | Also delete the job's log file |

### job review

Create a plan-mode review Job over a Job's worktree diff

| Option | Default | Description |
|---|---|---|
| `<JOB-ID>` | — | Job ID whose worktree diff should be reviewed |
| `--reviewer-model <REVIEWER-MODEL>` | — | Override the model for the reviewer agent |

### job message

Send a message to a Job

| Option | Default | Description |
|---|---|---|
| `<JOB-ID>` | — | Short unique job ID. |
| `<MESSAGE>` | — | The message text to deliver. |

### job retry

Retry a Job continuing the previous conversation

| Option | Default | Description |
|---|---|---|
| `<JOB-ID>` | — | Short unique job ID |
| `--hindsight <on\|off>` | — | Hindsight long-term memory for this retry: `on` re-enables it using the server's configured recall/retain defaults, `off` disables it entirely (no recall, no retain), absent: the stored per-job choice (or the server default) applies. one of: on, off |
| `--hindsight-query <HINDSIGHT-QUERY>` | — | Hindsight recall query for this job (replaces the full prompt as the query; at most 2000 characters) |
| `--hindsight-turn-sync <HINDSIGHT-TURN-SYNC>` | — | — |
| `--compact <on\|off>` | — | Whether to compact the conversation before this retry (`on`/`off`; unset = the job's current `compaction.beforeRetry`, read at retry time, else the agent default, which is on). one of: on, off |
| `--prompt <PROMPT>` | — | Follow-up prompt for the new turn: continue the job's existing conversation with this prompt instead of re-running the stored one. The CLI shim resolves `@<file>` prompts locally (against the caller's cwd) and sends the file contents as literal text, exactly like `start`. Allowed on `done` jobs as well (a plain retry still refuses them). |
| `--model <MODEL>` | — | Model for this attempt and the ones after it (default: the model of the job). |
| `--wait` | — | Wait for the retried run to finish (ignores the previous completion) |
| `--timeout <TIMEOUT>` | — | Timeout used with --wait (e.g. 60s, 30m, 2h) |

### job stop

Stop a running Job

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

### job delete

Delete a Job object

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

### job interrupt

Interrupt a running Job

| Option | Default | Description |
|---|---|---|
| `<JOB-ID>` | — | Short unique job ID |

### job pause

Pause or resume a Job

| Option | Default | Description |
|---|---|---|
| `<JOB-ID>` | — | Short unique job ID. |
| `--paused` | `true` | `true` pauses (messages queue while paused), `false` resumes. |
| `--prompt <PROMPT>` | — | Prompt for the turn after the resume. |

### job fork

Fork a Job's worktree into a new Job

| Option | Default | Description |
|---|---|---|
| `<JOB-ID>` | — | Short unique job ID. |
| `--prompt <PROMPT>` | — | Prompt of the new job. Default: the prompt of the forked job. |
| `--model <MODEL>` | — | Model of the new job. Default: the model of the forked job. |

### job compact

Compact a Job's conversation context

| Option | Default | Description |
|---|---|---|
| `<JOB-ID>` | — | Short unique job ID |

### job revert

Revert a Job's worktree (or unrevert with an empty message)

| Option | Default | Description |
|---|---|---|
| `<JOB-ID>` | — | Short unique job ID. |
| `--commit <COMMIT>` | — | The commit/checkpoint to revert to (a non-empty value reverts, an empty one -- the default -- unreverts). |

### job todo

Show a Job's todo list

| Option | Default | Description |
|---|---|---|
| `<JOB-ID>` | — | Short unique job ID |

### job quota-override

Override quota for a Job

| Option | Default | Description |
|---|---|---|
| `<NAME>` | — | — |

## completion

Print shell completion scripts

## version

Print the kubeadp-cli version

