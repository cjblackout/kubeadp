# Job Timeout

Jobs support an optional `timeout` field that limits execution duration. When the timeout is exceeded, the controller automatically stops the Job.

## Usage

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: fix-bug
spec:
  agentRef:
    name: my-agent
  project: web-app
  model: opencode/big-pickle
  description: "Fix the null pointer exception in auth module"
  timeout: 30m
```

The `timeout` field accepts Go duration strings: `"30m"`, `"1h"`, `"2h30m"`, etc.

## Behavior

- **Clock starts at Running phase**: The timeout is measured from `status.startTime`, not creation time. Queue time (Pending/Queued phases) is excluded; the Agent cold start is included, so leave room for it. A retry starts the clock again.
- **When timeout is exceeded**: The controller stops the worker job, and the Job transitions to `Completed` with condition `Stopped`, reason `Timeout`. The worker enforces the same timeout one minute later as a backstop for when the controller is down.
- **No timeout by default**: If `timeout` is not set, the Job runs indefinitely (backward compatible).

## Checking timeout status

```bash
kubectl describe job.kubeadp.io fix-bug
```

A timed-out Job shows:

```
Status:
  Phase: Completed
  Conditions:
    Type:    Stopped
    Status:  True
    Reason:  Timeout
    Message: Job timed out after 30m0s
```

## CronJob

The `timeout` field works naturally with CronJob since `JobSpec` is embedded in the job template:

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: CronJob
metadata:
  name: daily-review
spec:
  schedule: "0 9 * * *"
  jobTemplate:
    spec:
      agentRef:
        name: code-reviewer
      project: web-app
      model: opencode/big-pickle
      description: "Review yesterday's PRs"
      timeout: 1h
```
