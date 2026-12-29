---
title: Problems
description: Understand common Job, Session, Agent, and console statuses and what to do next.
---

This page translates common condition reasons, banners, and status messages into plain explanations and next steps. Check it whenever a Job waits longer than expected, fails at start, or shows a warning you do not recognize. For cluster-level faults, pod logs, and operator checks, see [Troubleshooting](../operator-guide/troubleshooting.md).

## Job stays Pending or Queued

This table explains the reasons a Job waits before starting and what you can do about each one.

| What you see | What it means | What to do |
| --- | --- | --- |
| `AgentAtCapacity` | The Agent is already running `maxConcurrentJobs` Jobs. | Wait for an active Job to finish, or ask an operator to raise capacity. |
| `QuotaExceeded` | The Agent's start-rate quota (`quota.maxJobStarts`) is used up. | Wait for the quota window to reset. |
| `HeldForQuota` | A provider-quota check in `Warn` mode held the Job. | Check usage on the **Agent** page. If you intend to run anyway, add annotation `kubeadp.io/quota-override="true"`. |
| `QuotaUnreadable` | Provider quota could not be read or the last reading is stale. | Wait for the next refresh, click refresh on the **Agent** page, or ask an operator to check engine authentication. |
| `AgentSuspended` | The Agent is scaled to zero. | Resume the Agent (or wait if standby auto-resumes it). |
| `AgentServerNotReady` | The Agent pod is starting or restarting. | Wait until the Agent becomes ready. |
| `AgentSandboxNotReady` | The sandbox environment inside the Agent pod failed its probe. | Contact an operator; see [Sandbox and pod security](../operator-guide/sandbox-and-pod-security.md). |
| `UpdatePending` | The Agent is holding a pod update until active Jobs finish. | Wait for current Jobs to end; queued Jobs start after the rollout. |

## Job fails immediately

This table covers errors reported when a Job is rejected before running.

| What you see | What it means | What to do |
| --- | --- | --- |
| `ProjectNotAttached` | The Job's `spec.project` is not listed in the Agent's `spec.projects`. | Pick a Project attached to the Agent or ask an operator to attach it. |
| `RepositoryRequired` | The Project has more than one repository and `spec.repository` is empty. | Set `spec.repository` on the Job. |
| `AgentDoesNotHostJobs` | The target Agent's Hosted Workloads do not include `jobs`. | Pick an Agent that hosts `jobs`. |
| `AgentNotFound` | The referenced Agent does not exist in the namespace. | Fix `spec.agentRef.name` or create the Agent. |
| `ProviderQuotaDenied` | Provider quota rejected the start under `Strict` mode. | Wait for the quota window to reset or choose another model/Agent. |
| `ContextError` | A context source (ConfigMap, URL, Git, or Secret) could not be resolved. | Check the URL, Secret reference, and ConfigMap name on the Job or Project. |
| `SubmitFailed` | The worker rejected the Job request. | Check the condition message on the **Overview** tab. |

## Running or finished Job issues

This table lists problems you see while a Job runs or after it ends.

| What you see | What it means | What to do |
| --- | --- | --- |
| `Completed` with `Stopped` / `Timeout` | The Job reached `spec.timeout` (or `maxRuntime`). | Review partial output in **Diff** and **Transcript**, or **Retry** with a larger timeout if needed. |
| `Lost` | The worker no longer has a record of the Job (for example, a restart without persistence). | Start a new Job. Ask an operator to enable persistence on the Agent if this repeats. |
| `JobStalled` | The worker reported the Job alive but idle past the stall threshold and all automatic retries were exhausted. | Inspect **Transcript** and **Logs**, then retry with a clearer prompt or break the work into smaller Jobs. |
| `QuotaExhausted` | The model provider returned a quota error during the run. | Wait for provider quota reset or switch to another model. |
| `ActionQueued` | A retry is waiting for capacity, quota, or a ready worker. | Wait; queued actions time out after 30 minutes only if the wait cannot progress (for example, a suspended Agent). |
| Actions menu disabled | The worker job is `lost` or not started yet. | If `lost`, start a new Job; otherwise wait until `status.jobId` appears. |

## Session, memory, and console issues

This table explains common warnings on Sessions, memory saves, and the web console.

| What you see | What it means | What to do |
| --- | --- | --- |
| `EngineSetupRequired` | An Antigravity session has `acceptTerms: false` or engine setup is incomplete. | Set `acceptTerms: true` or ask an operator to finish engine setup. |
| `MemoryReady` = `False` (`SavesFailing`) | Hindsight memory saves have been failing for more than 10 minutes. | Check the Agent memory status and ask an operator to verify the Hindsight API URL and key. |
| Forbidden (`403`) banner or missing **Logs** / **Create** | Your Kubernetes role does not permit that action. | Ask an operator to grant the required permission (see [Permissions](../operator-guide/permissions.md)). |
| Terminal opens read-only | You have `get` but not `update` on `agentsessions/terminal` (or opened a read-only share link). | Ask an operator for `update` permission if you need to type. |

## Related pages

- [Follow a job](follow-a-job.md) — read phases, worker statuses, tabs, and logs.
- [Conditions and reasons](../reference/conditions-and-reasons.md) — full reference of condition types and reasons.
- [Troubleshooting](../operator-guide/troubleshooting.md) — operator diagnostics and fixes.
