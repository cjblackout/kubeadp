---
title: Labels and annotations
description: Reference of kubeadp.io labels, annotations, and finalizers and who sets each key.
---

# Labels and annotations

This page lists every `kubeadp.io/*` label, annotation, and finalizer used by the operator, server, and resources.

## User-set annotations

| Key | Resource | Purpose |
| --- | --- | --- |
| `kubeadp.io/stop` | `Job` | Set `"true"` to stop a running Job. |
| `kubeadp.io/retry` | `Job` | Set a new nonce value to trigger a retry action. |
| `kubeadp.io/retry-prompt` | `Job` | Optional follow-up prompt paired with `kubeadp.io/retry`. |
| `kubeadp.io/retry-compact` | `Job` | Optional compaction override paired with `kubeadp.io/retry`. |
| `kubeadp.io/retain-worker-job` | `Job` | Set `"true"` to keep the worker job on disk when deleting the Job. |
| `kubeadp.io/pending-job-cleanups` | `Agent` | Bounded JSON list of worker job IDs from deleted Jobs postponed while the Agent was unreachable. |
| `kubeadp.io/quota-override` | `Job` | Override a `Warn` quota hold (validated by `quota-override-right` and `quota-cronjob` admission policies). |
| `kubeadp.io/start-arguments` | `Job` | Set by `kubeadp-cli job start --idempotency-key`: SHA-256 hex digest of the canonical request body (without `name` and without this annotation, keys sorted). On HTTP `409`, the CLI reads the existing Job's YAML metadata and returns it only when this digest matches; a missing annotation counts as different. |
| `kubeadp.io/trigger` | `CronJob` | Set `"true"` to trigger a CronJob immediately. |
| `kubeadp.io/update-now` | `Agent` | Force a held pod-template update to roll out immediately. |

## Controller-managed labels

| Key | Resource | Purpose |
| --- | --- | --- |
| `kubeadp.io/agent` | Pods, Jobs, Sessions, Secrets, ConfigMaps | Identifies the owning or target Agent name. |
| `kubeadp.io/agent-template` | `Agent` | Names the referenced `AgentTemplate`. |
| `kubeadp.io/agent-session` | Pods, Secrets, RBAC | Identifies the owning `AgentSession`. |
| `kubeadp.io/job` | Pods, Secrets, RBAC | Identifies the owning `Job`. |
| `kubeadp.io/project` | `Job`, `ExternalSecret` | Identifies the target or owning `Project`. |
| `kubeadp.io/team` | `Agent`, `Team` resources | Identifies the `Team`. |
| `kubeadp.io/cronjob` | `Job` | Names the `CronJob` that created this Job. |
| `kubeadp.io/forked-from` | `Job` | Names the source Job for a fork. |
| `kubeadp.io/reviewed-from` | `Job` | Names the source Job for a review Job. |
| `kubeadp.io/managed` | Team/access resources | Marks controller-managed objects. |
| `kubeadp.io/access` | Roles, RoleBindings | Marks access-grant objects created from `spec.access`. |
| `kubeadp.io/tracker-task` | `Job` | External tracker task ID (tracker bridge). |
| `kubeadp.io/tracker-url` | `Job` | External tracker URL (tracker bridge). |
| `kubeadp.io/tracker-reported` | `Job` | Marks that terminal state was reported to the tracker. |
| `kubeadp.io/origin` | `Job` | Origin of a run started from another run. |
| `kubeadp.io/origin-session` | `Job` | Source `AgentSession` name for a Job started from a Session. |
| `kubeadp.io/role` | `Role`, `ClusterRole` | Set to `true` to show the role on the console Roles page and in the `spec.access` role picker. Does not grant any right. |
| `kubeadp.io/role-grant` | `Role`, `RoleBinding` | Marks helper RBAC objects created by **Available for Access**. |
| `kubeadp.io/a2a-lineage` | `Job`, `AgentSession` | Lineage tracking label for A2A-initiated runs. |

## Controller-managed annotations

