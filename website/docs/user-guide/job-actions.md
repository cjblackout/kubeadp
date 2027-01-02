---
title: Job actions
description: Steer, pause, resume, retry, fork, compact, commit, export, or stop a Job, and choose between Interrupt, Pause, Stop, and Kill.
---

Once a Job starts on its Agent, you can steer it, continue its worktree, or end it from the **Actions** menu on the Job detail page, through `spec.actionRequests`, or with shortcut annotations. Use these actions whenever a run drifts, pauses on a bad approach, or finishes with follow-up work. If you delete a Job instead of stopping it, you lose its running task and worktree unless you set `kubeadp.io/retain-worker-job: "true"`.

## Interrupt, Pause, Stop, and Kill compared

Use **Pause** when you expect to continue later, **Interrupt** when you want to cut off the current turn and reply right away, **Stop** when you are scripting with `kubectl`, and **Kill** when you want immediate termination.

| Action | Stops the running turn? | Frees Agent slot? | Pauses stall & timeout clocks? | Keeps worktree & conversation? | How to continue |
| --- | --- | --- | --- | --- | --- |
| **Interrupt** | Yes | No | No | Yes | Send a **Message** or **Retry** with a new prompt. |
| **Pause** | Yes | Yes | Yes | Yes (persists across restarts) | Click **Resume** (held messages deliver in order). |
| **Stop** (`kubeadp.io/stop=true`) | Yes (terminates job) | Yes | Job ends (`Completed` / `UserStopped`) | Yes | **Retry** with a follow-up prompt. |
| **Kill** | Yes (terminates immediately) | Yes | Job ends (`Completed` / `Killed`) | Yes | **Retry** with a follow-up prompt. |

## All actions in the menu

| Console label | Action key | When to use it |
| --- | --- | --- |
| **Message** | `message` | You want to give extra guidance to a running Job without stopping it. The result records what actually happened: **delivered** (stored in the engine's conversation and visible in the turn running now), **stored** (saved in the conversation, seen at the next step or turn), or **queued** (held, delivered at the next resume or retry). A message to an **interrupted** Job resumes it at once: the new turn starts with the message as its newest user message (compaction off) and the result is `delivered`. |
| **Retry** | `retry` | You need to continue or re-run a Job in the same worktree (a prompt is required if worker status is `done`). You can toggle **Compact Before Retry** and pick a different model. |
| **Interrupt** | `interrupt` | The Agent is pursuing a wrong turn and you want to cut it off immediately. The Job is kept — it stays `Running` and holds its slot, and you continue it with **Message** (a message resumes it at once) or **Retry**. |
| **Pause** | `pause` | You want to free the Agent slot and resume later with held messages intact. |
| **Resume** | `resume` | A paused Job is ready to continue (with an optional prompt). |
| **Compact** | `compact` | The conversation history is getting long and needs summarizing before more turns. |
| **Fork** | `fork` | You want to try an alternative approach in a new Job without touching this Job's worktree. |
| **Review** | `review` | You want a second Job to review this Job's changes. |
| **Commit** | `commit` | Uncommitted worktree changes should be saved as a Git commit. |
| **Unrevert** | `unrevert` | You reverted a commit and want to undo that revert. |
| **Export** | — | You want to download the Job's changes as `<name>.tar.gz` (prompts **Commit and Export** if uncommitted changes exist). |
| **Delete Untracked Files** | `discard` | You want to remove specific newly created files from the worktree. |
| **Clean** | `clean` | Temporary worker state for the Job should be cleaned. |
| **Kill** | `kill` | A Job must stop immediately and will not be paused. A Job that has not started yet ends without running. |

Actions appear only when the Agent's engine supports them; items labeled `emulated` are simulated by kubeadp when an engine lacks a native command.

Message results by engine: an **OpenCode** job stores the message in the engine's own conversation through the job's private `opencode serve` child, so the result is `delivered` or `stored`. A **Claude Code** or **Antigravity** job has no live channel for a running job (the engine's stdin is consumed by its own driver), so the message always reports `queued` and is injected at the start of the next turn (resume or retry). Queued messages of a running **OpenCode** job are stored into the engine's conversation as soon as its private `opencode serve` child is reachable, so a `queued` result on an OpenCode job is transient. A message to an **interrupted** Job of any engine resumes it: the worker stores the message and starts the next turn with it as the newest user message (compaction off), and the action is recorded as `delivered`.

## Use shortcut annotations with kubectl

For quick scripting without editing `spec.actionRequests`:

```bash
# Stop a running Job
kubectl annotate job.kubeadp.io fix-pagination -n demo kubeadp.io/stop=true

# Retry a Job with a follow-up prompt (change the nonce value for each retry)
kubectl annotate job.kubeadp.io fix-pagination -n demo \
  kubeadp.io/retry=retry-1 \
  kubeadp.io/retry-prompt="Fix the remaining edge case and re-run tests" \
  kubeadp.io/retry-compact="true" --overwrite
```

A Retry after a Stop continues the Job and removes the `kubeadp.io/stop` annotation. A Stop cancels a Retry that still waits for a slot.

You see a new entry appear in `status.actions` (or condition `ActionQueued` with `WaitingForCapacity`, `WaitingForQuota`, `WaitingForAgent`, or `WaitingForWorker` while waiting for a slot). A queued action times out after 30 minutes only when the wait cannot progress, such as a suspended Agent.

## Declarative actions with `spec.actionRequests`

`spec.actionRequests` is a history list you only append to (at most 100 entries; earlier requests stay recorded). Each request uses a unique `id`, runs once, and records its outcome in `status.actions`.

:::warning Deleting a Job cleans its worker job
Deleting a Job kills a running worker job and removes its worktree. Add annotation `kubeadp.io/retain-worker-job: "true"` before deleting if you need to keep the worker job.
:::

## Related pages

- [Follow a job](follow-a-job.md) — check phases, worker statuses, and action history.
- [Results](results.md) — review diffs, commit, export, fork, and push changes.
- [Job lifecycle](../concepts/job-lifecycle.md) — how actions interact with retries and stall recovery.
- [Labels and annotations](../reference/labels-and-annotations.md) — all Job annotations and labels.
