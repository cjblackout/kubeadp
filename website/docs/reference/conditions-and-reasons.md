---
title: Conditions and reasons
description: Reference of status condition types, reasons, meanings, and actions across kubeadp resources.
---

# Conditions and reasons

Every kubeadp controller reports state through standard Kubernetes `status.conditions` using CamelCase `reason` tokens. Check them with:

```bash
kubectl get <kind> <name> -o jsonpath='{range .status.conditions[*]}{.type}={.status} ({.reason}): {.message}{"\n"}{end}'
```

## Agent conditions

| Type | Common reasons | Meaning | What to do |
| --- | --- | --- | --- |
| `Ready` | `DeploymentReady`, `DeploymentNotReady`, `DeploymentCreationFailed`, `AgentSuspended` | Overall readiness of the Agent Deployment. | Inspect pod events or resume the Agent if suspended. |
| `WorkerReachable` | `WorkerReachable`, `WorkerUnreachable` | Single reachability source for the Agent daemon API. | Check pod readiness, logs, and NetworkPolicy on port `4096`. |
| `WorkerSyncStale` | `Synchronized`, `WorkerUnreachable` | Whether the worker info snapshot is current. | Wait for recovery or restore daemon connectivity. |
| `ServerHealthy` / `ServerReady` | `Ready`, `DeploymentNotReady` | Health of the Agent server listener. | Inspect container logs and readiness probe results. |
| `TemplateValid` | `Valid`, `TemplateNotFound`, `EngineMismatch`, `OtherTeam`, `OtherProject` | Whether the Agent may use its `AgentTemplate`. | Fix template existence, engine, team, or project scope. |
| `ConfigValid` | `Valid`, `InvalidConfig`, `InvalidWorkerConfig`, `SecretConflict` | Validation of `spec.config`, `configRef`, and `spec.worker`. | Fix invalid JSON, conflicting `config`/`configRef`, or out-of-range worker values. |
| `EngineValid` | `Valid`, `InvalidConfig` | Validity of the effective execution engine. | Use `opencode`, `antigravity`, or `claude-code`. |
| `EngineSetupRequired` | `Ready`, `SetupRequired`, `SetupBlocked` | Headless startup/terms state of the engine. | Set `spec.acceptTerms: true` or answer the blocking interactive screen. |
| `SandboxReady` | `Ready`, `NotReported` | Sandbox health reported by the daemon. | Fix the reported sandbox error; new Jobs stay `Queued` while `False`. |
| `MountsVisible` | `Visible`, `Invisible` | Whether extra mounts/env vars are visible inside sandboxed runs. | Move mounts out of `/tmp` or into visible roots. |
| `InstructionsLoaded` | `Loaded`, `NotConfigured`, `Missing` | Whether configured global instruction files exist. | Check the ConfigMap referenced by `spec.sessions.instructions`. |
| `CompactionPartlySupported` | `Valid` | One or more set compaction fields are ignored by the engine. | Remove unsupported fields or switch engine. |
| `QuotaOK` | `Ready`, `ProviderQuotaUnreadable` | Provider quota reachability and threshold status. | Check provider credentials, network access, and quota windows. |
| `HostsChangeBlocked` | `JobsRunning`, `HostsSessions` | Removal of `jobs` or `sessions` from `spec.hosts` is waiting. | Finish or delete remaining Jobs or AgentSessions. |
| `UpdatePending` | `JobsRunning`, `UpdateApplied` | A pod-template update is waiting for running Jobs. | Wait for completion or set `spec.updatePolicy.maxWait`. |
| `DeprecatedOrchestrator` | `Enabled` | Agent still uses deprecated `spec.orchestrator`. | Move settings to `spec.sessions`. |
| `StandbyConfigWarning` | `Enabled` | Warning about standby configuration. | Review `spec.standby.idleTimeout`. |
| `StorageBounded` | `Enabled`, `Disabled` | Whether persistence limits storage growth. | Enable persistence or monitor ephemeral disk usage. |
| `Suspended` | `AgentSuspended`, `Active` | Whether the Agent is scaled to zero replicas. | Set `spec.suspend: false` to resume. |
| `ReconcileError` | `StatusFallback` | Controller hit an unexpected error or status fallback. | Check controller logs for the reconcile error. |

