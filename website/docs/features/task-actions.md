# Task Actions & `agent-run` Parity

KubeOpenCode `Task` resources provide declarative parity with `agent-run` jobs.

## `agent-run` / Worker API Parity Table

| `agent-run` / Worker Option | `Task.spec` Field | Worker `POST /api/v1/jobs` Field |
| --- | --- | --- |
| `--project` | `spec.project` | `project` |
| `--git-ref` | `spec.gitRef` | `git_ref` |
| `--model` | `spec.model` | `model` |
| `--effort` | `spec.effort` (`low\|medium\|high\|max`) | `effort` |
| `--sandbox` | `spec.sandbox` | `sandbox` |
| `--add-dir` | `spec.addDirs` | `add_dirs` |
| `--plan` | `spec.plan` | `plan` |
| `--print-timeout` | `spec.printTimeout` | `print_timeout` |
| `--mode` | `spec.mode` | `mode` |
| `--proxy` | `spec.proxy` | `proxy` |
| `--jobset` | `spec.jobset` | `jobset_id` |
| `--hindsight` | `spec.hindsight.enabled` | `hindsight` |
| `--hindsight-bank` | `spec.hindsight.bank` | `hindsight_bank` |
| `--hindsight-query` | `spec.hindsight.query` | `hindsight_query` |
| `--from-worktree` | `spec.fromWorktree` | `from_worktree` |
| `--from-patch` | `spec.fromPatch` | `from_patch_content` |
| `--max-runtime` | `spec.maxRuntime` (or `spec.timeout`) | `max_runtime` |

> **Note:** `engine` is selectable **only** on `Agent` / `AgentTemplate`, never per `Task`.

## Task Phase Transitions

- `Pending` -> `Queued` (when Agent `maxConcurrentTasks` is reached) or `Running` (Pod created).
- `Queued` -> `Running` when Agent capacity becomes available.
- `Running` -> `Completed` (worker job `done`, or stopped via `kubeopencode.io/stop=true` / `timeout` with `Stopped` condition).
- `Running` -> `Failed` (worker job `failed`, `incomplete`, `quota-exhausted`, `killed`, `self-terminated`, or `lost` when worker returns 404).
- `Completed` / `Failed` -> `Running` when a `retry` actionRequest (or `kubeopencode.io/retry=<nonce>`) is executed.
- `timeout` vs `maxRuntime`: `spec.timeout` controls Pod/controller timeout; `spec.maxRuntime` (if set, else `spec.timeout`) is sent to the worker as `max_runtime`.

## Declarative Task Actions (`spec.actionRequests`)

Each item in `spec.actionRequests` has a unique `id` and is executed **at most once** by the controller, with the result recorded in `status.actions`:

```yaml
apiVersion: kubeopencode.io/v1alpha1
kind: Task
metadata:
  name: example-actions
spec:
  agentRef:
    name: devbox
  actionRequests:
    - id: act-1
      type: message
      prompt: "Focus on unit tests first."
    - id: act-2
      type: pause
    - id: act-3
      type: resume
    - id: act-4
      type: interrupt
    - id: act-5
      type: compact
    - id: act-6
      type: fork
      prompt: "Try alternative approach"
    - id: act-7
      type: review
      model: anthropic/claude-3-7-sonnet
    - id: act-8
      type: commit
      prompt: "feat: add unit tests"
      only: ["internal/"]
      exclude: ["*.tmp"]
    - id: act-9
      type: revert
    - id: act-10
      type: unrevert
    - id: act-11
      type: discard
      files: ["scratch.txt"]
    - id: act-12
      type: retry
      prompt: "Re-run with updated instructions"
    - id: act-13
      type: kill
    - id: act-14
      type: clean
```

Shortcut annotations:
- `kubeopencode.io/stop: "true"` — stops a running Task.
- `kubeopencode.io/retry: "<nonce>"` (with optional `kubeopencode.io/retry-prompt`) — triggers a one-time `retry` action.
