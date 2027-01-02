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

| Type | Reasons | Meaning | What to do |
| --- | --- | --- | --- |
| `Ready` | `Ready`, `InitFailed`, `Suspended`, `DeploymentNotFound`, `DeploymentNotReady`, `WorkerNotReady` | Overall readiness of the Agent; follows `status.ready`, overridden by `InitFailed` with the termination message while an init container is currently failing. The message of `DeploymentNotReady` names what keeps the pod from starting: an image that cannot be pulled, a missing Secret or ConfigMap that an environment variable refers to, a crash loop, or no node with room. A missing Secret or ConfigMap of a volume is only in the events of the pod. | Fix the cause named in the message, resume the Agent, or inspect the deployment and worker. |
| `WorkerReachable` | `WorkerReachable`, `WorkerUnreachable` | Single reachability source for the Agent daemon API. | Check pod readiness, logs, and NetworkPolicy on port `4096`. |
| `WorkerSyncStale` | `WorkerSyncFresh`, `WorkerSyncStale` | Whether the worker info snapshot is current. | Wait for recovery or restore daemon connectivity. |
| `ServerHealthy` / `ServerReady` | `Ready`, `DeploymentNotReady` | Health of the Agent server listener. | Inspect container logs and readiness probe results. |
| `TeamValid` | `Valid`, `NoTeam`, `NoAgents`, `TeamListError` | Whether the Agent references a valid `Team`. | Set `spec.teamRef.name` to an existing `Team` in the namespace. |
| `TemplateValid` | `Valid`, `TemplateNotFound`, `EngineMismatch`, `OtherTeam`, `OtherProject` | Whether the Agent may use its `AgentTemplate`. | Fix template existence, engine, team, or project scope. |
| `ConfigValid` | `Valid`, `InvalidConfig`, `InvalidWorkerConfig`, `SecretConflict` | Validation of `spec.config`, `configRef`, and `spec.worker`. | Fix invalid JSON, conflicting `config`/`configRef`, or out-of-range worker values. |
| `EngineValid` | `EngineChanged` (removed when valid) | Effective engine differs from the engine the Agent started with. | Restore the original `spec.engine` or create a new Agent for the new engine. |
| `EngineSetupRequired` | `Ready`, `SetupRequired`, `SetupBlocked` | Headless startup/terms state of the engine. | Set `spec.acceptTerms: true` or answer the blocking interactive screen. |
| `SandboxReady` | `ProbePassed`, `ProbeFailed`, `NotReported` | Sandbox health reported by the daemon. | Fix the reported sandbox error; new Jobs stay `Queued` while `False`. |
| `MountsVisible` | `Visible`, `Invisible` | Whether extra mounts/env vars are visible inside sandboxed runs. | Move mounts out of `/tmp` or into visible roots. |
| `InstructionsLoaded` | `Loaded`, `ExceedLimit`, `NotConfigured`, `Missing` | Whether configured global instruction files exist, and whether their size exceeds the engine's per-file rule limit (`status.worker.instructions.limitBytes`; stays `True` when nothing is lost). | Check the ConfigMap referenced by `spec.sessions.instructions`, or shorten the file if `ExceedLimit` is reported. |
| `CompactionPartlySupported` | `CompactionPartlySupported` (removed when fully supported) | One or more set compaction fields are ignored by the engine. | Remove unsupported fields or switch engine. |
| `QuotaOK` | `ProviderQuotaOK`, `ProviderQuotaExceeded`, `ProviderQuotaUnreadable`, `NoProviderQuota` | Provider quota reachability and threshold status. | Check provider credentials, network access, and quota windows. |
| `HostsChangeBlocked` | `JobsRunning`, `HostsSessions` | Removal of `jobs` or `sessions` from `spec.hosts` is waiting. | Finish or delete remaining Jobs or AgentSessions. |
| `UpdatePending` | `JobsRunning`, `UpdateApplied` | A pod-template update is waiting for running Jobs. | Wait for completion or set `spec.updatePolicy.maxWait`. |
| `DeprecatedOrchestrator` | `DeprecatedField` | Agent still uses deprecated `spec.orchestrator`. | Move settings to `spec.sessions`. |
| `StandbyConfigWarning` | `Enabled` | Warning about standby configuration. | Review `spec.standby.idleTimeout`. |
| `StorageBounded` | `Bounded`, `StorageExceeded` | Whether measured volume usage fits within the actual claim size (`.status.capacity`, else `.spec.resources.requests`). | Clean up finished Jobs, lower `gcMaxAgeDays`, or expand the claim. |
| `StorageExpansion` | `Resizing`, `FileSystemResizePending`, `ExpansionNotAllowed`, `ExpansionFailed`, `ShrinkNotSupported`, `StorageClassNotFound`, `ClaimNotBound` | Progress or blocker for a requested PVC size change (removed when `.status.capacity` reaches the wanted size and no resize is pending). | Wait for resize, allow the pod restart, fix the quota/RBAC/policy refusal, or move to a new claim manually when expansion is not supported. |
| `RepositoriesReady` | `RepositoryUnavailable` (removed when every repository is checked out) | A repository of the Agent has no checkout yet (for example a wrong credential). Ready stays `True`: the Agent runs, and only that Project is refused until its repository can be cloned. The message is `<project>/<repository>: <reason>`. The sidecar keeps retrying, so fixing the credential lets the Project become usable without a restart of the Agent. | Fix the credential or URL in the Project's `Secret`/`git` settings, or wait for the sidecar to clone the repository. |
| `MemoryReady` | `Ready`, `SavesFailing` | Whether Hindsight memory saves are healthy (fails after >10m of save errors). | Check the Hindsight server URL, credentials, and Agent logs. |
| `Suspended` | `AgentSuspended`, `Active` | Whether the Agent is scaled to zero replicas. | Set `spec.suspend: false` to resume. |
| `ReconcileError` | `ReconcileError`, `ReconcilePanic`, `StatusFallback` | Controller hit an unexpected error or status fallback. | Check controller logs for the reconcile error. |

