---
title: Compaction
description: Decide when long conversations are summarized, for all engines, one Agent or a single Job.
---

# Compaction

A model can only read a limited amount of text at once. Compaction summarizes the conversation so far, so that a long Job or Session can continue and later turns use fewer tokens. It is on by default and works without configuration. Change it when summaries lose details that matter, or when long conversations use too much quota.

## Configure it on an Agent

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
  engine: claude-code
  compaction:
    auto: true
    thresholdTokens: 150000
    instructions: Keep all open questions and decisions.
```

A changed value applies the next time the engine starts: for a new Job or Session, or a retry. The Agent pod is not restarted.

| Setting | Default | When to change it |
| --- | --- | --- |
| `auto` | `true` | Turn it off when a conversation must stay complete and you compact by hand. |
| `thresholdTokens` | Set by the engine (minimum `1000`) | Compact earlier to use less quota, or later to keep more detail. |
| `keepTokens` | Set by the engine | Keep more of the newest messages word for word. Must be smaller than `thresholdTokens`. |
| `model` | Model of the run | Write the summaries with a cheaper model. |
| `instructions` | None | Name what a summary must never drop (at most 4096 characters). |
| `beforeRetry` | `true` | Turn it off when a retry needs the full conversation. |

Each field is taken from the first place that sets it: Agent, AgentTemplate, `KubeadpConfig.spec.agentDefaults`, built-in default.

## Engine Support

Not every engine can apply every field. If you set one the engine does not support, the Agent shows the condition `CompactionPartlySupported` and the field has no effect.

| Field | OpenCode | Claude Code | Antigravity |
|-------|----------|-------------|-------------|
| `auto` | yes | yes | no |
| `thresholdTokens` | no | yes | yes |
| `keepTokens` | yes | no | no |
| `model` | yes | no | no |
| `instructions` | no | yes | yes |
| `beforeRetry` | yes | yes | yes |

`instructions` are used when a retry compacts the conversation. Claude Code raises a threshold below its own minimum to that minimum.

## Before a retry

A retry continues the same conversation, so kubeadp compacts it first. The order is: checks (state, free slot, quota), compaction, memory recall, start. Meanwhile the Job is shown as **Compacting**, keeps its slot, does not count as stalled, and holds messages until the start.

If the compaction fails, the retry does not start and shows the error. To retry without compaction, choose one:

- For one retry: turn off **Compact Before Retry** in the retry dialog, or set the annotation `kubeadp.io/retry-compact=false` together with `kubeadp.io/retry`.
- For one Job or the Jobs of a Cron Job: set `spec.compaction.beforeRetry: false` on the Job or its template.
- For all Jobs of an Agent: set `beforeRetry: false` on the Agent.

## Compact by hand

Choose **Compact** in the **Actions** menu of a Job when its conversation has become long and more work follows. See [Job actions](../user-guide/job-actions.md).

## Related pages

- [Engines and models](./engines-and-models.md)
- [Templates and defaults](./templates-and-defaults.md)
- [Capacity and quota](./capacity-and-quota.md)
