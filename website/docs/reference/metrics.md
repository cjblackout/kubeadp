---
title: Metrics
description: Complete reference of Prometheus metrics and labels exported by the controller, server, and Agent daemons.
---

# Metrics

kubeadp exports Prometheus-format metrics on `/metrics` from the controller, the server (A2A audit metrics), and every Agent daemon.

## Controller metrics

| Metric | Type | Labels | Description |
| --- | --- | --- | --- |
| `kubeadp_jobs_total` | Gauge | `namespace`, `phase` | Number of Jobs by namespace and phase. |
| `kubeadp_job_duration_seconds` | Histogram | `namespace`, `agent` | Duration of Job execution in seconds (exponential buckets starting at `10s`, factor `2`, count `10`). |
| `kubeadp_agent_capacity` | Gauge | `agent`, `namespace` | Remaining concurrent Job capacity per Agent (`maxConcurrentJobs - running`). |
| `kubeadp_agent_queue_length` | Gauge | `agent`, `namespace` | Number of queued Jobs per Agent. |
| `kubeadp_quota_remaining_percent` | Gauge | `agent`, `engine`, `window`, `group` | Remaining provider quota percentage from the latest evaluated snapshot. |
| `kubeadp_quota_can_use_percent` | Gauge | `agent`, `kind` | Combined can-use percentage per Agent and workload kind. |
| `kubeadp_quota_decisions_total` | Counter | `mode`, `result` | Provider quota gate decisions by enforcement mode and result. |
| `kubeadp_job_state_decisions_total` | Counter | `decision` | Job state machine decisions by decision kind. |

## A2A audit metrics (server)

| Metric | Type | Labels | Description |
| --- | --- | --- | --- |
| `kubeadp_a2a_messages_total` | Counter | `from_team`, `to_team`, `result`, `reason` | A2A mesh messages observed by the audit sink. |
| `kubeadp_a2a_denied_total` | Counter | `reason`, `namespace` | A2A policy enforcement denials observed by the audit sink. |
| `kubeadp_a2a_bundle_age_seconds` | Gauge | — | Seconds since the operator last accepted an A2A policy bundle revision (`0` if none yet). |

To bound label cardinality, A2A metrics normalize values onto fixed vocabularies:

- `result`: `delivered` (includes `queued` and `injected`), `expired`, `dropped`, `rejected`, `denied`, `other`.
- `reason`: `none`, `unauthenticated`, `unknown_principal`, `policy_denied`, `rate_limited`, `budget_exhausted`, `hop_limit`, `token_revoked`, `other`.
- `from_team` / `to_team`: Team name, or `unknown` when empty.

## Agent daemon metrics

| Metric | Type | Labels | Description |
| --- | --- | --- | --- |
| `agent_process_uptime_seconds` | Gauge | — | Agent daemon process uptime in seconds. |
| `agent_state` | Gauge | `status` | Workload count by status (Jobs or AgentSessions). |
| `agent_requests_total` | Counter | `class` (`2xx`, `3xx`, `4xx`, `5xx`) | HTTP responses by status class. |

## Related pages

- [Monitoring](../operator-guide/monitoring.md)
- [Capacity and quota](../operator-guide/capacity-and-quota.md)
- [Messaging policies](../operator-guide/messaging-policies.md)