## Job conditions

| Type | Reasons | Meaning | What to do |
| --- | --- | --- | --- |
| `Ready` | `WorkerJobStarted`, `JobResumed`, `AgentPreparing`, `SubmitRetrying`, `SubmitRefused`, `SubmitFailed`, `JobPaused`, `JobInterrupted`, `Completed`, `AlreadyTerminal`, `WorkerUnreachable`, `Lost`, `JobStalled` | Current lifecycle and submission state of the Job. `JobResumed` marks a Job that followed its worker job after a restart of the Agent (the first `startTime`, the timeout and the stall state are kept). `AgentPreparing` marks a Job whose start request reached the Agent and the Agent is still preparing it (for example a slow memory recall): the operator re-checks it quickly and the Job stays `Pending` until the start answers. `JobPaused` marks a paused Job: its slot is freed and it waits for a resume, with held messages intact. `JobInterrupted` marks a Job whose running turn was interrupted: it stays `Running`, keeps its slot, and waits for a message or a retry. When the Job reaches a terminal state, `Ready` follows the end of the Job (`True/Completed` for `done`, or `False` with the terminal outcome reason). | Check message and Agent reachability for submit or verification errors. |
| `Queued` | `Pending`, `AgentAtCapacity`, `QuotaExceeded`, `AgentSuspended`, `AgentServerNotReady`, `AgentSandboxNotReady`, `UpdatePending`, `CapacityAvailable`, `NoLimits` | Job is waiting for a free slot, quota, sandbox readiness, update, or un-suspension. | Wait for capacity/readiness or resume the Agent. |
| `ActionQueued` | `WaitingForCapacity`, `WaitingForQuota`, `WaitingForAgent`, `WaitingForWorker`, `NoQueuedActions` | An execution-starting action (such as `retry`) waits for admission. | Wait for admission; times out after `30m` if blocked permanently. |
| `Succeeded` | `Completed`, `Failed`, `Incomplete`, `QuotaExhausted`, `Killed`, `SelfTerminated` | Terminal outcome of the Job. | Inspect outputs, diff, and transcript. |
| `Stopped` | `UserStopped`, `Timeout`, `Deleting` | Job was stopped manually, deleted, or hit `spec.timeout`. | Review logs or retry with a longer timeout. |
| `JobStalled` | `JobStalled`, `StallRecovered` | Job made no progress past `stallPolicy.threshold`. | Check model/tool latency or tune `stallPolicy`. |
| `JobLost` | `Lost`, `WorkerUnreachable` | Worker no longer has a record of the Job. | Enable Agent persistence to survive pod restarts. |
| `QuotaDenied` | `ProviderQuotaDenied` | Job failed under `Strict` quota enforcement. | Wait for window reset or adjust quota settings. |
| `QuotaWarning` | `HeldForQuota`, `ProviderQuotaUnreadable`, `Pending` | Job was held or warned under `Warn`/`Audit` quota enforcement. | Wait for reset, adjust thresholds, or override if permitted. |
| `AgentAvailable` | `AgentAvailable`, `AgentNotFound`, `AgentSuspended`, `AgentError`, `AgentDoesNotHostJobs`, `ProjectNotAttached`, `RepositoryRequired` | Whether the target Agent can accept the Job. | Ensure the Agent exists, hosts `jobs`, attaches the Project, and is not suspended. |
| `AccessGranted` | `AccessPending`, `AccessRefused` | Whether `spec.access` role bindings and own rules exist. | Allow-list the role in `controller.access.grantableRoles` or grant `bind`/`escalate`. |
| `AccessToken` | `Issued`, `ServerTokenPending`, `AccessRefused`, `Revoked`, `TokenRequestFailed`, `DeliveryFailed`, `Unsupported` | Delivery of the run's own-account tokens: the server token (every run) and the projected Kubernetes API token (only while `spec.access` is granted). `AccessRefused` carries the refusal reason; `Revoked` stays until the access is granted again. | Check `controller.access.apiAudiences`, the access bindings, and daemon capabilities. |
| `Credentials` | `Delivered`, `Revoked`, `SecretNotFound`, `SecretKeyMissing`, `InvalidCredential`, `DeliveryFailed`, `MountPathUnsupported`, `PayloadTooLarge`, `SettingsInvalid`, `Unsupported` | Delivery state of per-run `spec.credentials`. | Verify the referenced Secret, key, and mount path exist and are permitted. |
| `ReconcileError` | `ReconcileError`, `ReconcilePanic`, `StatusFallback` | Controller reconcile or status update issue. | Inspect controller logs. |

