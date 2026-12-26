# Deployment Guide for KubeADP

This guide details how to deploy and operate KubeADP in a Kubernetes cluster (k3s, Kind, or bare-metal), covering all components: the operator, the dashboard/REST server, and the `kubeadp-agent` daemon that runs on every Agent. Keep deployment-specific values (hosts, registries, identity providers) in your own values file or deployment repository.

---

## 1. Prerequisites

- **Kubernetes Cluster**: v1.28+ (e.g. k3s, k0s, or Kind)
- **Container Runtime**: `containerd` with standard cgroups v2
- **Helm**: v3.12+
- **Kubectl**: Configured to access the target cluster
- **Storage**: Default `StorageClass` supporting dynamic PVC provisioning (for workspace & session persistence)

---

## 2. Pinned Container Images

Ensure the following image versions (or your registry mirror) are accessible by cluster nodes:

| Component | Default Image Pin | Notes |
|---|---|---|
| **Operator & Server** | `ghcr.io/cjblackout/kubeadp:<release tag>` (for example `2026.12.2`) | Controller and dashboard/REST server in one image (the chart default follows the chart `appVersion`) |
| **Agent** | `ghcr.io/cjblackout/kubeadp-agent:<calendar version>` | The `kubeadp-agent` daemon + engine toolchains on every Agent (`spec.kubeadpImage`; the chart value pins a digest) |

---

## 3. Secrets and Authentication

Before running jobs, create necessary provider secrets in the namespaces where your agents run (e.g., `default` or `kubeadp-system`):

```bash
# Example AI Provider Secrets
kubectl create secret generic ai-credentials \
  --from-literal=ANTHROPIC_API_KEY="sk-ant-..." \
  --from-literal=OPENAI_API_KEY="sk-..." \
  -n default
```

> **Security Note:** Secrets must **never** be passed inline in CRDs. Always reference keys via Kubernetes Secret selectors (`secretKeyRef`).

---

## 4. Helm Deployment

Deploy KubeADP using the chart in `charts/kubeadp` (or the OCI chart) with one release and one values file:

```yaml
# values.yaml
controller:
  image: {tag: 2026.12.2}
server:
  enabled: true
  image: {tag: 2026.12.2}
  auth:
    enabled: true            # callers need a Kubernetes token or an OIDC login
    # oidc: {...}            # see website/docs/security.md
rbac:
  examples: {enabled: true}  # viewer / operator / admin ClusterRoles to bind to your users
```

```bash
helm upgrade --install kubeadp ./charts/kubeadp \
  --namespace kubeadp-system --create-namespace \
  --skip-crds -f values.yaml
kubectl apply --server-side -f charts/kubeadp/crds/    # Helm does not upgrade CRDs
```

Verify controller and server pods are running:

```bash
kubectl get pods -n kubeadp-system
```

The dashboard Service is `<release>-server` on port 2746 (`server.service.name`, `server.service.port`, `server.service.annotations` and `server.ingress` / `server.route` adapt it to your ingress or gateway). Agents and Jobs live in your own namespaces, separate from the operator.

## 5. Minimal Agent & Job Manifests

### 5.1 Agent

The Team and Project must exist before the Agent.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Team
metadata:
  name: platform
  namespace: default
spec:
  displayName: Platform
---
apiVersion: kubeadp.io/v1alpha1
kind: Project
metadata:
  name: web-app
  namespace: default
spec:
  displayName: Web App
  repos:
    - name: web-app
      git:
        repository: https://github.com/example/web-app.git
        path: web-app
        ref: main
---
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: my-agent
  namespace: default
spec:
  teamRef:
    name: platform
  projects:
    - name: web-app
  engine: claude-code # Supported: opencode, antigravity, claude-code
  workspaceDir: /workspace
  maxConcurrentJobs: 4
  worker:
    defaultModel: claude-3-5-sonnet-20241022
    defaultEffort: medium
  persistence:
    workspace:
      size: 10Gi
    sessions:
      size: 2Gi
```

Apply the agent:

```bash
kubectl apply -f agent.yaml
```

The operator creates a dedicated ServiceAccount `kubeadp-agent-my-agent` for the Agent and runs its pods with it (token automount disabled). Grant extra rights by binding a Role to that account — see [Agent setup](../website/docs/setting-up-agent.md#per-agent-serviceaccount).

Wait until the agent is ready:

```bash
kubectl get agent my-agent -n default -w
```

### 5.2 Executing a Job

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Job
metadata:
  name: fix-bug-1
  namespace: default
spec:
  agentRef:
    name: my-agent
  project: web-app
  description: "Investigate and fix the failing unit test in pkg/utils"
  model: claude-3-5-sonnet-20241022
  effort: high
  plan: false
  grants:
    roPaths:
      - /opt/tools
      - /etc/ssl
```

```bash
kubectl apply -f job.yaml
kubectl get jobs.kubeadp.io fix-bug-1 -n default -w     # JOB ID is the worker job; WORKER its state
```

### 5.3 Supervised Interactive Session

An `AgentSession` runs on an Agent that hosts sessions (`spec.hosts: [sessions]`, or both). See [Agent roles](../website/docs/features/agent-roles.md).

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: interactive-dev
  namespace: default
spec:
  agentRef:
    name: my-agent
  project: web-app
  model: opencode/big-pickle
  sandbox: true
```

---

## 6. Accessing the Web UI

To access the UI dashboard:

```bash
kubectl port-forward -n kubeadp-system svc/kubeadp-server 2746:2746
```

Open `http://localhost:2746` in your browser and sign in with a Kubernetes token (`kubectl create token <serviceaccount>`) or, if configured, your OIDC provider. You can inspect Jobs, diff outputs, file trees, Agent worker status, models, quota, and interactive Sessions directly from the UI.

---

## 7. Verification and Smoke Checklist

- [ ] Operator controller and server pods are in `Running` state.
- [ ] Agent deployment becomes `Ready` (`/readyz` probe on the agent port succeeds).
- [ ] Submitting a test Job initiates a job worktree and logs progress in `status.worker`.
- [ ] Job diff and file inspection endpoints respond with patch statistics.
- [ ] Stopping a job (`kubectl annotate job.kubeadp.io <name> kubeadp.io/stop=true`) gracefully aborts the worker job.
- [ ] Session supervisor allows sending interactive messages and displays ring logs.

---

## 8. Production notes

- **Persistence:** enable `persistence.sessions` (job records and conversations) and `persistence.workspace` (worktrees) on Agents whose jobs must survive a pod restart; otherwise a restart marks every Job `lost`.
- **Access control:** bind the example ClusterRoles (or your own) to users and groups; the server authorizes every route per capability. Use OIDC login for people and ServiceAccount tokens for automation.
- **Upgrades:** follow the per-release notes in [Upgrading](../website/docs/operations/upgrading.md).
- **Networking:** restrict ingress to the Agent API ports (A2A 8002 and server 4096) with NetworkPolicies; the Agent API authenticates independently, but is not meant to be reachable from untrusted pods.
