# CRD Form Coverage Report

This report compares every `.spec` field path (leaves, lists `[]`, maps `{}`) in `charts/kubeadp/crds/*.yaml`
against the dashboard form registry (`ui/src/forms/registry/*.ts`), the not-user-configurable ignore list
(`ui/src/forms/registry/ignoredFields.ts`), and the explicit known-gaps allow-list (`ui/src/forms/registry/knownGaps.ts`).

## Summary

| Kind | Total Paths | Covered | Ignored | Gaps | Configurable Coverage |
| --- | ---: | ---: | ---: | ---: | ---: |
| `A2APolicy` | 18 | 18 | 0 | 0 | 100.0% |
| `Agent` | 614 | 598 | 14 | 2 | 97.4% |
| `AgentSession` | 94 | 87 | 0 | 7 | 92.6% |
| `AgentTemplate` | 604 | 588 | 14 | 2 | 97.4% |
| `CronJob` | 122 | 98 | 0 | 23 | 80.3% |
| `Job` | 113 | 91 | 0 | 21 | 80.5% |
| `KubeadpConfig` | 549 | 549 | 0 | 0 | 100.0% |
| `Project` | 96 | 96 | 0 | 0 | 100.0% |
| `Team` | 3 | 3 | 0 | 0 | 100.0% |
| **Total** | **2213** | **2128** | **28** | **55** | **96.2%** |

## Not User-Configurable (Ignored) Fields

### Agent (14)

- `spec.orchestrator.a2a.enabled` — Deprecated: use spec.sessions.a2a.enabled instead.
- `spec.orchestrator.a2a.labels{}` — Deprecated: use spec.sessions.a2a.labels{} instead.
- `spec.orchestrator.a2a.port` — Deprecated: use spec.sessions.a2a.port instead.
- `spec.orchestrator.instructions.global.key` — Deprecated: use spec.sessions.instructions.global.key instead.
- `spec.orchestrator.instructions.global.name` — Deprecated: use spec.sessions.instructions.global.name instead.
- `spec.orchestrator.instructions.global.optional` — Deprecated: use spec.sessions.instructions.global.optional instead.
- `spec.orchestrator.preview.portEnd` — Deprecated: use spec.sessions.preview.portEnd instead.
- `spec.orchestrator.preview.portStart` — Deprecated: use spec.sessions.preview.portStart instead.
- `spec.orchestrator.supervisor.claudeSessionArgs` — Deprecated: use spec.sessions.supervisor.claudeSessionArgs instead.
- `spec.orchestrator.supervisor.defaultSandbox` — Deprecated: use spec.sessions.supervisor.defaultSandbox instead.
- `spec.orchestrator.supervisor.heartbeatIntervalSecs` — Deprecated: use spec.sessions.supervisor.heartbeatIntervalSecs instead.
- `spec.orchestrator.supervisor.shutdownGraceSecs` — Deprecated: use spec.sessions.supervisor.shutdownGraceSecs instead.
- `spec.orchestrator.supervisor.staleHeartbeatSecs` — Deprecated: use spec.sessions.supervisor.staleHeartbeatSecs instead.
- `spec.persistence.deletionPolicy` — Deprecated: use spec.persistence.sessions.deletionPolicy and spec.persistence.workspace.deletionPolicy instead. Kept as a fallback for volumes without their own policy.

### AgentTemplate (14)

- `spec.orchestrator.a2a.enabled` — Deprecated: use spec.sessions.a2a.enabled instead.
- `spec.orchestrator.a2a.labels{}` — Deprecated: use spec.sessions.a2a.labels{} instead.
- `spec.orchestrator.a2a.port` — Deprecated: use spec.sessions.a2a.port instead.
- `spec.orchestrator.instructions.global.key` — Deprecated: use spec.sessions.instructions.global.key instead.
- `spec.orchestrator.instructions.global.name` — Deprecated: use spec.sessions.instructions.global.name instead.
- `spec.orchestrator.instructions.global.optional` — Deprecated: use spec.sessions.instructions.global.optional instead.
- `spec.orchestrator.preview.portEnd` — Deprecated: use spec.sessions.preview.portEnd instead.
- `spec.orchestrator.preview.portStart` — Deprecated: use spec.sessions.preview.portStart instead.
- `spec.orchestrator.supervisor.claudeSessionArgs` — Deprecated: use spec.sessions.supervisor.claudeSessionArgs instead.
- `spec.orchestrator.supervisor.defaultSandbox` — Deprecated: use spec.sessions.supervisor.defaultSandbox instead.
- `spec.orchestrator.supervisor.heartbeatIntervalSecs` — Deprecated: use spec.sessions.supervisor.heartbeatIntervalSecs instead.
- `spec.orchestrator.supervisor.shutdownGraceSecs` — Deprecated: use spec.sessions.supervisor.shutdownGraceSecs instead.
- `spec.orchestrator.supervisor.staleHeartbeatSecs` — Deprecated: use spec.sessions.supervisor.staleHeartbeatSecs instead.
- `spec.persistence.deletionPolicy` — Deprecated: use spec.persistence.sessions.deletionPolicy and spec.persistence.workspace.deletionPolicy instead. Kept as a fallback for volumes without their own policy.

