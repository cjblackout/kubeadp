# Troubleshooting Guide

This guide helps diagnose and resolve common issues with kubeadp.

## Controller Issues

### Controller Not Starting

Check controller logs:

```bash
kubectl logs -n kubeadp-system deployment/kubeadp-controller
```

Check events:

```bash
kubectl get events -n kubeadp-system --sort-by='.lastTimestamp'
```

Common causes:
- Missing RBAC permissions
- CRDs not installed
- Resource limits too low

### RBAC Errors

Verify controller permissions:

```bash
kubectl auth can-i create pods \
  --as=system:serviceaccount:kubeadp-system:kubeadp-controller \
  -n kubeadp-system
```

If denied, check the ClusterRole and ClusterRoleBinding are properly installed.

### Agent Fails with "cannot set blockOwnerDeletion"

If controller logs show:

```
configmaps "dev-agent-repo-sync" is forbidden: cannot set blockOwnerDeletion
if an ownerReference refers to a resource you can't set finalizers on
```

This means the controller ClusterRole is missing `agents/finalizers` permission. This is required for creating ConfigMaps, Deployments and Services with `blockOwnerDeletion` OwnerReferences pointing to Agent resources.

**Fix**: Ensure the controller ClusterRole includes an `update` rule on the `*/finalizers` subresources:

```yaml
- apiGroups:
  - kubeadp.io
  resources:
  - a2apolicies/finalizers
  - jobs/finalizers
  - cronjobs/finalizers
  - agents/finalizers    # Required for Agent Deployments
  - agenttemplates/finalizers
  - agentsessions/finalizers
  - teams/finalizers
  verbs:
  - update
```

> **Note**: This issue is more likely to surface on OpenShift clusters, which enforce `blockOwnerDeletion` RBAC checks more strictly than Kind or vanilla Kubernetes clusters.

### CRDs Not Found

Ensure CRDs are installed:

```bash
kubectl get crds | grep kubeadp
```

Expected output:

```
a2apolicies.kubeadp.io            <timestamp>
agents.kubeadp.io                 <timestamp>
agentsessions.kubeadp.io          <timestamp>
agenttemplates.kubeadp.io         <timestamp>
cronjobs.kubeadp.io               <timestamp>
jobs.kubeadp.io                   <timestamp>
kubeadpconfigs.kubeadp.io         <timestamp>
projects.kubeadp.io               <timestamp>
teams.kubeadp.io                  <timestamp>
```

If missing, reinstall with Helm or apply manually:

```bash
kubectl apply -f deploy/crds/
```

## Job and Pod Issues

### Job Stuck in Pending

Check Job status:

```bash
kubectl describe job.kubeadp.io <job-name> -n <namespace>
```

Common causes:
- Agent not found (check `agentRef`)
- Agent does not exist in the same namespace as the Job

### Job Stuck in Queued

Check if Agent has concurrency limits:

```bash
kubectl get agent <agent-name> -o yaml | grep -A5 maxConcurrentJobs
kubectl get agent <agent-name> -o yaml | grep -A5 quota
```

If `maxConcurrentJobs` is set, wait for running Jobs to complete or increase the limit.

If `quota` is configured, check the sliding window hasn't exceeded `maxJobStarts`.

A Job showing `ActionQueued=True` holds a retry (or another execution-starting action) that
waits for the same admission. While the Agent is only busy it waits without a limit and stays
cancellable; a wait that can never progress (suspended Agent, server not ready) is recorded as
failed after 30 minutes.

### Job Fails with `JobStalled`

The job was detected stalled (no progress for `stallPolicy.threshold` without a busy child
process), automatically retried, and aborted after `stallPolicy.maxRetries` stalled attempts.
Inspect `status.stall` for the attempt history and raise `threshold`/`maxRetries` on the Job or
the Agent, or disable the policy (`stallPolicy.enabled: false`) to only flag stalls.

### Pod Failures

A Job has no Pod of its own; it runs on the Agent's server Pod. List the Agent's pods:

```bash
kubectl get pods -n <namespace> -l kubeadp.io/agent=<agent-name>
```

Check the worker log (the Job's log is its worker's log):

```bash
kubectl logs <agent-pod> -n <namespace>
```

Check pod events:

```bash
kubectl describe pod <agent-pod> -n <namespace>
```

### ImagePullBackOff

Check if the image exists and is accessible:

```bash
kubectl describe pod <pod-name> -n <namespace> | grep -A10 Events
```

Common causes:
- Image doesn't exist
- Private registry requires imagePullSecrets
- In Kind cluster, images need to be loaded with `kind load docker-image`

### Init Container Failures

Check init container logs:

