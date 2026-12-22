# Deployment Guide for KubeADP

This guide details how to deploy and operate KubeADP in a Kubernetes cluster (k3s, Kind, or bare-metal), covering all components: the operator, the dashboard/REST server, and `kubeadp-agent` workers and orchestrators. Keep deployment-specific values (hosts, registries, identity providers) in your own values file or deployment repository.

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
| **Operator & Server** | `ghcr.io/<owner>/kubeadp:<release tag>` (for example `2026.12.1`) | Controller and dashboard/REST server (the chart default follows the chart `appVersion`) |
| **Worker Daemon** | `ghcr.io/<owner>/kubeadp-agent:<calendar version>` | `kubeadp-agent worker` or `orchestrate` daemon + tools (pin the version you tested) |
| **Default Executor** | `ghcr.io/<owner>/kubeadp-agent:latest` | Agent environment with toolchains |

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
  image: {tag: 2026.12.1}
server:
  enabled: true
  image: {tag: 2026.12.1}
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

### 5.1 Agent with Multi-Engine Support

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: Agent
metadata:
  name: my-agent
  namespace: default
spec:
  engine: claude-code # Supported: opencode, antigravity, claude-code
  workspaceDir: /workspace
  worker:
    maxParallel: 4
    defaultModel: claude-3-5-sonnet-20241022
    defaultEffort: medium
    sandbox:
      roPaths:
        - /opt/tools
        - /etc/ssl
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
  project: workspace
  description: "Investigate and fix the failing unit test in pkg/utils"
  model: claude-3-5-sonnet-20241022
  effort: high
  plan: false
```

```bash
kubectl apply -f job.yaml
kubectl get jobs fix-bug-1 -n default -w     # JOB ID is the worker job; WORKER its state
```

### 5.3 Supervised Interactive Session

An `AgentSession` needs an orchestrator Agent (`spec.role: orchestrator`); a session on a worker Agent is refused. See [Agent roles](../website/docs/features/agent-roles.md).

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: AgentSession
metadata:
  name: interactive-dev
  namespace: default
spec:
  agentRef:
    name: my-orchestrator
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
- [ ] Agent deployment becomes `Ready` (`GET /ready` health check on the server succeeds).
- [ ] Submitting a test Job initiates a job worktree and logs progress in `status.worker`.
- [ ] Job diff and file inspection endpoints respond with patch statistics.
- [ ] Stopping a job (`kubectl annotate job <name> kubeadp.io/stop=true`) gracefully aborts the worker job.
- [ ] Session supervisor allows sending interactive messages and displays ring logs.

---

## 8. Production notes

- **Persistence:** enable `persistence.sessions` (job records and conversations) and `persistence.workspace` (worktrees) on Agents whose jobs must survive a pod restart; otherwise a restart marks every Job `lost`.
- **Access control:** bind the example ClusterRoles (or your own) to users and groups; the server authorizes every route per capability. Use OIDC login for people and ServiceAccount tokens for automation.
- **Upgrades from Task/CronTask:** follow the migration guide in [Upgrading](../website/docs/operations/upgrading.md); removing the old CRDs deletes the old resources.
- **Networking:** restrict ingress to the worker and orchestrator API ports (8002 and 4096) to the operator and the orchestrator with NetworkPolicies; the worker API authenticates independently, but is not meant to be reachable from untrusted pods.
