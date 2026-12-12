---
slug: /architecture
sidebar_position: 2
title: Architecture
description: How the controller, server, and agents fit together on a Kubernetes cluster
---

This page describes how kubeadp fits together: the control plane on the cluster, the data plane where Agents run, and the key design decisions behind the API.

## System overview

kubeadp brings agent-harness workloads into the Kubernetes ecosystem. It turns a coding agent — Antigravity, Claude Code or OpenCode — into a managed, isolated Kubernetes workload: a long-lived instance with its own workspace, credentials, quota and sandbox, governed by the same RBAC, auditing and tooling as the rest of your cluster.

### Core goals

- Use Kubernetes CRDs to define Job and Agent resources
- Use the controller pattern to manage resource lifecycle
- Run Agents as persistent Deployments; execute Jobs through small submit Pods or ephemeral template Pods
- Integrate seamlessly with the Kubernetes ecosystem

### Key advantages

- **Native integration** — Works with Helm, Kustomize, ArgoCD and other Kubernetes tools
- **Declarative management** — Resources are declared in YAML and support GitOps
- **Infrastructure reuse** — Logs, monitoring, auth and authorization all leverage Kubernetes capabilities
- **Simplified operations** — Manage with standard Kubernetes tools (kubectl, dashboard)
- **Batch operations** — Use Helm or Kustomize to create multiple Jobs (Kubernetes-native approach)
- **Harness-neutral** — One API and one operating model for every engine; the harness is a detail of the Agent, not of the platform

### External integrations

kubeadp focuses on the core Job/Agent abstraction. For advanced features, integrate with external projects:

