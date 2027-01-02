---
title: Jobs
description: Start a Job using the New Job form or kubectl, choose its inputs, and understand timeout versus maxRuntime.
---

A Job runs one coding task on an Agent inside an isolated Git worktree (a separate checkout on its own branch). Create a Job whenever you want an Agent to investigate a bug, edit code, or prepare a patch without an interactive terminal session. Before you start, your namespace needs an Agent that hosts `jobs` with at least one attached Project. If you leave optional settings empty, the Job inherits defaults from its Project, Agent, Template, and Cluster Configuration.

## Start a Job

Use the **New Job** form in the console unless you are automating Job creation in Git or scripts.

**Console**

1. Choose your namespace in the **header** namespace selector.
2. Open **Jobs** in the sidebar and click the red + button to open **New Job**.
3. Complete **Task**: **Prompt** (required), optional **Display Name** and **Name** (the object name is derived if left empty), and **Plan Only** if the Agent should plan without editing files.
4. Complete **Agent and Project**: **Agent** (required), **Project** (required), **Repository** (required when the Project has multiple repositories), **Branch** (optional Git ref), **Model** (required), and optional **Effort**.
5. Expand any **Optional Input** or **Optional Settings** sections you need:
   - **Initial State** — choose `Branch`, `Branch with inline patch` (**Patch**), `Branch with patch from ConfigMap` (**ConfigMap**, **Key**, **Optional Reference**), or `Worktree of another job` (**Source Job**).
   - **Contexts**, **Instructions**, **Skills**, **MCP Servers**, **Credentials** — attach extra reference data, rules, tools, or per-run Secrets.
   - **Limits and Retries** — **Time Limit**, **Maximum Runtime**, **Answer Limit** (Antigravity only), **Automatic Retry of Stalled Jobs** (default `On`), **Compact Before Retry** (default `On`), **Stalled After** (`20m`), **Retries** (`2`), **Retry Backoff** (`1m`), and **Maximum Backoff** (`10m`).
   - **Sandbox** — **Engine Sandbox** (default `Off`), **Proxy**, **Workspace Directories**, **Read-Only Paths**, **Read-Write Paths**, and **Inherited Environment Variables**.
   - **Memory** — **Memory** (default inherited from project), **Save After Each Turn** (default inherited from project), and **Recall Query** (default: the prompt).
   - **Access** — declare Kubernetes permissions for this Job's own ServiceAccount (default: none).
6. Click **Create**.

When creation succeeds, the console opens the Job detail page and shows a confirmation toast (`Job "<name>" created`). Jobs are immutable after creation; use **Retry** with a new prompt to continue one.

![New Job form with the Task section and the list of optional sections](/img/console/new-job.jpg)

**kubectl**

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: fix-pagination
  namespace: demo
spec:
  agentRef:
    name: backend
  project: web-app
  repository: api
  gitRef: main
  model: opencode/big-pickle
  effort: medium
  description: Fix the off-by-one bug in the pagination handler and add a unit test.
```

```bash
kubectl apply -f fix-pagination.yaml
```

You see `job.kubeadp.io/fix-pagination created`. Both `spec.agentRef` and `spec.project` are immutable after creation, and you cannot pick an engine on a Job because every Job uses its Agent's engine.

## `timeout` versus `maxRuntime`

Use `spec.timeout` unless you specifically need a separate per-attempt worker cap.

- **`spec.timeout`** is enforced by the controller over the Job's `Running` duration (starting when `status.startTime` is set, excluding `Pending` and `Queued` time). The controller also forwards `timeout + 1m` as the runner's `max_runtime` backstop if the controller is temporarily unavailable.
- **`spec.maxRuntime`** sets the runner's `max_runtime` directly for a single attempt and overrides `spec.timeout` for that parameter. It does not turn off the controller's `spec.timeout` check.

When `spec.timeout` expires, the controller stops the Job and sets phase `Completed` with condition `Stopped` and reason `Timeout`.

## Most-used settings

| Setting | Default | When to change it |
| --- | --- | --- |
| `spec.displayName` | Object name | You want a human-readable title that can be changed later without renaming the Job. |
| `spec.repository` | Project's only repo | Your Project has more than one repository (otherwise the Job fails with `RepositoryRequired`). |
| `spec.gitRef` | Default branch | The fix must start from a release branch, feature branch, tag, or commit SHA. |
| `spec.effort` | Agent / worker default | A task needs lighter (`low`) or deeper (`high`, `max`) reasoning effort than usual. OpenCode uses it as the variant of the model: a level the model does not offer ends the job with the error `Variant unavailable`. |
| `spec.plan` | `false` | You want a written proposal before letting the Agent modify files. |
| `spec.timeout` | No limit | A runaway run should stop automatically after a maximum `Running` duration. |
| `spec.maxRuntime` | `timeout + 1m` | One worker attempt needs a tighter cap than the overall Job timeout. |
| `spec.sandbox` | `false` | You want Antigravity's extra sandbox; kubeadp's own sandbox is always on. |
| `spec.fromWorktree` | None | You are continuing work from uncommitted files in another Job's worktree. |
| `spec.fromPatch` | None | You want to apply a `git diff` or `git format-patch` before the Agent starts. |

For every field and validation rule, see the [Job resource reference](../reference/resources/job.md).

## Limits

- `spec.displayName` is at most 128 characters; `spec.addDirs` accepts at most 32 entries.
- `spec.proxy` and `spec.fromWorktree` are limited to 512 characters.
- `spec.fromPatch` accepts either `text` or `configMapKeyRef`, not both.
- `spec.contexts` cannot be combined with `spec.fromWorktree` pointing at another worktree.
- Per-run `spec.credentials` are delivered privately per run and never mounted into the Agent pod.

## Related pages

- [Follow a job](follow-a-job.md) — check states, transcripts, diffs, files, and logs.
- [Job actions](job-actions.md) — steer, pause, stop, retry, or fork a running Job.
- [Results](results.md) — review diffs, commit, export, or push to a pull request.
- [Templates and defaults](../operator-guide/templates-and-defaults.md) — see which value wins across Job, Agent, Template, and Cluster Configuration.