```bash
# List containers
kubectl get pod <pod-name> -o jsonpath='{.spec.initContainers[*].name}'

# Check specific init container logs
kubectl logs <pod-name> -c repo-sync
kubectl logs <pod-name> -c context-init
kubectl logs <pod-name> -c url-fetch
kubectl logs <pod-name> -c plugin-init
```

## Context Resolution Issues

### Git Context Failures

Check the repo-sync init container logs (the sidecar keeps the repository current):

```bash
kubectl logs <pod-name> -c repo-sync
```

Common causes:
- Repository URL is incorrect
- Authentication failed (check secretRef)
- Branch/ref doesn't exist
- Network connectivity issues

### ConfigMap Context Not Found

Verify the ConfigMap exists in the correct namespace:

```bash
kubectl get configmap <configmap-name> -n <namespace>
```

Note: ConfigMaps are resolved from the same namespace as the Job and Agent.

### URL Context Failures

Check the url-fetch container logs:

```bash
kubectl logs <pod-name> -c url-fetch
```

Common causes:
- URL is unreachable
- SSL/TLS certificate issues
- Network policies blocking egress

## Performance Issues

### Controller High Memory Usage

Check controller resource usage:

```bash
kubectl top pod -n kubeadp-system
```

Consider increasing memory limits in Helm values:

```yaml
controller:
  resources:
    limits:
      memory: 1Gi
```

### Slow Job Creation

Check controller logs for reconciliation times:

```bash
kubectl logs -n kubeadp-system deployment/kubeadp-controller | grep "Reconcile"
```

Common causes:
- Too many Jobs with `maxConcurrentJobs` limits
- Slow etcd performance
- Network latency to API server

## Debugging Commands

### Get All kubeadp Resources

```bash
kubectl get jobs.kubeadp.io,agents,kubeadpconfigs --all-namespaces
```

### Watch Job Status Changes

```bash
kubectl get jobs.kubeadp.io -w
```

### Check Controller Logs with Debug Level

If running locally:

```bash
go run ./cmd/kubeadp controller --zap-log-level=debug
```

In cluster, update the deployment to add the flag.

### Read Logs over the API

A Job has no Pod of its own; read its output through the server's REST API under `/api/v1`:

- `GET /api/v1/namespaces/{namespace}/jobs/{name}/logs` — the Job's log
- `GET /api/v1/namespaces/{namespace}/jobs/{name}/job-log` — the Job's captured log
- `GET /api/v1/namespaces/{namespace}/agentsessions/{name}/log` — an Agent Session's log
- `GET /api/v1/namespaces/{namespace}/agents/{name}/pods/{pod}/logs` — a specific container log of an Agent pod
- `GET /api/v1/system/logs` and `GET /api/v1/system/logs/{pod}` — the operator's own control-plane logs (administrators only)

### Reading OpenCode Stream JSON Output

OpenCode emits a stream-JSON protocol, so job logs can contain JSON lines that are hard to read. The repository ships a utility script that converts the stream into human-readable output:

```bash
# Read from the Agent's worker log
kubectl logs <agent-pod> -n <namespace> | ./hack/opencode-stream-reader.sh

# Read from a saved log file
cat job-output.log | ./hack/opencode-stream-reader.sh
```

The script requires `jq` and converts the JSON stream into human-readable output with colors and formatting.

### Verify Webhook/Event Triggers (Argo Events)

```bash
# Check EventSource
kubectl get eventsource -n <namespace>

# Check Sensor
kubectl get sensor -n <namespace>

# Check Sensor logs
kubectl logs -n <namespace> -l sensor-name=<sensor-name>
```

## Common Error Messages

### "Agent not found"

The referenced Agent doesn't exist. Check:
- Agent name is correct
- Agent exists in the same namespace as the Job

### "context resolution failed"

A context couldn't be resolved. Check:
- ConfigMap/Secret exists
- Git repository is accessible
- URL is reachable
- `optional: true` if the context should be skipped on failure

### "quota exceeded"

The Agent's rate limit has been reached. Wait for the sliding window to pass or adjust quota settings.

### Agent Pod CrashLoopBackOff with `Permission denied` on Persistent Volumes

If an Agent pod with `spec.persistence.workspace` or `spec.persistence.sessions` fails to start with errors such as `mkdir: cannot create directory '/workspace/<project>': Permission denied` or `Failed to create log directory /data/sessions/logs: Permission denied (os error 13)`, the underlying PVC is owned by root and not writable by the non-root agent process (uid `1000`). Ensure `spec.podSpec.podSecurityContext.fsGroup` is set (for example, `1000`) on the Agent or AgentTemplate, or fix the volume ownership on the storage backend.
