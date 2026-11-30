# Job Timeout

Jobs support an optional `timeout` field that limits execution duration. When the timeout is exceeded, the controller automatically stops the Job.

## Usage

```yaml
apiVersion: kubeopencode.io/v1alpha1
kind: Job
metadata:
  name: fix-bug
spec:
  agentRef:
    name: my-agent
  description: "Fix the null pointer exception in auth module"
  timeout: 30m
```

The `timeout` field accepts Go duration strings: `"30m"`, `"1h"`, `"2h30m"`, etc.

## Behavior

- **Clock starts when execution starts**: The timeout is measured from `status.worker.startedAt` (falling back to submit Pod start, then `status.startTime`), excluding queue time and cold-start provisioning. Retrying a Job resets the clock.
- **When timeout is exceeded**: The controller deletes the Pod (SIGTERM), and the Job transitions to `Completed` with condition `Stopped`, reason `Timeout`.
- **Attached Jobs**: Jobs attached via `spec.attach` honor `spec.timeout` in the same way.
- **No timeout by default**: If `timeout` is not set, the Job runs indefinitely (backward compatible).

## Checking timeout status

```bash
kubectl describe job fix-bug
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
apiVersion: kubeopencode.io/v1alpha1
kind: CronJob
metadata:
  name: daily-review
spec:
  schedule: "0 9 * * *"
  jobTemplate:
    spec:
      agentRef:
        name: code-reviewer
      description: "Review yesterday's PRs"
      timeout: 1h
```