## CronJob, AgentSession, Project, Team, and A2APolicy conditions

| Resource | Type | Reasons | Meaning |
| --- | --- | --- | --- |
| `CronJob` | `Ready` | `Scheduled`, `Suspended`, `RunSkipped`, `MissedDeadline`, `InvalidSchedule` | Tracks cron schedule validity, suspension, skipped runs, and missed deadlines. |
| `AgentSession` | `Ready`, `Supervised`, `Applied`, `RepositoryInSync`, `Credentials`, `ShareReady`, `AccessGranted`, `AccessToken`, `Memory`, `QuotaDenied`, `ReconcileError` | `Supervised`: `Synchronized`, `WorkerUnreachable`, `AgentStarting`, `ClientBuildFailed`, `NotReported`, `DeleteWaitingForAgent`; `Applied`: `Applied`, `AppliedPendingRestart`, `RequiresPodRoll`, `ApplyFailed`, `InvalidConfig`; `RepositoryInSync`: `InSync`, `MovedAside`, `RefChangeBlocked`; `Credentials`: same as Job; `Memory`: `Configured`, `NotEnabled`, `NothingSavedYet`, `AddressMissing`, `SavesFailing`; `QuotaDenied`: `ProviderQuotaDenied` | Tracks supervisor status (including suspend/resume failures), live apply, credentials, share link, quota, and `spec.access`. `DeleteWaitingForAgent` marks a session whose deletion waits for the agent to confirm the removal of its session state; the session is removed when the agent is back, or at once when the agent is deleted or gone. `RepositoryInSync` reports whether the repository of a session with `spec.repo` is in step with the spec: `MovedAside` names the kept folder of the previous clone after a changed `spec.repo.url` (the old folder is never deleted), and `RefChangeBlocked` (`False`) keeps a changed `spec.repo.ref` unapplied while it would lose work (uncommitted changes, untracked files, or commits no remote branch has, also on the local branch the switch would reset) and names the reason and the way out. The condition is set once from the note of the clone init container; it does not change while the note does not. |
| `Project` | `Valid` | `Valid`, `InvalidProjects`, `InvalidContexts` | Validates Project repositories, contexts, and attached configuration. |
| `Team` | `Ready`, `MembersReady`, `A2AReady` | `Valid`, `NoAgents`, `AllMembersReady`, `MembersExist`, `Enabled`, `Disabled` | Tracks Team membership readiness and A2A enabled/disabled state. |
| `A2APolicy` | `Ready` | `Ready`, `InvalidRule` | Confirms every rule selector, action, and CEL expression is enforceable. |

## Related pages

- [Troubleshooting](../operator-guide/troubleshooting.md)
- [Labels and annotations](./labels-and-annotations.md)
- [Metrics](./metrics.md)