## Known Gaps by Kind

### A2APolicy (0 gaps)


### Agent (2 gaps)

- `spec.quota.provider.budgets.costUSD` — Quota provider editor exposes per-window budgets, not the aggregate total
- `spec.quota.provider.windows.fiveHour.pacing` — Pacing applies to the weekly window only

### AgentSession (7 gaps)

- `spec.credentials[]` — Per-run credentials form controls arrive in a later turn
- `spec.credentials[].env` — Per-run credentials form controls arrive in a later turn
- `spec.credentials[].fileMode` — Per-run credentials form controls arrive in a later turn
- `spec.credentials[].mountPath` — Per-run credentials form controls arrive in a later turn
- `spec.credentials[].name` — Per-run credentials form controls arrive in a later turn
- `spec.credentials[].secretRef.key` — Per-run credentials form controls arrive in a later turn
- `spec.credentials[].secretRef.name` — Per-run credentials form controls arrive in a later turn

### AgentTemplate (2 gaps)

- `spec.quota.provider.budgets.costUSD` — Quota provider editor exposes per-window budgets, not the aggregate total
- `spec.quota.provider.windows.fiveHour.pacing` — Pacing applies to the weekly window only

### CronJob (24 gaps)

- `spec.jobTemplate.metadata.annotations{}` — CronJob form does not yet expose this field
- `spec.jobTemplate.metadata.labels{}` — CronJob form does not yet expose this field
- `spec.jobTemplate.spec.actionRequests[]` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.jobTemplate.spec.actionRequests[].by` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.jobTemplate.spec.actionRequests[].commit` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.jobTemplate.spec.actionRequests[].compact` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.jobTemplate.spec.actionRequests[].exclude[]` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.jobTemplate.spec.actionRequests[].files[]` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.jobTemplate.spec.actionRequests[].force` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.jobTemplate.spec.actionRequests[].hindsight` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.jobTemplate.spec.actionRequests[].hindsightQuery` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.jobTemplate.spec.actionRequests[].id` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.jobTemplate.spec.actionRequests[].model` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.jobTemplate.spec.actionRequests[].only[]` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.jobTemplate.spec.actionRequests[].prompt` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.jobTemplate.spec.actionRequests[].purgeLog` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.jobTemplate.spec.actionRequests[].type` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.jobTemplate.spec.credentials[]` — Per-run credentials form controls arrive in a later turn
- `spec.jobTemplate.spec.credentials[].env` — Per-run credentials form controls arrive in a later turn
- `spec.jobTemplate.spec.credentials[].fileMode` — Per-run credentials form controls arrive in a later turn
- `spec.jobTemplate.spec.credentials[].mountPath` — Per-run credentials form controls arrive in a later turn
- `spec.jobTemplate.spec.credentials[].name` — Per-run credentials form controls arrive in a later turn
- `spec.jobTemplate.spec.credentials[].secretRef.key` — Per-run credentials form controls arrive in a later turn
- `spec.jobTemplate.spec.credentials[].secretRef.name` — Per-run credentials form controls arrive in a later turn

### Job (22 gaps)

- `spec.actionRequests[]` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.actionRequests[].by` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.actionRequests[].commit` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.actionRequests[].compact` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.actionRequests[].exclude[]` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.actionRequests[].files[]` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.actionRequests[].force` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.actionRequests[].hindsight` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.actionRequests[].hindsightQuery` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.actionRequests[].id` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.actionRequests[].model` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.actionRequests[].only[]` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.actionRequests[].prompt` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.actionRequests[].purgeLog` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.actionRequests[].type` — Action requests are triggered via JobActionBar, not create/edit form
- `spec.credentials[]` — Per-run credentials form controls arrive in a later turn
- `spec.credentials[].env` — Per-run credentials form controls arrive in a later turn
- `spec.credentials[].fileMode` — Per-run credentials form controls arrive in a later turn
- `spec.credentials[].mountPath` — Per-run credentials form controls arrive in a later turn
- `spec.credentials[].name` — Per-run credentials form controls arrive in a later turn
- `spec.credentials[].secretRef.key` — Per-run credentials form controls arrive in a later turn
- `spec.credentials[].secretRef.name` — Per-run credentials form controls arrive in a later turn

### KubeadpConfig (0 gaps)


### Project (0 gaps)


### Team (0 gaps)