| Feature | Recommended integration |
|---------|------------------------|
| Workflow orchestration | [Argo Workflows](https://argoproj.github.io/argo-workflows/) |
| Event-driven triggers | [Argo Events](https://argoproj.github.io/argo-events/) |
| Scheduled execution | [CronJob](../guides/cronjobs.md) (built-in) |

GitHub webhook integration can be built with Argo Events sensors or a small webhook relay that creates kubeadp Jobs (or annotates CronJobs with `kubeadp.io/trigger=true`).

## System architecture

```mermaid
graph TB
    subgraph K8s["Kubernetes Cluster"]
        API["Kubernetes API Server<br/><i>CRDs · RBAC · Events</i>"]

        subgraph CP["Control Plane (kubeadp-system)"]
            Controller["kubeadp Controller<br/><i>Watch CRs · Reconcile · Manage Pods</i>"]
            Server["kubeadp Server<br/><i>REST API · Embedded React UI</i>"]
        end

        subgraph DP["Data Plane"]
            Agent["Agent Deployment<br/><i>kubeadp-agent worker (persistent harness instance)</i>"]
            AgentSvc["Agent Service<br/><i>ClusterIP</i>"]
            JobPod1["Job Pod (agentRef)<br/><i>kubeadp job-submit</i>"]
            JobPod2["Job Pod (templateRef)<br/><i>standalone harness run</i>"]
        end

        subgraph Storage["Storage"]
            etcd["etcd<br/><i>Job · Agent · CronJob CRs</i>"]
            PVC["PVCs<br/><i>Sessions · Workspace</i>"]
            CM["ConfigMaps / Secrets<br/><i>Context · Credentials</i>"]
        end
    end

    Users["Users<br/><i>kubectl · kubeadp-cli · Web UI</i>"]

    Users --> API
    Server --> API
    API --> Controller
    Controller --> Agent
    Controller --> AgentSvc
    Controller --> JobPod1
    Controller --> JobPod2
    JobPod1 -- "POST /api/v1/jobs" --> AgentSvc
    AgentSvc --> Agent
    API --> etcd
    Agent --> PVC
    Agent --> CM
```

## Component roles

| Component | Responsibility |
|-----------|----------------|
| **Controller** | Watches Job, Agent, CronJob and AgentSession resources, creates Deployments, Pods, Services and ConfigMaps, binds each Job to its worker job and keeps the two in step |
| **Server** | REST API + embedded React UI. Authenticates callers (Kubernetes token or external OIDC), authorizes every route with a SubjectAccessReview, and acts as the caller |
| **Agent Deployment (role `worker`)** | Persistent `kubeadp-agent worker`: runs the jobs of its Agent, keeps their worktrees and conversations |
| **Agent Deployment (role `orchestrator`)** | `kubeadp-agent orchestrate`: supervises interactive sessions (`AgentSession`), A2A messaging, optional ttyd and preview ports |
| **Job Pod (agentRef)** | Lightweight Pod that submits jobs to the Agent server via `job-submit` |
| **Job Pod (templateRef)** | Standalone Pod with a full environment, runs independently |

## The server container pattern

Agent Deployments run the `kubeadp-agent` image by default (which bundles the `kubeadp-agent` worker, the `kubeadp-cli` client and every supported harness binary), with an optional init container only when a custom `executorImage` is set:

1. **Server container** (`executorImage` defaults to `kubeadpImage`): runs `kubeadp-agent worker`; the harness the Agent is configured with runs inside it
2. **Kubeadp init container** (`kubeadpImage`, only when `executorImage` is explicitly set): copies the `kubeadp-agent`, `kubeadp-cli` and harness binaries to a shared `/tools` volume
3. **Worker container** (`executorImage`): runs `/tools/kubeadp-agent worker` when the init container above is present

The worker runs the harness in a sandboxed git worktree per Job, so every unit of work has its own private environment.

### Image resolution

| Field | Container | Default |
|-------|-----------|---------|
| `kubeadpImage` | Server container (default) / init container (explicit executor) | `ghcr.io/cjblackout/kubeadp-agent:2026.12.4` |
| `executorImage` | Worker container (server) | `kubeadpImage` (the kubeadp-agent image itself) |
| `agentImage` | Deprecated, ignored | — |
| `attachImage` | Deprecated, ignored | — |

## The control plane: controller and worker

The controller talks to every `kubeadp-agent` worker through one typed client, shared by the controllers, the API server and the job-submit Pods. The control plane is layered: Kubernetes objects hold desired state, the worker holds live state, and the controller keeps them in agreement.

**Who writes what:**

| Writer | Writes | Never writes |
|--------|--------|--------------|
| User (kubectl, dashboard) | Desired state: Job, Agent and AgentSession specs; annotations and labels | Live worker state, worker API |
| Controller | Object status (mirrors); session state via the sessions API; rendered supervisor ConfigMaps (fallback for older workers) | Harness-internal state |
| Worker (`kubeadp-agent`) | Its own state store (jobs, sessions, quota snapshots); the `/api/v1` read surface | Kubernetes objects (it is not a client of the API server) |
| Server (dashboard) | Nothing durable; proxies reads, actions and the session terminal to workers and orchestrators | Desired state (it applies changes as the user, after an RBAC check) |

**Capabilities handshake.** Before using a worker feature the controller checks the worker's capabilities endpoint. The response carries a top-level `features` array — for example session apply, session attach, and provider quota. One controller image therefore works against older workers: a worker without a feature falls back to the older path.

**Status mirroring.** Status is mirrored, never authored: the worker is the source of truth for live state, and the controller copies what it observes into object status without inventing values the worker did not report. Mirroring is periodic plus event-driven; a field the worker stops reporting is eventually dropped from status rather than frozen. The CRD spec remains the only place users declare intent.

## Access control

Every REST route has a rule in a default-deny table: the Kubernetes resource, verb and subresource it requires. The server checks it with a SubjectAccessReview for the caller, so Kubernetes RBAC alone decides who may do what; the chart ships example ClusterRoles. Callers authenticate with a Kubernetes bearer token, or with an ID token of an external OIDC provider that the server verifies itself. See [Security](../reference/security/index.md).

## Key design decisions

### 1. Job as primary API

Simple, focused API for single job execution. For batch operations, use Helm or Kustomize to create multiple Jobs.

### 2. Agent (not KubeadpConfig)

- **Stable** — Independent of project name; will not change even if a project renames
- **Semantic** — "Agent = harness + permissions + tools"

### 3. No Batch or BatchRun

Kubernetes-native approach — use Helm, Kustomize, or other templating tools to create multiple Jobs. This reduces API complexity and leverages existing Kubernetes tooling.

### 4. Retry resumes the same job

Agentic jobs are not deterministic functions: a re-run may produce different output and repeat side effects (PRs, file changes). The platform never retries automatically, and Pods are created with `RestartPolicy: Never`. A retry is an explicit action: the `retry` action request resumes the **same worker job** (its worktree and conversation) with an optional follow-up prompt, and the Job goes back to Running. To run the work again from scratch, create a new Job. For workflows that need automatic retries, wrap Jobs with [Argo Workflows](https://argoproj.github.io/argo-workflows/) or [Tekton Pipelines](https://tekton.dev/).

## Web UI and REST API

kubeadp includes a web-based UI for managing Jobs, Agents, and CronJobs.

```mermaid
graph LR
    Users["Users"] --> UI["Embedded React UI<br/><i>TypeScript + React</i>"]
    Users --> CLI["kubeadp-cli"]
    UI --> API["REST API<br/><i>kubeadp server</i>"]
    CLI --> K8sAPI["Kubernetes API"]
    API --> K8sAPI
    K8sAPI --> CRs["Jobs · Agents<br/>Pods · Namespaces"]
```

**Key design:**

- Single server binary (`kubeadp server` subcommand)
- React UI embedded in the Go binary via the `embed` package
- Kubernetes bearer-token authentication (TokenReview) and, optionally, login with an external OIDC provider; every route is authorized per capability by a SubjectAccessReview
- No external dependencies (no database)

### Deployment

Enable the UI server in Helm:

```yaml
server:
  enabled: true
  containerPort: 2746      # port inside the pod
  service:
    type: ClusterIP
    port: 2746             # port of the Service
  auth:
    enabled: true
```

Access via port-forward:

```bash
kubectl port-forward -n kubeadp-system svc/kubeadp-server 2746:2746
```

## kubectl usage

```bash
# Job operations
kubectl apply -f job.yaml
kubectl get jobs -n kubeadp-system
kubectl get job update-service-a -w
kubectl annotate job my-job kubeadp.io/stop=true

# Agent operations
kubectl get agents -n kubeadp-system
kubectl apply -f agent.yaml
kubectl get agent my-agent -o yaml

# CronJob operations
kubectl get cronjobs -n kubeadp-system
kubectl annotate cronjob daily-scan kubeadp.io/trigger=true
```

## KubeadpConfig

KubeadpConfig provides **cluster-wide** settings for container image configuration and Job cleanup policies. It is a **cluster-scoped singleton** resource and must be named `cluster`.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: KubeadpConfig
metadata:
  name: cluster  # Required singleton name
spec:
  systemImage:
    image: ghcr.io/cjblackout/kubeadp:latest
    imagePullPolicy: IfNotPresent
  cleanup:
    ttlSecondsAfterFinished: 3600  # Delete finished Jobs after 1 hour
    maxRetainedJobs: 100          # Keep at most 100 per namespace
```

| Field | Type | Description |
|-------|------|-------------|
| `systemImage.image` | string | System image for internal components (git-init, context-init) |
| `systemImage.imagePullPolicy` | string | Pull policy: Always, Never or IfNotPresent (default: IfNotPresent) |
| `cleanup.ttlSecondsAfterFinished` | *int32 | TTL for finished Jobs. nil = disabled |
| `cleanup.maxRetainedJobs` | *int32 | Max completed Jobs per namespace. nil = unlimited |
| `proxy` | *ProxyConfig | Cluster-wide proxy |
| `observability` | *ObservabilitySpec | OpenTelemetry telemetry for agent Pods |
| `clusterDomain` | string | Cluster domain name for in-cluster service URLs (default: "cluster.local") |

**Job cleanup behavior:**

- **TTL-based** — Jobs deleted after `ttlSecondsAfterFinished` seconds from completion
- **Retention-based** — Only the most recent `maxRetainedJobs` completed Jobs retained per namespace
- **Combined** — Both can be used together; TTL is checked first, then retention count
- **Cascading deletion** — Deleting a Job automatically deletes its associated Pod and ConfigMap
- Cleanup is disabled by default

## Next steps

- [Resources](resources.md) — What each CRD is for
- [Agent lifecycle](agent-lifecycle.md) — From creation to removal
- [Job model](job-model.md) — The lifecycle of a Job
- [Agent roles](agent-roles.md) — Worker and orchestrator roles