## Job conditions

| Type | Common reasons | Meaning | What to do |
| --- | --- | --- | --- |
| `Ready` | `WorkerJobStarted`, `SubmitRetrying`, `SubmitRefused`, `SubmitFailed`, `RunningVerified`, `RunningActivityObserved`, `RunningLegacyWorker`, `LivenessUnverified`, `VerifyingAfterRestart`, `Completed`, `AlreadyTerminal` | Current lifecycle and submission state of the Job. | Check message and Agent reachability for submit or verification errors. |
| `Queued` | `Pending`, `AgentSuspended`, `AgentAvailable` | Job is waiting for a free slot, Agent readiness, or un-suspension. | Wait for capacity or resume the Agent. |
| `ActionQueued` | `Pending`, `NoQueuedActions` | An execution-starting action (such as `retry`) waits for admission. | Wait for admission; times out after `30m` if blocked permanently. |
| `Succeeded` | `Completed` | Job completed successfully. | Inspect outputs, diff, and transcript. |
| `Stopped` | `Timeout`, `Deleting` | Job was stopped manually or hit `spec.timeout`. | Review logs or retry with a longer timeout. |
| `JobStalled` | `JobStalled`, `StallRecovered` | Job made no progress past `stallPolicy.threshold`. | Check model/tool latency or tune `stallPolicy`. |
| `JobLost` | `WorkerUnreachable` | Worker no longer has a record of the Job. | Enable Agent persistence to survive pod restarts. |
| `QuotaDenied` | `ProviderQuotaUnreadable` | Job failed under `Strict` quota enforcement. | Wait for window reset or adjust quota settings. |
| `QuotaWarning` | `Pending` | Job was held or warned under `Warn`/`Audit` quota enforcement. | Wait for reset, adjust thresholds, or override if permitted. |
| `AgentAvailable` | `AgentAvailable`, `AgentSuspended` | Whether the target Agent can run the Job. | Ensure the Agent exists, hosts `jobs`, and is not suspended. |
| `AccessGranted` | `AccessPending`, `AccessRefused` | Whether `spec.access` role bindings and own rules exist. | Allow-list the role in `controller.access.grantableRoles` or grant `bind`/`escalate`. |
| `AccessToken` | `TokenRequestFailed`, `DeliveryFailed`, `Unsupported` | Whether the run's projected Kubernetes API token was issued and delivered. | Check `controller.access.apiAudiences` and daemon capabilities. |
| `ReconcileError` | `StatusFallback` | Controller reconcile or status update issue. | Inspect controller logs. |

## AgentSession, Project, Team, and A2APolicy conditions

| Resource | Type | Common reasons | Meaning |
| --- | --- | --- | --- |
| `AgentSession` | `Ready`, `Supervised`, `Applied`, `ShareReady`, `AccessGranted`, `AccessToken`, `ReconcileError` | `Session`, `SessionNotReady`, `SessionPaused`, `Paused`, `Expired`, `DaemonTooOld`, `AccessPending`, `AccessRefused` | Tracks supervisor status, live session apply (`sessions.apply`), share-link validity, and `spec.access`. |
| `Project` | `Valid` | `Valid`, `InvalidProjects`, `InvalidContexts` | Validates Project repositories, contexts, and attached configuration. |
| `Team` | `Ready`, `MembersReady`, `A2AReady` | `AllMembersReady`, `MembersExist`, `MeshReady` | Tracks Team membership readiness and A2A status. |
| `A2APolicy` | `Ready` | `Valid`, `InvalidRule` | Confirms every rule selector, action, and CEL expression is enforceable. |

## Related pages

- [Troubleshooting](../operator-guide/troubleshooting.md)
- [Labels and annotations](./labels-and-annotations.md)
- [Metrics](./metrics.md)
