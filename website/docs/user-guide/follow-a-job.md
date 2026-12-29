---
title: Follow a job
description: Read every Job and worker state, inspect transcripts, diffs, files, and logs, and browse peer job files.
---

This page shows how to check whether a Job is progressing, waiting, finished, or stuck, and where to inspect its output. Open it right after starting a Job or whenever a Job stays in the same state longer than expected. If you do not check a finished Job's `Succeeded` condition and **Diff** tab, you can mistake a `Completed` Job that failed or timed out for a successful change.

## Job phases and what to do

This table explains every value in `status.phase` and the next action to take.

| Phase | Meaning | What to do |
| --- | --- | --- |
| `Pending` | Created and waiting for validation, Agent startup, or a `Warn`-mode quota override. | Wait briefly; if it stays `Pending`, open the **Overview** tab and check Conditions (see [Problems](problems.md)). |
| `Queued` | Waiting for a free Agent slot (`maxConcurrentJobs`), start quota, sandbox readiness, or an Agent pod update. | Wait for active Jobs to finish or check the condition reason on **Overview**. |
| `Running` | Bound to a 12-character worker job ID and executing on the Agent. | Follow **Transcript** and **Logs**; use **Actions** (`Message`, `Pause`, `Interrupt`, `Stop`) if it drifts. |
| `Completed` | The worker job ended. `Completed` does **not** guarantee success. | Check the `Succeeded` condition and **Worker** status (`done` vs `failed` or `Timeout`), then open **Diff** or [Results](results.md). |
| `Failed` | Could not start or was aborted (`Lost`, `JobStalled`, `AgentNotFound`, `ProjectNotAttached`, `RepositoryRequired`, `ProviderQuotaDenied`). | Read the failure reason on **Overview**, fix the cause, and retry or create a new Job. |

## Worker statuses and what to do

When the Agent reports a worker status, this table explains what happened and what to do next.

| Worker status | Meaning | What to do |
| --- | --- | --- |
| `running` | Actively executing in its worktree. | Watch progress or send a **Message** if you need to steer it. |
| `paused` | Turn stopped; worktree and conversation kept; slot freed. | Choose **Resume** in **Actions** when ready to continue. |
| `done` | Agent finished normally. | Review **Diff** and move to [Results](results.md). |
| `failed` | Worker run ended with an error. | Inspect **Logs** and **Transcript**, then **Retry** with guidance or start a new Job. |
| `incomplete` | Run stopped before finishing all requested work. | **Retry** with a prompt to finish the remaining steps. |
| `quota-exhausted` | Model provider returned a quota error. | Wait for quota reset or **Retry** with a different model. |
| `killed` | Terminated immediately by **Kill** or stop. | Inspect partial **Diff**, then **Retry** or delete the Job. |
| `self-terminated` | Engine exited on its own before completing normally. | Check **Logs** for the exit cause before retrying. |
| `lost` | Worker has no record of this Job (for example, restart without persistence). | Start a new Job; ask an operator to enable Agent persistence if it repeats. |

## Follow a Job in the console

Open **Jobs** in the sidebar and click the Job name. The detail page contains seven tabs, each answering a different question.

| Tab | What it shows |
| --- | --- |
| **Overview** | Phase, worker status, Agent, Project, repository, model, conditions, stall status, and action history. |
| **Diff** | Unified diff of all changes made inside the Job's Git worktree. |
| **Files** | File browser for the Job's worktree. |
| **To-Do List** | Structured task list maintained by the Agent during the run. |
| **Transcript** | Turn-by-turn conversation, tool calls, and replies from the engine. |
| **Logs** | Live or stored output stream from the worker job. |
| **Access** | Role-based access rules applying to this Job. |

![Job page with the actions in the header and the tabs below](/img/console/job.jpg)

## Follow a Job from the command line

```bash
# Watch phase, Agent, worker Job ID, and worker status
kubectl get jobs.kubeadp.io -n demo -w

# Short name works too
kubectl get kj -n demo

# Inspect full status and conditions
kubectl describe job.kubeadp.io fix-pagination -n demo

# Print logs and diff with kubeadp-cli
kubeadp-cli job logs fix-pagination -n demo
kubeadp-cli job diff fix-pagination -n demo
```

You see the `JOB ID` column populate once the Agent accepts the Job, and `job diff` prints the current unified patch.

## Inspect files of peer Jobs

Members of the same jobset (orchestrator Sessions and worker Jobs, on the same Agent or across Agents) can read each other's uncommitted worktree files read-only without Git:

- **CLI:** `kubeadp-cli job files <job_id>` lists files; `kubeadp-cli job cat <job_id> <path>` reads a file (size-capped and secret-masked).
- **MCP tools:** `peer_files(job, path?)` and `peer_cat(job, path, offset?, limit?)` accept `<job_id>` locally or `<agent>/<job_id>` on another Agent.

Access stays strictly inside the jobset; outside callers receive `403 jobset_route_forbidden`.

## Related pages

- [Job actions](job-actions.md) — message, retry, interrupt, pause, resume, fork, compact, commit, export, or kill a Job.
- [Results](results.md) — turn a Job's diff into commits, archives, or a pull request.
- [Job lifecycle](../concepts/job-lifecycle.md) — liveness checks, timers, and automatic stall recovery.
- [Conditions and reasons](../reference/conditions-and-reasons.md) — complete list of condition types and reasons.
