---
sidebar_position: 5
title: Job model
description: How a Job binds to a worker job and shares its lifecycle
---

This page describes the Job model: what a Job is, how it binds to a job on an Agent's worker, and the core concepts of the worker job lifecycle.

## What a Job is

A **Job** is one job execution — the primary API. For Jobs that reference an Agent, the job runs on the Agent's `kubeadp-agent` worker, and the Job and the job on the worker are bound one to one and share one lifecycle.

An Agent's server Pod runs `kubeadp-agent worker`, which executes the harness (Antigravity, Claude Code or OpenCode) in a sandboxed git worktree per job. A Job that references the Agent runs a small `job-submit` Pod, which submits the job to the worker's job API, streams the job log into the Pod log and exits with a code reflecting the final job status.

## Binding

A Job that references an Agent (`agentRef`) is bound to its worker job:

- **Identity.** The worker assigns the job id; the controller stores it in `status.jobId` (shown by `kubectl get jobs` as the JOB ID column) and mirrors the worker's state (status, engine, model, times, branch, commit, diff, todo, usage, result) into `status.worker`. The id is learned from the `job-submit` Pod's log while the job runs, so a Job is bound before it finishes.
- **Attach.** `spec.attach.jobId` binds a Job to a job that already exists on the worker; nothing is started.
- **Control.** `spec.actionRequests` carries declarative actions (retry, kill, message, commit, fork, and more). The controller executes each request once, in order, and records the outcome in `status.actions`. The REST API and the UI write the same requests, so `kubectl` and the dashboard behave identically. A fork becomes its own Job when the worker has a job record for it.
- **Deletion.** A finalizer (`kubeadp.io/worker-job`) kills the worker job if it is running and cleans it up; the annotation `kubeadp.io/retain-worker-job: "true"` keeps it. A worker that is down does not block the deletion.
- **Loss.** If the worker no longer knows the job (for example a pod restart without persistence), the Job fails with worker status `lost`. Enable Agent persistence (sessions for the job records, workspace for worktrees) to keep jobs across restarts.

See [Job control](../guides/job-control.md) for the full list of actions and the mapping to the worker API.

## Where the work happens

Every job runs in its own git worktree of a *project* under the Agent `workspaceDir`. The project is `spec.project` or the project annotation; without either, it is the repository of the Agent git contexts when there is exactly one, and otherwise the empty default project `workspace`. The patch is available via the worker's diff endpoint and mirrored in `Job.status.job.diff`. See [Projects](projects.md) for the project resolution rules and the workspace layout.

## Engine selection

Each Agent or AgentTemplate can specify `spec.engine` — one of `antigravity`, `claude-code`, or `opencode`. The engine is selectable on the Agent or AgentTemplate only, never per Job and never per AgentSession. Model and effort are configured per Job via `spec.model` and `spec.effort`, overriding worker defaults.

See [Multi-engine](../guides/multi-engine.md) for how the harnesses compare.

## Timeout and stop

- **Timeout.** `spec.timeout` is sent to the worker as `max_runtime`; the timeout clock starts when the Job enters the Running phase, not at creation. When exceeded, the controller deletes the Pod (SIGTERM) and sets `Phase=Completed` with condition `Stopped`, reason `Timeout`. If not set, the Job runs indefinitely.
- **Stop.** Annotate the Job `kubeadp.io/stop=true` to signal the worker to terminate the underlying job. Prefer this over `kubectl delete job`; logs are lost when stopped.

## Worker configuration

Agents and AgentTemplates define typed worker configuration in `spec.worker` — for example `maxParallel`, `gcMaxAgeDays`, `stallPolicy`, `sandbox`, `hindsight`. See [Agent configuration reference](../reference/agent-spec.md).

## Template Jobs

Jobs that reference an AgentTemplate (`templateRef`) create ephemeral standalone Pods that run independently. They are bound directly to the Pod lifecycle rather than to a worker job, so they do **not** carry worker job state. For background on the two paths, see [Architecture](architecture.md).

## Live status

`Job.status.jobId` (the worker job id) and `Job.status.worker` reflect real-time job state: branch, commit, diff statistics, todo items, and — for Jobs that reference an Agent — the session summary with token usage and estimated cost. The session info is populated after the Job completes. See [Observability](../guides/observability.md) and [Logs](../guides/logs.md).
