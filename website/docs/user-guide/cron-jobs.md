---
title: Cron Jobs
description: Schedule recurring Jobs with the New Cron Job form or kubectl, and control overlap and retention limits.
---

A Cron Job (`CronJob`) creates Jobs on a recurring 5-field cron schedule. Use it for routine checks such as nightly dependency audits, recurring test fixes, or weekly repository reports. Each generated Job is named `<cronjob-name>-<unix-timestamp>` with label `kubeadp.io/cronjob=<name>`; if you reach `maxRetainedJobs` without cleanup, new runs are skipped until older Jobs are removed.

## Create a Cron Job

Use the **New Cron Job** form in the console unless you manage schedules in Git.

**Console**

1. Select your namespace in the **header** namespace selector.
2. Open **Cron Jobs** in the sidebar and click the red + button.
3. Complete **Task**: **Prompt** (required), **Job Display Name** (optional title for generated Jobs), **Name** (optional Cron Job object name, derived if empty and immutable after creation), and **Plan Only**.
4. Complete **Schedule**: **Time Zone** (defaults to `UTC`; your browser's time zone appears next as `<zone> (this browser)`), **Frequency** (default `0 9 * * 1-5`; presets: **Every 30 min**, **Every hour**, **Every 6 hours**, **Daily, 9:00**, **Weekdays, 9:00**, **Mondays, 10:00**, **First of the month, 10:00**—or enter a 5-field cron expression), check the preview of the next five runs, and set **Suspended** if needed.
5. Complete **Agent and Project** (same fields as [New Job](jobs.md)).
6. Complete **Concurrency and History**: **Concurrency Policy** (default **Skip the new run** / `Forbid`), optional **Start Deadline** (minimum `1` second; default unlimited), **Retained Jobs** (minimum `1`; default `10`), and **Skip Rejected Runs**.
7. Expand any remaining **Optional Input** or **Optional Settings** sections (same layout as [New Job](jobs.md)) and click **Create** (or **Save Changes** when editing).

When creation succeeds, the console shows a toast (`Cron job "<name>" created`) and opens the Cron Job in **Cron Jobs**. Edits take effect with the next run.

**kubectl**

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: CronJob
metadata:
  name: nightly-deps
  namespace: demo
spec:
  schedule: "0 2 * * 1-5"
  timeZone: Europe/Berlin
  concurrencyPolicy: Forbid
  maxRetainedJobs: 10
  jobTemplate:
    spec:
      agentRef:
        name: backend
      project: web-app
      model: opencode/big-pickle
      description: Check for security updates in dependencies and summarize findings.
```

```bash
kubectl apply -f nightly-deps.yaml
```

You see `cronjob.kubeadp.io/nightly-deps created`.

## Run a Cron Job immediately

You can start a Job immediately without waiting for the next scheduled tick:

- **Console:** open **Cron Jobs**, select the Cron Job, and click the play button (**Run Now**; disabled when `maxRetainedJobs` is reached).
- **kubectl:** run:

```bash
kubectl annotate cronjob.kubeadp.io nightly-deps -n demo kubeadp.io/trigger=true --overwrite
```

A new Job named `nightly-deps-<timestamp>` appears in **Jobs**.

## Concurrency policies

Use `Forbid` (the default) unless overlapping runs are safe or you want a newer schedule to replace an older stuck run.

| Policy | Console label | Behavior when the previous Job is still running |
| --- | --- | --- |
| `Forbid` | **Skip the new run** | Keeps the running Job and skips the new run. |
| `Allow` | **Allow concurrent runs** | Starts the new Job alongside the running one. |
| `Replace` | **Replace the running job** | Stops the running Job and starts a new one. |

## Most-used settings

| Setting | Default | When to change it |
| --- | --- | --- |
| `spec.timeZone` | `UTC` | Your schedule must follow a local time zone (for example `Europe/Berlin`) including daylight saving changes. |
| `spec.concurrencyPolicy` | `Forbid` | Tasks are safe to overlap (`Allow`) or a newer run should supersede an older one (`Replace`). |
| `spec.suspend` | `false` | You want to pause future runs temporarily without deleting the Cron Job. |
| `spec.startingDeadlineSeconds` | No deadline | Late runs missed during downtime should be skipped rather than started late. |
| `spec.maxRetainedJobs` | `10` | You need to retain more or fewer historical Jobs before blocking new runs. |
| `spec.skipOnFailure` | `false` | Quota-refused runs should be skipped silently on the Cron Job instead of creating held/failed Jobs. |

For every field, see the [CronJob resource reference](../reference/resources/cronjob.md).

## Cleanup behavior

Deleting a Cron Job also deletes its Jobs. To keep them, suspend the Cron Job instead.

A Cron Job never deletes old Jobs when `maxRetainedJobs` is reached—it skips creating new ones until Jobs are deleted manually or by cluster-wide cleanup in `KubeadpConfig`. See [Storage and cleanup](../operator-guide/storage-and-cleanup.md).

## Related pages

- [Jobs](jobs.md) — configure the `jobTemplate.spec` fields.
- [Storage and cleanup](../operator-guide/storage-and-cleanup.md) — set automatic TTL or retention cleanup.
- [Capacity and quota](../operator-guide/capacity-and-quota.md) — understand quota admission checks on scheduled runs.
