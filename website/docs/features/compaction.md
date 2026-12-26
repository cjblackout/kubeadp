# Compaction

Compaction summarizes a long conversation so that a session or a job can keep
going once the context window is full. It is configured per Agent and applies
to every session and every job of that Agent, on every engine.

## Configuration

Compaction is configured under `spec.compaction`.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: compacting-agent
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  compaction:
    auto: true
    thresholdTokens: 100000
    keepTokens: 20000
    model: claude-sonnet-4
    instructions: "Keep all open questions and decisions"
    beforeRetry: true
```

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `auto` | boolean | `true` | Compact the conversation automatically before the context is full. |
| `thresholdTokens` | integer (minimum 1000) | unset | Context size in tokens at which automatic compaction happens. |
| `keepTokens` | integer (minimum 0) | unset | Size in tokens of the newest part of the conversation kept word for word after compaction. Must be smaller than `thresholdTokens` when both are set. |
| `model` | string (maximum 256) | unset | Model that writes the compaction summary. |
| `instructions` | string (maximum 4096) | unset | Free text describing what the compaction summary must keep. |
| `beforeRetry` | boolean | `true` | Compact the conversation before a job is restarted with a retry. |

The `beforeRetry` field is **on by default**: a job is never restarted without
compaction unless compaction is explicitly turned off. A retry whose compaction
fails does not start and shows the error; only `compact: false` on the retry or
`beforeRetry: false` on the job or Agent starts the retry without compaction.

The order is: checks (state, free slot, quota), compaction, memory recall, start.
While the conversation is compacted, the job:

- is running, holds its slot and is shown as **Compacting**
  (`status.worker.live.compacting`),
- does not count as stalled,
- queues messages and delivers them with the start,
- can be killed or paused: the compaction ends and nothing starts; a resume
  compacts again.

### Inheritance

Every field is resolved per field from the Agent, then the AgentTemplate, then
`KubeadpConfig.spec.agentDefaults`, then the built-in default. An unset field
means "inherit from the next level". The resolved value is reported in the
Agent status.

## Overriding Compaction for One Job

A single job can override the Agent compaction for a retry through
`Job.spec.compaction`:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: one-off
spec:
  agentRef:
    name: compacting-agent
  project: web-app
  model: opencode/big-pickle
  compaction:
    beforeRetry: false
```

The same block is available on a CronJob under `spec.jobTemplate.spec.compaction`.

A retry can request compaction explicitly with the action request field
`compact` (or `compact: false` to opt out of compaction for that retry):

```bash
kubectl annotate job.kubeadp.io one-off kubeadp.io/retry-compact=false
```

## Engine Support

Compaction is supported on all engines. Field-level support depends on the
engine and is reported as a `CompactionPartlySupported` warning condition on
the Agent when a field is set the engine does not apply:

| Field | OpenCode | Claude Code | Antigravity |
|-------|----------|-------------|-------------|
| `auto` | yes | yes | no |
| `thresholdTokens` | no | yes | yes |
| `keepTokens` | yes | no | no |
| `model` | yes | no | no |
| `instructions` | no | yes | yes |
| `beforeRetry` | yes | yes | yes |

The values are read live and apply from the engine's next start (a new job or
session, or a restarted run). OpenCode applies `auto`, `keepTokens` and
`model`; it has no threshold knob and its compaction call takes no
instructions. Claude Code applies the threshold as its auto-compact window
(the engine applies a minimum window below it) and turns automatic compaction
off while manual compaction stays available. Antigravity applies the threshold
as its auto-compact override. `instructions` reaches Claude Code and
Antigravity through their restarted-run compaction. `beforeRetry` is decided
by the operator and applies on every engine.