| Key | Resource | Purpose |
| --- | --- | --- |
| `kubeadp.io/last-connection-active` | `Agent` | Heartbeat from active web terminal or CLI attach sessions; prevents standby suspend. |
| `kubeadp.io/applied-session` | `AgentSession` | Records the last session revision applied live to the daemon. |
| `kubeadp.io/adopted` | `Job` | Marks a Job adopted from an existing worker job. |
| `kubeadp.io/quota-audit` | `Job` | Records would-deny quota decisions in `Audit` mode. |
| `kubeadp.io/quota-warning` | `Job` | Records quota warning details in `Warn` mode. |
| `kubeadp.io/submit-attempts` | `Job` | Count of direct-submit retries to the worker. |
| `kubeadp.io/submit-next-retry` | `Job` | Next retry timestamp for direct submit. |
| `kubeadp.io/team-members` | `Team` | Serialized member tracking metadata. |
| `kubeadp.io/context-hash` | Pod template | Hash of mounted context resources (triggers rollout on change). |
| `kubeadp.io/deployment-spec-hash` | Deployment | Hash of desired Deployment spec. |
| `kubeadp.io/empty-projects-hash` | Pod template | Hash of empty-project repositories. |
| `kubeadp.io/instructions-hash` | Pod template | Hash of global instructions ConfigMap data. |
| `kubeadp.io/kubeadp-secret-hash` | Pod template | Hash of the Agent's `<agent>-kubeadp` token Secret. |
| `kubeadp.io/orchestrator-config-hash` | Pod template | Hash of session/orchestrator configuration. |
| `kubeadp.io/pod-template-hash` | Agent / Deployment | Hash of rendered Agent pod template. |
| `kubeadp.io/repo-sync-hash` | Pod template | Hash of `repo-sync.toml` ConfigMap. |
| `kubeadp.io/server-ca-hash` | Pod template | Hash of server TLS CA certificate Secret. |
| `kubeadp.io/worker-config-hash` | Pod template | Hash of `config.toml` worker configuration. |
| `kubeadp.io/credentials-boot-id` | Run credentials | Boot ID matching delivered run credentials. |
| `kubeadp.io/credentials-hash` | Run credentials | Hash of delivered run credentials. |
| `kubeadp.io/access-owner-kind` | Roles, RoleBindings | Owning resource kind for `spec.access`. |
| `kubeadp.io/access-owner-name` | Roles, RoleBindings | Owning resource name for `spec.access`. |
| `kubeadp.io/access-owner-namespace` | Roles, RoleBindings | Owning resource namespace for `spec.access`. |
| `kubeadp.io/access-owner-uid` | Roles, RoleBindings | Owning resource UID for `spec.access`. |
| `kubeadp.io/access-token-boot-id` | Access token | Boot ID bound to an issued run access token. |
| `kubeadp.io/access-token-expires-at` | Access token | Expiry timestamp of a run access token. |
| `kubeadp.io/access-token-issued-at` | Access token | Issuance timestamp of a run access token. |
| `kubeadp.io/agent-name` | Share Secret | Agent name for a session share link. |
| `kubeadp.io/session-name` | Share Secret | `AgentSession` name for a share link. |
| `kubeadp.io/session-namespace` | Share Secret | `AgentSession` namespace for a share link. |
| `kubeadp.io/share-token` | Share Secret | Cryptographic share-link lookup annotation. |
| `kubeadp.io/grant-for` | `Role`, `RoleBinding` | Names the target role for a **Available for Access** helper grant. |
| `kubeadp.io/tracker-action-limit-notified` | `Job` | Marks that the tracker bridge sent an action-limit notification. |

## Finalizers

| Finalizer | Resource | Purpose |
| --- | --- | --- |
| `kubeadp.io/worker-job` | `Job` | Kills (if running) and cleans the worker job on deletion unless `kubeadp.io/retain-worker-job: "true"`. |

`Team` also uses a finalizer to block deletion while member Agents still reference it.

## Related pages

- [Conditions and reasons](./conditions-and-reasons.md)
- [Metrics](./metrics.md)
- [Manage Agents](../operator-guide/agents.md)
