---
title: Troubleshooting
description: "Diagnose and fix common Agent, Job, template, quota, sandbox, and login problems."
sidebar_position: 16
---

# Troubleshooting

Most problems in kubeadp appear first as a `False` or `True` condition on the affected `Agent`, `Job`, `AgentSession`, `Project`, or `Team`. Start by reading conditions rather than guessing from pod status alone, because the controller preserves the exact failure reason and message there.

```bash
kubectl get agent <name> -o jsonpath='{range .status.conditions[*]}{.type}={.status} ({.reason}): {.message}{"\n"}{end}'
kubectl get jobs.kubeadp.io <name> -o jsonpath='{range .status.conditions[*]}{.type}={.status} ({.reason}): {.message}{"\n"}{end}'
```

When the command prints `Ready=True`, check the controller and server logs below to look for admission warnings or API errors.

## Symptom, check, and fix

| Symptom | Check | Fix |
| --- | --- | --- |
| Agent shows `WorkerReachable=False` | `kubectl get pods -l kubeadp.io/agent=<name>` and `kubectl logs <pod>` | Fix image pull, startup error, crash loop, or NetworkPolicy blocking port `4096`. |
| Agent shows `TemplateValid=False` | Condition reason (`TemplateNotFound`, `EngineMismatch`, `OtherTeam`, `OtherProject`) | Ensure the template exists in the same namespace and matches the Agent's engine, team, and project scope. |
| Agent shows `EngineSetupRequired=True` | Reason `SetupRequired` or `SetupBlocked`, plus session status lines | Set `spec.acceptTerms: true` on Antigravity sessions, or answer the blocking interactive screen in the terminal. |
| Agent shows `SandboxReady=False` | Reason `ProbeFailed` (or `NotReported`) and Agent pod logs | Fix the runtime or sandbox error reported by the daemon (for example missing user namespaces or blocked syscalls); new Jobs stay `Queued` until `SandboxReady` returns to `True`. |
| Agent shows `MountsVisible=False` | Condition message listing invisible mounts or env vars | Move mounts under visible roots (never `/tmp`), or use `spec.credentials` and allow-listed env vars. |
| Agent shows `InstructionsLoaded=False` (`Missing`) | `status.worker.instructions` and the referenced ConfigMap | Verify the ConfigMap exists with key `global.md` (or `session-<name>.md` for a session). |
| Agent shows `HostsChangeBlocked=True` | `kubectl get jobs.kubeadp.io,agentsessions` for that Agent | Finish or delete remaining Jobs or AgentSessions before removing `jobs` or `sessions` from `spec.hosts`. |
| Agent shows `UpdatePending=True` | Running Jobs on the Agent and `spec.updatePolicy.maxWait` | Wait for active Jobs to finish, lower `maxWait`, or annotate `kubeadp.io/update-now=true`. |
| Job fails with `ProjectNotAttached` | `Agent.spec.projects` vs `Job.spec.project` | Attach the Project to the Agent or target an Agent that already attaches it. |
| Job fails with `RepositoryRequired` | `Project.spec.repos` count | Set `Job.spec.repository` when the Project defines more than one repository. |
| Job stuck `Pending` with `HeldForQuota` | `Agent.status.conditions` (`QuotaOK`) and `spec.quota.provider` | Wait for the provider window to reset, lower thresholds, or switch enforcement to `Audit` or `Off`. |
| Job fails with `QuotaDenied` (`ProviderQuotaDenied`) | `QuotaOK` condition and admission message | Quota enforcement is `Strict`; wait for reset or raise account capacity. |
| Job fails with worker status `lost` | Agent pod restart count and `spec.persistence` | Enable `spec.persistence.sessions` and `workspace` so job records survive restarts. |
| Job fails with `JobStalled` | `Job.status.stall` | Check model or tool latency; raise `stallPolicy.threshold` or `maxRetries` on the Job, Agent, or `KubeadpConfig`. |
| Session shows **Signed out** (`EngineSignedOut=True`) | **Auth** tab of the Agent | Sign in there once. Claude Code Sessions return by themselves with their conversation; see [When credentials expire](./engines-and-models.md#when-credentials-expire). |
| Claude Code Session is `Running`, but its Remote Control is off and it is missing in the app of the engine | `status.remoteControl.state` of the Session and the **Auth** tab of the Agent | Sign in on the **Auth** tab if the Agent is signed out. If the Agent is signed in, restart the Session. |
| OIDC login returns `403` | `server.auth.oidc.requiredGroups` and `requiredClaims` | Confirm the user holds the required raw group or claim at the identity provider. |
| Dashboard API calls return `401` or `403` | Server logs and `kubectl auth can-i` | Check bearer token validity, `oidc:` prefix on RBAC bindings, and required subresource rules. |
| Config changes do not take effect | `spec.config` and `spec.configRef` | Ensure only one of `config` or `configRef` is set after template merge, and that the JSON is valid. |

## Collect diagnostics

Run these commands when opening a bug report or investigating an outage:

```bash
kubectl logs -n kubeadp-system -l app.kubernetes.io/component=controller --tail=200
kubectl logs -n kubeadp-system -l app.kubernetes.io/component=server --tail=200
kubectl describe agent <name>
```

You see recent reconciliation errors, HTTP status codes, and Kubernetes events in chronological order.

## Related pages

- [Conditions and reasons](../reference/conditions-and-reasons.md)
- [Monitoring](./monitoring.md)
- [Templates and defaults](./templates-and-defaults.md)
- [Capacity and quota](./capacity-and-quota.md)
