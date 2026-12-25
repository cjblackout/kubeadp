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
  compaction:
    beforeRetry: false
```

The same block is available on a CronJob under `spec.jobTemplate.spec.compaction`.

A retry can request compaction explicitly with the action request field
`compact` (or `compact: false` to opt out of compaction for that retry):

```bash
kubectl annotate job one-off kubeadp.io/retry-compact=false
```

## Engine Support

Compaction is supported on all engines. Field-level support depends on the
installed engine version and is reported as a `CompactionPartlySupported`
warning condition on the Agent when a field is set the engine does not apply:

| Field | OpenCode | Claude Code | Antigravity |
|-------|----------|-------------|-------------|
| `auto` | yes | no | no |
| `thresholdTokens` | yes | no | no |
| `keepTokens` | no | no | no |
| `model` | no | no | no |
| `instructions` | yes | yes | yes |
| `beforeRetry` | yes | yes | yes |

OpenCode 2.5.1 applies `auto` and `thresholdTokens` through its
`autoCompactWindow` setting. `instructions` reaches the compaction call on every
engine. Claude Code and Antigravity compact through their emulated compaction
path and apply only `instructions`; the other fields are reported as unsupported.
`beforeRetry` is decided by the operator and applies on every engine.
