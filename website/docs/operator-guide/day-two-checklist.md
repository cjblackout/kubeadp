---
title: Day-two checklist
description: "Verify security, persistence, monitoring, and capacity before production and during weekly reviews."
---

# Day-two checklist

Use this checklist before opening a kubeadp installation to users and during weekly operations reviews. Skipping these checks commonly leads to lost job history on pod restarts, stuck queues from unmonitored quotas, or overly broad RBAC rights.

## Before going to production

Work through each item once per installation and re-verify after major upgrades.

- [ ] **Authentication enabled:** confirm `server.auth.enabled` is `true` and OIDC `requiredGroups` or `requiredClaims` limit who can sign in.
- [ ] **TLS configured:** enable `server.tls.secretName` for in-cluster HTTPS and terminate HTTPS on your Ingress or Gateway.
- [ ] **Least-privilege RBAC:** keep `controller.access.grantAny: false` and list only approved roles in `controller.access.grantableRoles`.
- [ ] **Proxy trust set:** configure `server.trustedProxyCIDRs` if running behind a reverse proxy or gateway so client IPs are accurate.
- [ ] **Persistence and retention:** enable `spec.persistence.sessions` and `workspace` with `deletionPolicy: Retain` on production Agents.
- [ ] **Job cleanup configured:** set `ttlSecondsAfterFinished` and/or `maxRetainedJobs` in `KubeadpConfig/cluster` so finished Jobs do not accumulate indefinitely.
- [ ] **Messaging policies in place:** create explicit `A2APolicy` rules (remember messaging is default-deny) and decide whether to enable `spec.a2a.audit.enabled`.
- [ ] **Network policies applied:** restrict Agent ingress to port `4096` from the controller/server and restrict egress to Git hosts, model APIs, and DNS.
- [ ] **Monitoring connected:** scrape `/metrics` from controller, server, and Agents, and configure alerts (see [Monitoring](./monitoring.md)).
- [ ] **Backups scheduled:** verify custom resource exports, secret backups, and PVC snapshots run on schedule (see [Backup and restore](./backup-and-restore.md)).
- [ ] **Upgrade process tested:** confirm your installer applies CRDs from the OCI chart before running `helm upgrade`.

## Weekly operations check

Spend ten minutes each week checking these items to catch drift and capacity pressure early.

The table below answers what to check weekly and what healthy output looks like.

| Check | Command or source | Healthy state |
| --- | --- | --- |
| Control plane pods | `kubectl get pods -n kubeadp-system` | Controller and server show `1/1 Running` with low restart counts. |
| Agent conditions | `kubectl get agents -A` | All active Agents report `Ready=True` and `WorkerReachable=True`. |
| Sandbox and mount warnings | Check `SandboxReady` and `MountsVisible` on Agents | No `False` conditions or unexpected invisible mounts. |
| Queue and capacity | `kubeadp_agent_queue_length` and `kubeadp_agent_capacity` | Queues drain steadily; no Agent sits permanently at zero capacity. |
| Provider quota headroom | `kubeadp_quota_remaining_percent` and `QuotaOK` | No unexpected `QuotaDenied` or long `HeldForQuota` backlogs. |
| Stalled or lost Jobs | `kubectl get jobs.kubeadp.io -A` | No repeated `JobStalled` or `lost` Jobs pointing to timeouts or restarts. |
| Disk usage on PVCs | Volume usage metrics or Agent disk status | Workspace and session volumes stay below 80% used. |
| Auth and audit logs | Server logs and `kubeadp_a2a_denied_total` | No spikes in `401`/`403` errors or unexpected policy denials. |

## Related pages

- [Backup and restore](./backup-and-restore.md)
- [Monitoring](./monitoring.md)
- [Troubleshooting](./troubleshooting.md)
- [Upgrade kubeadp](./upgrade.md)
