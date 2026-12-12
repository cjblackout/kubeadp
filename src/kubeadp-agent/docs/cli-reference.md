# CLI Reference

This document specifies the command-line interface, global options, environment variables, exit codes, and subcommand syntax for `kubeadp-cli`.

## Contents
- [Global options](#global-options) · [Environment variables](#environment-variables) · [Exit status conventions](#exit-status-conventions) · [Output modes](#output-modes)
- Job commands: [start](#start) · [status](#status) · [log](#log) · [tail](#tail) · [watch](#watch) · [diff](#diff) · [list](#list) · [clean](#clean) · [kill](#kill) · [retry](#retry) · [wait](#wait) · [result](#result) · [review](#review) · [commit](#commit) · [files](#files) · [cat](#cat) · [discard](#discard) · [export](#export) · [interrupt](#interrupt) · [pause](#pause) · [message](#message) · [fork](#fork) · [compact](#compact) · [revert](#revert) · [todo](#todo)
- Worker commands: [init](#init) · [projects](#projects) · [info](#info) · [models](#models) · [repair](#repair) · [gc](#gc) · [auth](#auth) · [remote-control](#remote-control) · [jobset](#jobset)
- Quota commands: [quota](#quota)

## Global Options

These options apply across all subcommands:

| Option | Argument | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `--remote` | `<REMOTE>` | None | Base URL of the worker API server (required for worker-plane commands, or `AGENT_RUN_REMOTE`). |
| `--server` | `<SERVER>` | None | Operator server base URL (required for cluster-plane commands, or `KUBEADP_SERVER`). |
| `--token` | `<TOKEN>` | None | Bearer token for operator server authentication (or `KUBEADP_TOKEN`). |
| `-n, --namespace` | `<NAMESPACE>` | Active context | Target Kubernetes namespace for cluster-plane commands. |
| `--agent` | `<AGENT>` | None | Target Agent name when proxying worker-plane verbs through the operator. |
| `--json` | None | Disabled | Output JSON data payload on stdout; on failure, prints JSON error to stderr. |
| `-h, --help` | None | None | Print help information. |
| `-V, --version` | None | None | Print version string. |

## Environment Variables

- `AGENT_RUN_REMOTE`: Base URL of the target worker API server. Overridden by `--remote`.
- `KUBEADP_SERVER`: Operator server base URL. Overridden by `--server`.
- `KUBEADP_TOKEN`: Bearer token for operator server authentication. Overridden by `--token`.
- `AGENT_RUN_DEBUG`: When set and not `0`, prints HTTP status and machine error code to stderr on API error.
- `AGENT_RUN_CONNECT_TIMEOUT_SECS`: TCP connection timeout in seconds (default 10).
- `AGENT_RUN_HTTP_TIMEOUT_SECS`: Read/write timeout for standard API operations in seconds (default 60).

## Exit Status Conventions

- `0`: Success, or job terminated in `Done` state for `tail`, `watch`, and `wait`.
- `1`: General error, invalid argument, or communication failure.
- `2`: Job terminated in a state other than `Done` for `tail`, `watch`, and `wait`.
- `3`: The `--timeout` duration elapsed while the job remained running for `tail`, `watch`, and `wait`.

## Output Modes

By default, commands render formatted human-readable text. When `--json` is supplied, the command renders the server's `CommandOutput.data` JSON payload on stdout. Raw text commands (`log`, `cat`, raw `diff`, `tail`) ignore `--json` and emit bytes directly.

---

## Job commands

These verbs live under the `kubeadp-cli job` sub-menu and act on the worker plane (optionally proxied through the operator with `--agent`).

## `start`

```bash
kubeadp-cli job start [OPTIONS] <PROJECT> <PROMPT>
```

Creates an isolated Git worktree and launches the configured engine (`antigravity` by default) in the background.

| Option | Argument | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `--ref` | `<REF>` | `HEAD` | Git ref or branch to branch worktree from. |
| `--model` | `<MODEL>` | Server default | Model identifier passed to the engine. |
| `--effort` | `<EFFORT>` | Server default | Reasoning effort (`low`, `medium`, `high`). |
| `--engine` | `<ENGINE>` | Server default (`antigravity`) | Engine to run the job on (`antigravity`, `claude`, `opencode`, or an emulated backend). |
| `--sandbox` | None | Disabled | Run the engine in sandbox mode with restricted terminal access. |
| `--add-dir` | `<ADD_DIR>` | None | Additional directory to add to workspace (repeatable). |
| `--print-timeout` | `<PRINT_TIMEOUT>` | None | Optional time limit for print mode. |
| `--hindsight` | `<on\|off>` | Server default | Enable or disable Hindsight memory recall and retain for this job. |
| `--hindsight-bank` | `<HINDSIGHT_BANK>` | Project name | Explicit Hindsight bank override. |
| `--hindsight-query` | `<QUERY>` | Prompt text | Hindsight recall query text used instead of the full prompt; trimmed, max 2,000 characters, stored per job and reused by `retry`. Ignored when recall is disabled. |
| `--proxy` | `<PROXY>` | Server default | Proxy URL or `"none"` to disable proxy for child processes. |
| `--from-worktree` | `<FROM_WORKTREE>` | None | Use existing worktree path; skips worktree creation. |
| `--from-patch` | `<FROM_PATCH>` | None | Apply local Git patch file before starting agent. |
| `--plan` | None | Disabled | Read-only mode; agent is instructed not to modify files. |
| `--max-runtime` | `<MAX_RUNTIME>` | None (unlimited) unless `AGENT_RUN_MAX_RUNTIME` is set | Maximum wall-clock runtime (e.g. `30m`, `2h`) before SIGTERM/SIGKILL. |
| `--jobset` | `<JOBSET>` | None | Jobset id the job belongs to; requires jobset creator credentials. |

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli job start project-a "Fix tests" --max-runtime 1h`
Example: `kubeadp-cli job start project-a "Refactor the retry path to resume cleanly" --hindsight-query "retry resume worktree"`

## `status`

```bash
kubeadp-cli job status [OPTIONS] <JOB_ID>
```

Prints the current execution status, elapsed time, worktree path, and metadata for a job.

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli job status a1b2c3d4`

## `log`

```bash
kubeadp-cli job log [OPTIONS] <JOB_ID>
```

Streams the entire captured stdout and stderr log of the job to stdout. Output is emitted raw without pretty rendering, mixing control lines (the `[agent-run:ctl] ` and `[agent-run] ` markers, `[<timestamp>] ...`) with engine stream-json NDJSON event objects. The output updates live while the job is running as the agent executes steps. Structured step records can be extracted from the stream using `kubeadp-cli job log <id> | grep '^{' | jq -c 'select(.event=="step_update") | .step_update | {step_index,state,step_type,tool_name}'`.

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli job log a1b2c3d4`

## `tail`

```bash
kubeadp-cli job tail [OPTIONS] <JOB_ID>
```

Polls and streams the job's log output live until execution reaches a terminal state. Output is emitted raw without pretty rendering, mixing the `[agent-run:ctl] ` / `[agent-run] ` control markers with engine stream-json NDJSON events. Because the engine emits step records incrementally as work occurs, the stream updates live during execution.

| Option | Argument | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `--timeout` | `<TIMEOUT>` | None | Maximum wait duration (e.g. `10m`, `1h`) before returning exit code 3. |

Exit status: 0 if job finished Done, 2 if terminated in another state, 3 on timeout, 1 on error.
Example: `kubeadp-cli job tail a1b2c3d4 --timeout 30m`

## `watch`

```bash
kubeadp-cli job watch [OPTIONS] <JOB_ID>
```

Streams real-time Server-Sent Events (SSE) log output and status transitions until termination.

| Option | Argument | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `--timeout` | `<TIMEOUT>` | None | Maximum wait duration (e.g. `30m`, `2h`) before exiting code 3. |

Exit status: 0 if job ended Done, 2 if terminated in another state, 3 on timeout, 1 on error.
Example: `kubeadp-cli job watch a1b2c3d4 --timeout 45m`

## `diff`

```bash
kubeadp-cli job diff [OPTIONS] <JOB_ID>
```

Outputs the unified diff of modifications made within the job's worktree.

| Option | Argument | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `--base` | None | Disabled | Diff against worktree base ref instead of worktree HEAD. |
| `--only` | `<ONLY>` | None | Restrict diff to pathspecs (repeatable). |
| `--exclude` | `<EXCLUDE>` | None | Exclude pathspecs from diff (repeatable). |
| `--stat` | None | Disabled | Print diffstat summary instead of full patch text. |

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli job diff a1b2c3d4 --stat`

## `list`

```bash
kubeadp-cli job list [OPTIONS]
```

Lists known jobs with project name, creation age, status, and prompt preview.

| Option | Argument | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `--project` | `<PROJECT>` | None | Filter displayed jobs by project name. |
| `--engine` | `<ENGINE>` | None | Filter displayed jobs by engine (`antigravity`, `claude`, `opencode`). |
| `--status` | `<STATUS>` | None | Filter by job status (repeatable, comma-separated). |

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli job list --project project-a --status running,failed`

## `clean`

```bash
kubeadp-cli job clean [OPTIONS] <JOB_ID>
```

Removes a job's Git worktree, deletes its branch, and purges the metadata row from SQLite.

| Option | Argument | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `--force` | None | Disabled | Force deletion if worktree is dirty or process is active. |
| `--purge-log` | None | Disabled | Delete `<job_id>.log` along with worktree resources. |

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli job clean a1b2c3d4 --purge-log`

## `kill`

```bash
kubeadp-cli job kill [OPTIONS] <JOB_ID>
```

Terminates an active job by sending SIGTERM, followed by SIGKILL if still running after 5 seconds.

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli job kill a1b2c3d4`

## `retry`

```bash
kubeadp-cli job retry [OPTIONS] <JOB_ID>
```

Relaunches the engine in the existing worktree, resuming the conversation session.

| Option | Argument | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `--hindsight` | `<on\|off>` | Recorded/Default | Override Hindsight memory integration for this attempt. |
| `--prompt` | `<PROMPT>` | Recorded prompt | Follow-up instruction continuing the existing conversation. |
| `--hindsight-query` | `<QUERY>` | Stored query, else the follow-up text | Hindsight recall query for this attempt; replaces and updates the query stored with the job (trimmed, max 2,000 characters). Rejected with `--hindsight off`. |

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli job retry a1b2c3d4 --prompt "Fix compilation error in main.rs"`

## `wait`

```bash
kubeadp-cli job wait [OPTIONS] <JOB_IDS>...
```

Blocks synchronously until the specified jobs reach a terminal state.

| Option | Argument | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `--any` | None | Default (single) | Return when ANY specified job reaches terminal state. |
| `--all` | None | Default (multiple)| Return only when ALL specified jobs reach terminal state. |
| `--timeout` | `<TIMEOUT>` | Indefinite | Maximum wait duration (e.g. `30m`, `2h`). |

Exit status: 0 if all relevant jobs are Done, 2 if terminal but not Done, 3 on timeout, 1 on error.
Example: `kubeadp-cli job wait a1b2c3d4 e5f6a7b8 --all --timeout 1h`

## `result`

```bash
kubeadp-cli job result [OPTIONS] <JOB_ID>
```

Prints the final structured response text produced by a completed agent job.

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli job result a1b2c3d4`

## `review`

```bash
kubeadp-cli job review [OPTIONS] <JOB_ID>
```

Spawns a new plan-mode agent in the target job's worktree to review its diff.

| Option | Argument | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `--reviewer-model` | `<REVIEWER_MODEL>` | Server default | Model override for the reviewer agent. |

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli job review a1b2c3d4 --reviewer-model reviewer-model-x`

## `commit`

```bash
kubeadp-cli job commit [OPTIONS] <JOB_ID>
```

Commits uncommitted changes inside the specified job worktree.

| Option | Argument | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `-m, --message` | `<MESSAGE>` | Prompt summary | Commit message text. |
| `--only` | `<ONLY>` | All | Restrict commit to specific pathspecs (repeatable). |
| `--exclude` | `<EXCLUDE>` | None | Exclude pathspecs from commit (repeatable). |

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli job commit a1b2c3d4 -m "feat: implement feature"`

## `files`

```bash
kubeadp-cli job files [OPTIONS] <JOB_ID> [PATH]
```

Lists directories and files inside the job's worktree path.

| Option | Argument | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `--depth` | `<DEPTH>` | None | Maximum traversal depth clamped to 1..=4. |

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli job files a1b2c3d4 src/ --depth 2`

## `cat`

```bash
kubeadp-cli job cat [OPTIONS] <JOB_ID> <PATH>
```

Outputs the contents of a single text file from the job worktree.

| Option | Argument | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `--lines` | `<A:B>` | Whole file | 1-based inclusive line range (e.g. `10:50`, `20:`, `:30`). |
| `--max-bytes` | `<MAX_BYTES>` | 1048576 | Maximum bytes to output (hard limit 8388608). |

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli job cat a1b2c3d4 src/main.rs --lines 1:100`

## `discard`

```bash
kubeadp-cli job discard [OPTIONS] <JOB_ID> <PATH>...
```

Deletes named untracked files from the job's worktree.

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli job discard a1b2c3d4 temp.txt debug.log`

## `export`

```bash
kubeadp-cli job export [OPTIONS] <JOB_ID>
```

Downloads committed worktree changes to the client machine as a patch or tarball.

| Option | Argument | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `-m, --message` | `<MESSAGE>` | None | Commit uncommitted changes prior to export. |
| `--only` | `<ONLY>` | All | Export only changes matching pathspecs (repeatable). |
| `--exclude` | `<EXCLUDE>` | None | Exclude changes matching pathspecs (repeatable). |
| `--out` | `<OUT>` | `./<id>.patch` | Output file path on client. |
| `--tar` | None | Disabled | Export tar archive of changed files instead of Git patch. |
| `--allow-large` | None | Disabled | Allow exports exceeding the 50 MiB threshold. |
| `--force` | None | Disabled | Overwrite destination file if already present. |

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli job export a1b2c3d4 --out ./changes.patch`

## `interrupt`

```bash
kubeadp-cli job interrupt <JOB_ID>
```

Interrupts a running job (emulated process-group SIGTERM then SIGKILL). Unlike `kill`, no kill bookkeeping is recorded; the job stays resumable with `retry`.

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli job interrupt a1b2c3d4`

## `pause`

```bash
kubeadp-cli job pause [OPTIONS] <JOB_ID>
```

Pauses or resumes a job's E4 emulation flag; messages queue while paused.

| Option | Argument | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `--paused` | `<true\|false>` | `true` | `true` pauses, `false` resumes. Given without a value it defaults to `true`. |

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli job pause a1b2c3d4`
Example: `kubeadp-cli job pause a1b2c3d4 --paused false`

## `message`

```bash
kubeadp-cli job message <JOB_ID> <MESSAGE>
```

Delivers a message to a running job. Engines without a native mid-run channel (the batch harnesses) queue it to the job worktree's `.engine-message-queue`, delivered at the next turn.

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli job message a1b2c3d4 "please fix the build error"`

## `fork`

```bash
kubeadp-cli job fork <JOB_ID>
```

Forks a job's worktree into a new run (emulated worktree copy seeded from the source job's worktree), returning the new run id.

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli job fork a1b2c3d4`

## `compact`

```bash
kubeadp-cli job compact <JOB_ID>
```

Compacts a job's context (emulated summarise-then-restart).

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli job compact a1b2c3d4`

## `revert`

```bash
kubeadp-cli job revert [OPTIONS] <JOB_ID>
```

Reverts a job's worktree to its latest engine checkpoint; an empty commit unreverts.

| Option | Argument | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `--commit` | `<COMMIT>` | Empty | Commit to revert to; empty restores the work `revert` discarded. |

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli job revert a1b2c3d4 --commit aabbccdd`

## `todo`

```bash
kubeadp-cli job todo <JOB_ID>
```

Returns the job's structured todo list, collected from its event stream by the emulation layer.

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli job todo a1b2c3d4`

---

## Worker commands

These verbs live under the `kubeadp-cli worker` sub-menu and manage the worker daemon directly (they require `--remote` / `AGENT_RUN_REMOTE`).

## `init`

```bash
kubeadp-cli worker init [OPTIONS]
```

Ensures server authentication and runtime state directories exist, optionally extracting secrets to files.

| Option | Argument | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `--from-env` | `<FROM_ENV>` | None | Read named environment variable from server environment (requires `--to`). |
| `--to` | `<TO>` | None | Destination path on server to write variable content with mode 0600. |
| `--hindsight-url` | `<HINDSIGHT_URL>` | None | Set Hindsight API base URL in server configuration. |
| `--hindsight-bank` | `<HINDSIGHT_BANK>` | None | Set default memory bank in server configuration. |
| `--hindsight-api-key` | `<HINDSIGHT_API_KEY>` | None | Set Hindsight API key in server configuration. |
| `--hindsight-profile` | `<HINDSIGHT_PROFILE>` | None | Set Hindsight profile name in server configuration. |

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli worker init --from-env SECRET_KEY --to /home/agent/.secrets/key`

## `projects`

```bash
kubeadp-cli worker projects [OPTIONS]
```

Displays available repository projects under the server workspace root with sync state and job counts.

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli worker projects`

## `info`

```bash
kubeadp-cli worker info [OPTIONS]
```

Outputs server health, configuration parameters, disk capacity, auth state, and available toolchains.

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli worker info`

## `models`

```bash
kubeadp-cli worker models [OPTIONS]
```

Queries the server's configured engine binary and outputs supported model aliases and labels.

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli worker models`

## `repair`

```bash
kubeadp-cli worker repair [OPTIONS] <JOB_ID>
kubeadp-cli worker repair --all
```

Repairs a job's orphaned Git worktree, re-attaching it to the worker's private repository; `--all` repairs every dangling worktree.

| Option | Argument | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `--all` | None | Disabled | Repair every dangling worktree instead of a single job (conflicts with `<JOB_ID>`). |

Per job, the outcome is one of `repaired`, `healthy` (already attached), or `failed` with a reason; jobs started with `--from-worktree` are not managed and cannot be repaired. With `--all`, one line is printed per job and the JSON payload carries a `results` array of `{job_id, result, reason?}` objects.

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli worker repair a1b2c3d4`
Example: `kubeadp-cli worker repair --all`

## `gc`

```bash
kubeadp-cli worker gc [OPTIONS]
```

Garbage collects terminal jobs older than the retention threshold.

| Option | Argument | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `--older-than` | `<OLDER_THAN>` | `14d` | Age cutoff duration (e.g. `14d`, `48h`). |
| `--project` | `<PROJECT>` | None | Restrict garbage collection to a specific project. |
| `--max-jobs` | `<MAX_JOBS>` | None | Retain at most N terminal jobs; prunes oldest beyond limit. |
| `--dry-run` | None | Disabled | Print candidate jobs without executing deletions. |
| `--purge-logs` | None | Disabled | Delete log files of terminal non-Done jobs. |

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli worker gc --older-than 7d --dry-run`

## `auth`

```bash
kubeadp-cli worker auth [OPTIONS]
```

Initiates or completes an interactive OAuth flow for the server's configured engine.

| Option | Argument | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `--code` | `<CODE>` | Stdin | Verification code obtained from OAuth success page. |

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli worker auth --code 4/0AX4XfWh...`

## `remote-control`

```bash
kubeadp-cli worker remote-control <enable|disable|status>
```

Manages the lifecycle of the configured engine's remote-control daemon on the API server (`agy remote-control`, `claude remote-control`; an engine without native remote control answers 501).

The instance name is picked up automatically from the hostname of the API pod (for example `agent-run-api-7dd98d589f-9hbdd`); it cannot be set per call. It changes whenever the pod is replaced, so run `enable` again after a rollout. The commands require `AGENT_RUN_REMOTE_CONTROL` to be enabled on the server (see [Configuration](configuration.md)); otherwise the server answers 403 `remote_control_disabled`.

| Option | Argument | Default | Meaning |
| :--- | :--- | :--- | :--- |
| *(none)* | — | — | None besides global options. |

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli worker remote-control status`

## `jobset`

```bash
kubeadp-cli worker jobset <JOBSET_ID>
```

Ends a jobset named by its id: bumps its epoch, marks it ended (old credentials stop verifying) and persists the membership store. Requires the operator bearer token.

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli worker jobset my-prod-run`

---

## Quota commands

These verbs live under the `kubeadp-cli quota` sub-menu.

## `quota`

```bash
kubeadp-cli quota show [OPTIONS]
```

Displays remaining model provider request quotas and reset windows.

| Option | Argument | Default | Meaning |
| :--- | :--- | :--- | :--- |
| `--fresh` | None | Disabled | Bypass server 60s quota cache and query provider live. |

### Daily Pacing

For each bucket whose limit name contains `weekly`, `show` computes the daily pace after the table rows: one text line `pacing: <group> weekly: used <U>%, day <N> of 7, allowance <A>% -> OVER PACE` (or `-> within pace`, `A` with one decimal). The JSON payload gains a `pacing` array of `{group, used_percent, window_day, allowance_percent (one decimal), over_pace}` objects, one per weekly bucket. Each over-pace entry also emits the stderr warning `warning: <group> weekly quota is over its daily pace (used <U>%, allowance <A>% on day <N> of 7): delegate to a Qwen task instead`; the low-remaining (<=10%) warnings are unchanged. When talking to a unified-quota worker (`quota.v2`), `show` also prints `decision: mode=<mode>, can_use=<x.x>%, allowed=<bool> [(<reasons>)]` and passes through the `snapshots` and `decision` fields in `--json`.

The allowance is the day-of-window times 100/7 percent, where the day-of-window is `7 -` whole days until the reset time, clamped to 1..=7 (a missing or unparseable reset time yields no pacing entry; `used_percent` is `100 - remaining_percent`). A bucket is over pace when its used percent is at or above the allowance.

Exit status: 0 on success, 1 on error.
Example: `kubeadp-cli quota show --fresh`
