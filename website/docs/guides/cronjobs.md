---
slug: /features/cronjob
sidebar_position: 7
title: CronJobs
description: Schedule recurring Jobs on a cron schedule with concurrency policy, retention limits, and manual triggers
---

# CronJob (Scheduled Execution)

CronJob provides scheduled/recurring job execution — analogous to Kubernetes CronJob creating Jobs, CronJob creates Jobs on a cron schedule.

## Basic Usage

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: CronJob
metadata:
  name: daily-vuln-scan
spec:
  schedule: "0 9 * * 1-5"           # Every weekday at 09:00
  timeZone: "Asia/Shanghai"          # IANA timezone (default: UTC)
  concurrencyPolicy: Forbid          # Skip if previous is still running
  maxRetainedJobs: 10               # Max child Jobs (blocks creation when reached)
  jobTemplate:
    spec:
      agentRef:
        name: security-agent
      description: |
        Scan all Go dependencies for CVEs.
        If critical/high found, create a PR with the fix.
```

## Concurrency Policy

Controls behavior when a new Job is due while a previous Job is still running — both for the scheduled path and for a [manual trigger](#manual-trigger):

| Policy | Behavior |
|--------|----------|
| **Forbid** (default) | Skip the new Job creation |
| **Allow** | Create new Job regardless |
| **Replace** | Stop the running Job, create new |

## maxRetainedJobs

Safety valve that counts ALL child Jobs (active + finished). When the limit is reached, the controller **blocks new Job creation** (does NOT delete old Jobs). Deletion is handled by the global `KubeadpConfig.cleanup` mechanism.

This clean separation ensures:
- CronJob is responsible for **creating** Jobs (with a cap)
- Global cleanup is responsible for **deleting** Jobs

## Manual Trigger

Trigger a CronJob to create a Job immediately:

```bash
# Via annotation (kubectl)
kubectl annotate cronjob daily-vuln-scan kubeadp.io/trigger=true

# Via API (UI uses this)
POST /api/v1/namespaces/{ns}/cronjobs/{name}/trigger
```

A manual trigger goes through the same gates as the scheduled path (`suspend`,
`maxRetainedJobs`, and the concurrency policy above):

- **200** — a Job will be created (or, with Replace, the running Jobs are
  stopped first and then a new Job is created).
- **409 Conflict** — the trigger is skipped because the CronJob is suspended,
  the retained limit is reached, or the policy is Forbid with an active Job.
  The skip is still recorded as a `Ready` condition on the CronJob
  (`Suspended`, `MaxRetainedJobsReached` or `ActiveJobExists`).

A trigger annotation set while the CronJob is suspended is consumed (dropped),
so it cannot fire later after a resume.

## Suspend/Resume

```bash
# Suspend (stop creating new Jobs, existing ones continue)
kubectl patch cronjob daily-vuln-scan --type merge -p '{"spec":{"suspend":true}}'

# Resume
kubectl patch cronjob daily-vuln-scan --type merge -p '{"spec":{"suspend":false}}'
```

## Generated Job Naming

Jobs created by CronJob follow the pattern: `{cronjob-name}-{unix-timestamp}`

Each generated Job includes:
- Label: `kubeadp.io/cronjob={cronjob-name}`
- OwnerReference pointing to the CronJob (for garbage collection)

## Spec Reference

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `schedule` | string | (required) | Cron expression (5-field: min hour dom month dow) |
| `timeZone` | string | UTC | IANA timezone |
| `concurrencyPolicy` | string | Forbid | Allow, Forbid, or Replace |
| `suspend` | bool | false | Pause scheduling |
| `startingDeadlineSeconds` | int64 | nil | Grace period for missed schedules |
| `maxRetainedJobs` | int32 | 10 | Max child Jobs before blocking creation |
| `jobTemplate` | object | (required) | Template for created Jobs (metadata + spec) |

## Status Fields

The CronJob status provides information about scheduled execution:

```bash
kubectl get cronjob daily-vuln-scan -o yaml
```

```yaml
status:
  active: 1
  activeRefs:
    - name: daily-vuln-scan-1715904000
      namespace: default
      uid: abc123-def456
  lastScheduleTime: "2026-05-17T09:00:00Z"
  lastSuccessfulTime: "2026-05-17T09:12:34Z"
  nextScheduleTime: "2026-05-18T09:00:00Z"
  totalExecutions: 42
  conditions:
    - type: Ready
      status: "True"
      reason: CronJobReady
      lastTransitionTime: "2026-01-01T00:00:00Z"
```

### Status Field Reference

| Field | Type | Description |
|-------|------|-------------|
| `active` | int32 | Number of currently active (Pending/Queued/Running) child Jobs |
| `activeRefs` | []ObjectReference | References to currently active child Jobs (name, namespace, uid) |
| `lastScheduleTime` | *metav1.Time | Last time a Job was successfully scheduled |
| `lastSuccessfulTime` | *metav1.Time | Last time a scheduled Job completed successfully |
| `nextScheduleTime` | *metav1.Time | Next calculated schedule time |
| `totalExecutions` | int64 | Total number of Jobs created by this CronJob since creation |
| `conditions` | []Condition | Standard Kubernetes conditions (type `Ready`) |
