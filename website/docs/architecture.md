# Architecture & API Design

## System Overview

kubeadp brings Agentic AI capabilities into the Kubernetes ecosystem. By leveraging Kubernetes, it enables AI agents to be deployed as services, run in isolated virtual environments, and integrate with enterprise management and governance frameworks.

### Core Goals

- Use Kubernetes CRDs to define Job and Agent resources
- Use Controller pattern to manage resource lifecycle
- Agents run as persistent Deployments; Jobs execute via lightweight attach Pods or ephemeral template Pods
- Seamless integration with Kubernetes ecosystem

### Key Advantages

- **Native Integration**: Works seamlessly with Helm, Kustomize, ArgoCD and other K8s tools
- **Declarative Management**: Use K8s resource definitions, supports GitOps
- **Infrastructure Reuse**: Logs, monitoring, auth/authz all leverage K8s capabilities
- **Simplified Operations**: Manage with standard K8s tools (kubectl, dashboard)
- **Batch Operations**: Use Helm/Kustomize to create multiple Jobs (Kubernetes-native approach)

### External Integrations

kubeadp focuses on the core Job/Agent abstraction. For advanced features, integrate with external projects:

| Feature | Recommended Integration |
|---------|------------------------|
| Workflow orchestration | [Argo Workflows](https://argoproj.github.io/argo-workflows/) |
| Event-driven triggers | [Argo Events](https://argoproj.github.io/argo-events/) |
| Scheduled execution | [CronJob](features/cronjob.md) (built-in) |

GitHub webhook integration can be built with Argo Events sensors or a small webhook relay that creates kubeadp Jobs (or annotates CronJobs with `kubeadp.io/trigger=true`).

---

## System Architecture

```mermaid
graph TB
    subgraph K8s["Kubernetes Cluster"]
        API["Kubernetes API Server<br/><i>CRDs · RBAC · Events</i>"]

        subgraph CP["Control Plane (kubeadp-system)"]
            Controller["kubeadp Controller<br/><i>Watch CRs · Reconcile · Manage Pods</i>"]
            Server["kubeadp Server<br/><i>REST API · Embedded React UI</i>"]
        end

        subgraph DP["Data Plane"]
            Agent["Agent Deployment<br/><i>kubeadp-agent worker (persistent)</i>"]
            AgentSvc["Agent Service<br/><i>ClusterIP</i>"]
            JobPod1["Job Pod (agentRef)<br/><i>kubeadp job-submit</i>"]
            JobPod2["Job Pod (templateRef)<br/><i>opencode run (standalone)</i>"]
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

### Component Roles

| Component | Responsibility |
|-----------|----------------|
| **Controller** | Watches Job/Agent/CronJob/AgentSession CRs, creates Deployments/Pods/Services/ConfigMaps, binds each Job to its worker job and keeps the two in step |
| **Server** | REST API + embedded React UI. Authenticates callers (Kubernetes token or external OIDC), authorizes every route with a SubjectAccessReview, and acts as the caller |
| **Agent Deployment (role `worker`)** | Persistent `kubeadp-agent worker`: runs the jobs of its Agent, keeps their worktrees and conversations |
| **Agent Deployment (role `orchestrator`)** | `kubeadp-agent orchestrate`: supervises interactive sessions (`AgentSession`), A2A messaging, optional ttyd and preview ports |
| **Job Pod (agentRef)** | Lightweight Pod that submits jobs to Agent server via `job-submit` |
| **Job Pod (templateRef)** | Standalone Pod with full environment, runs independently |

### Server Container Pattern

Agent Deployments run the `kubeadp-agent` image by default (which bundles `kubeadp-agent`, `kubeadp-cli` and the `opencode` CLI), with an optional init container only when a custom `executorImage` is set:

1. **Server Container** (`executorImage` defaults to `kubeadpImage`): Runs `kubeadp-agent worker`; the bundled opencode CLI lives at `/usr/local/bin/opencode`
2. **Kubeadp Init Container** (`kubeadpImage`, only when `executorImage` is explicitly set): Copies `kubeadp-agent`, `kubeadp-cli` and `opencode` to `/tools` shared volume
3. **Worker Container** (`executorImage`): Runs `/tools/kubeadp-agent worker` when the init container above is present

### Image Resolution

| Field | Container | Default |
|-------|-----------|---------|
| `kubeadpImage` | Server Container (default) / Init Container (explicit executor) | `ghcr.io/cjblackout/kubeadp-agent:2026.12.4` |
| `executorImage` | Worker Container (Server) | `kubeadpImage` (kubeadp-agent image itself) |
| `agentImage` | Deprecated, ignored | — |
| `attachImage` | Deprecated, ignored | — |

### Job Execution Flow

```mermaid
flowchart LR
    Created["Job Created"] --> Check{agentRef or<br/>templateRef?}
    Check -- attach --> Bind["Bind to existing<br/>worker job"]
    Check -- agentRef --> Attach["Create Pod<br/>kubeadp job-submit"]
    Check -- templateRef --> Standalone["Create Pod<br/>opencode run"]
    Attach --> Started["Worker job started<br/>status.jobId"]
    Started --> Running["Phase: Running"]
    Bind --> Running
    Standalone --> Running
    Running --> Done["Phase: Completed / Failed"]
```

### A Job Is One Worker Job

For Jobs that reference an Agent, the Job and the job on the Agent's worker are bound one to one and share one lifecycle:

- **Identity.** The worker assigns the job id; the controller stores it in `status.jobId` (a `kubectl get jobs` column) and mirrors the worker's state (status, engine, model, times, branch, commit, diff, todo, usage, result) into `status.worker`. The id is learned from the `job-submit` pod's log while the job runs, so a Job is bound before it finishes.
- **Attach.** `spec.attach.jobId` binds a Job to a job that already exists on the worker; nothing is started.
- **Control.** `spec.actionRequests` carries declarative actions (retry, kill, message, commit, fork, ...). The controller executes each request once, in order, and records the outcome in `status.actions`. The REST API and the UI write the same requests, so `kubectl` and the dashboard behave identically. A fork becomes its own Job when the worker has a job record for it.
- **Deletion.** A finalizer (`kubeadp.io/worker-job`) kills the worker job if it is running and cleans it up; the annotation `kubeadp.io/retain-worker-job: "true"` keeps it.
- **Loss.** If the worker no longer knows the job (for example a pod restart without persistence), the Job fails with worker status `lost`. Enable Agent persistence (`sessions` for the job records, `workspace` for worktrees) to keep jobs across restarts.

See [Job actions](features/job-actions.md) for the full list and the mapping to the worker API.

### Agent Roles and Sessions

`Agent.spec.role` selects the daemon of the Agent's server pod: `worker` (default) or `orchestrator` (immutable). An orchestrator is configured by `spec.orchestrator` (A2A, web terminal, preview ports, instruction ConfigMaps, supervisor options); the controller renders its supervisor configuration into a ConfigMap and manages its Service and repo-sync sidecar. `AgentSession` resources exist on orchestrator Agents only; each declares the session's engine, repository, sandbox and grants. See [Agent roles](features/agent-roles.md).

### Control plane: the operator-daemon contract

The controller talks to every `kubeadp-agent` daemon through one typed Go client (`internal/kubeadp`), shared by the controllers, the API server and the task-submit pods. The control plane is layered: Kubernetes objects hold desired state, the daemon holds live state, and the operator keeps them in agreement.

**Who writes what:**

| Writer | Writes | Never writes |
|--------|--------|--------------|
| User (kubectl, dashboard) | Desired state: `Job`, `Agent`, `AgentSession` specs; annotations and labels | Live daemon state, worker API |
| Controller (operator) | Object status (mirrors); daemon session state via `PUT`/`DELETE /api/v1/sessions/{name}`; rendered supervisor ConfigMaps (fallback path for old daemons) | Engine-internal state |
| Daemon (`kubeadp-agent`) | Its own state store (jobs, sessions, quota snapshots); the `/api/v1` read surface | Kubernetes objects (it is not a client of the API server) |
| Server (dashboard) | Nothing durable; proxies reads, actions and the session terminal to workers/orchestrators | Desired state (it applies changes as the user, after an RBAC check) |

**Capabilities handshake.** Before using a daemon feature the controller checks `GET /api/v1/capabilities`. The response carries a top-level `features` array — `sessions.apply` (live session apply), `session.attach` (session terminal WebSocket), `quota.v2` (unified provider quota snapshot). One operator image therefore works against older daemons: a daemon without `sessions.apply` gets the ConfigMap + pod-roll path, one without `quota.v2` is treated as having no provider quota data.

**Status mirroring rules.** Status is mirrored, never authored: the daemon is the source of truth for live state (`GET /api/v1/jobs/{id}`, `GET /api/v1/sessions`), the controller copies what it observes into object status and does not invent values the daemon did not report. Mirroring is periodic plus event-driven; a field the daemon stops reporting is eventually dropped from status rather than frozen. The CRD spec remains the only place users declare intent.

### Access Control

Every REST route has a rule in a default-deny table: the Kubernetes resource, verb and subresource it requires (for example `jobs/kill`, `agents/worker/models`). The server checks it with a SubjectAccessReview for the caller, so Kubernetes RBAC alone decides who may do what; the chart ships example ClusterRoles (`rbac.examples.enabled`). Callers authenticate with a Kubernetes bearer token, or with an ID token of an external OIDC provider that the server verifies itself. See [Security](security.md).

---

## API Design

### Resource Overview

| Resource | Purpose | Stability |
|----------|---------|-----------|
| **Job** | One job on an Agent's worker (primary API) | Stable |
| **CronJob** | Scheduled/recurring job execution | Stable |
| **Agent** | Running AI agent instance (Deployment + Service) | Stable |
| **AgentTemplate** | Reusable blueprint for Agents and ephemeral Jobs | Stable |
| **Project** | Shared repositories, contexts, skills, plugins, and credentials attached to Agents | Alpha |
| **Team** | Named record of a group of Agents (display name, A2A policy, defaults, membership status) | Alpha |
| **AgentSession** | Supervised interactive session on an orchestrator Agent | Alpha |
| **KubeadpConfig** | Cluster-scoped system-level configuration (singleton named `cluster`) | Stable |
| **Registry** | Enterprise agent catalog and marketplace (Alpha) | Alpha |

### Key Design Decisions

#### 1. Job as Primary API

Simple, focused API for single job execution. For batch operations, use Helm/Kustomize to create multiple Jobs.

#### 2. Agent (not KubeadpConfig)

- **Stable**: Independent of project name — won't change even if project renames
- **Semantic**: "Agent = AI + permissions + tools"

#### 3. No Batch/BatchRun

Kubernetes-native approach — use Helm, Kustomize, or other templating tools to create multiple Jobs. Reduces API complexity and leverages existing Kubernetes tooling.

#### 4. Retry Resumes the Same Job

AI jobs are not deterministic functions: a re-run may produce different output and repeat side effects (PRs, file changes). So the platform never retries automatically, and Pods are created with `RestartPolicy: Never`. A retry is an explicit action: the `retry` action request resumes the **same worker job** (its worktree and conversation) with an optional follow-up prompt, and the Job goes back to Running. To run the work again from scratch, create a new Job (for example the UI's Rerun). For workflows that need automatic retries, use [Argo Workflows](https://argoproj.github.io/argo-workflows/) or [Tekton Pipelines](https://tekton.dev/) around Jobs.

### Resource Hierarchy

```
Job (single job execution)
├── JobSpec
│   ├── description: *string                (syntactic sugar for /workspace/job.md)
│   ├── contexts: []ContextItem             (inline context definitions)
│   ├── agentRef: *AgentReference           (Agent reference, same namespace)
│   ├── templateRef: *AgentTemplateReference (AgentTemplate reference, alternative to agentRef)
│   ├── attach: *JobAttach                 (bind to an existing worker job, needs agentRef; immutable)
│   ├── timeout: *metav1.Duration          (max execution duration, excludes queue time)
│   ├── project, gitRef, model, effort, sandbox, addDirs, plan, printTimeout, proxy,
│   │   jobset, hindsight, fromWorktree, fromPatch, maxRuntime   (worker job start options)
│   └── actionRequests: []JobActionRequest (declarative actions, executed once per id)
└── JobExecutionStatus
    ├── observedGeneration: int64
    ├── phase: JobPhase
    ├── agentRef: *AgentReference          (resolved Agent reference)
    ├── templateRef: *AgentTemplateReference (resolved template reference)
    ├── podName: string
    ├── queuedAt: *metav1.Time             (when the Job first started to wait for its Agent; stable FIFO queue place while waiting, cleared on admission)
    ├── session: *SessionInfo              (OpenCode session info)
    ├── jobId: string                      (the worker job this Job is bound to)
    ├── worker: *WorkerJobStatus           (state mirrored from the worker job)
    ├── actions: []JobAction               (history of executed actionRequests)
    ├── startTime: *metav1.Time            (set when Job enters Running phase)
    ├── completionTime: *metav1.Time
    └── conditions: []metav1.Condition

Agent (running AI agent instance — always creates Deployment + Service)
└── AgentSpec
    ├── profile: string             (brief human-readable summary)
    ├── kubeadpImage: string         (kubeadp-agent image; server default + /tools provisioning)
    ├── agentImage: string           (deprecated, ignored)
    ├── executorImage: string        (Worker container image; defaults to kubeadpImage)
    ├── attachImage: string          (deprecated, ignored)
    ├── workspaceDir: string         (default: "/workspace")
    ├── command: []string
    ├── port: int32                  (OpenCode server port, default: 4096)
    ├── extraPorts: []ExtraPort      (additional Service/Deployment ports for DinD, VS Code, etc.)
    ├── persistence: *PersistenceConfig  (session/workspace PVCs)
    ├── suspend: bool                (scale Deployment to 0 replicas)
    ├── standby: *StandbyConfig      (automatic suspend/resume)
    ├── contexts: []ContextItem      (inline context definitions)
    ├── skills: []SkillSource        (external SKILL.md from Git repos)
    ├── plugins: []PluginSpec        (OpenCode plugins to load)
    ├── config: *runtime.RawExtension (inline OpenCode config, YAML object)
    ├── configRef: *OpenCodeConfigSource (OpenCode config from ConfigMap/Secret; mutually exclusive with config)
    ├── credentials: []Credential
    ├── caBundle: *CABundleConfig    (custom CA certificates for TLS)
    ├── proxy: *ProxyConfig          (HTTP/HTTPS proxy settings)
    ├── imagePullSecrets: []LocalObjectReference  (private registry auth)
    ├── podSpec: *AgentPodSpec
    ├── serviceAccountName: string
    ├── maxConcurrentJobs: *int32   (limit concurrent Jobs)
    ├── quota: *QuotaConfig          (start-rate window and/or provider quota enforcement)
    ├── engine: *AgentEngine         (opencode, antigravity, claude-code)
    ├── worker: *WorkerConfig        (worker daemon configuration)
    ├── role: string                 (worker (default) or orchestrator; immutable)
    ├── projects: []ProjectReference (shared project configuration; default "default")
    ├── teamRef: *TeamReference      (Team membership; required unless templateRef is set)
    ├── teamRef: TeamReference       (team reference for team tokens and A2A)
    ├── orchestrator: *OrchestratorConfig (orchestrator-only configuration)
    └── share: *ShareConfig          (shareable terminal link)

AgentTemplate (reusable blueprint for Agents and ephemeral Jobs)
└── AgentTemplateSpec
    ├── (shares most fields with AgentSpec)
    └── (except: profile, port, persistence, suspend, standby, share, templateRef)

CronJob (scheduled/recurring job execution)
└── CronJobSpec
    ├── schedule: string             (cron expression)
    ├── timeZone: *string            (IANA timezone, default: UTC)
    ├── concurrencyPolicy: string    (Allow/Forbid/Replace, default: Forbid)
    ├── suspend: *bool
    ├── startingDeadlineSeconds: *int64
    ├── maxRetainedJobs: *int32     (default: 10)
    └── jobTemplate: JobTemplateSpec

KubeadpConfig (system configuration, cluster-scoped singleton named "cluster")
└── KubeadpConfigSpec
    ├── systemImage: *SystemImageConfig
    ├── cleanup: *CleanupConfig
    ├── proxy: *ProxyConfig
    └── observability: *ObservabilitySpec
```

---

## Complete Type Definitions

```go
// Job represents a single job execution
type Job struct {
    Spec   JobSpec
    Status JobExecutionStatus
}

type JobSpec struct {
    Description  *string                 // Syntactic sugar for /workspace/job.md
    Contexts     []ContextItem           // Inline context definitions
    AgentRef     *AgentReference         // Agent reference (same namespace)
    TemplateRef  *AgentTemplateReference // AgentTemplate reference (alternative to agentRef)
    Attach       *JobAttach              // Bind to an existing worker job (needs agentRef; immutable)
    // Exactly one of AgentRef or TemplateRef must be set
    Timeout      *metav1.Duration        // Max execution duration (from Running phase, excludes queue time)
    Project      string                  // Target repository project name
    GitRef       string                  // Git ref (branch/commit/tag) for worktree
    Model        string                  // Model identifier
    Effort       string                  // Reasoning effort level
    Sandbox      *bool                   // Sandbox execution toggle
    AddDirs      []string                // Additional directories exposed to job
    Plan         *bool                   // Plan-only mode
    PrintTimeout *metav1.Duration        // Output print timeout
    Hindsight    *JobHindsight           // Hindsight memory settings
    Proxy        string                  // Job proxy URL
    FromWorktree string                  // Existing worktree path or job ID to branch from
    FromPatch    *FromPatchSource        // Patch applied before job execution
    MaxRuntime   *metav1.Duration        // Maximum runtime for the worker job
    Jobset       string                  // Multi-agent jobset ID
    ActionRequests []JobActionRequest    // Declarative actions, executed once per id
}

// AgentReference references an Agent in the same namespace
type AgentReference struct {
    Name string // Agent name (required)
}

// ContextItem defines inline context content
type ContextItem struct {
    Name        string            // Optional identifier for logging, XML tags, deduplication
    Description string            // Human-readable documentation (no functional effect)
    Type        ContextType       // Text, ConfigMap, Git, Runtime, or URL
    MountPath   string            // Empty = write to .kubeadp/context.md (ignored for Runtime)
    FileMode    *int32            // Optional file permission mode (e.g., 0755 for executable)
    Text        string            // Content when Type is Text
    ConfigMap   *ConfigMapContext // ConfigMap when Type is ConfigMap
    Git         *GitContext       // Git repo when Type is Git
    Runtime     *RuntimeContext   // Platform awareness when Type is Runtime
    URL         *URLContext       // Remote URL when Type is URL
}

type JobExecutionStatus struct {
    ObservedGeneration int64
    Phase              JobPhase
    AgentRef           *AgentReference          // Resolved Agent reference (agentRef Jobs only)
    TemplateRef        *AgentTemplateReference   // Resolved template reference (templateRef Jobs only)
    PodName            string
    Session            *SessionInfo             // OpenCode session info (agentRef Jobs only)
    JobID              string                   // Worker job this Job is bound to
    Worker             *WorkerJobStatus         // State mirrored from the worker job
    Actions            []JobAction              // Executed actionRequests
    StartTime          *metav1.Time
    CompletionTime     *metav1.Time
    Conditions         []metav1.Condition
}

type ContextType string
const (
    ContextTypeText      ContextType = "Text"
    ContextTypeConfigMap ContextType = "ConfigMap"
    ContextTypeGit       ContextType = "Git"
    ContextTypeRuntime   ContextType = "Runtime"
    ContextTypeURL       ContextType = "URL"
)

// Agent defines the AI agent configuration
type Agent struct {
    Spec AgentSpec
}

type AgentSpec struct {
    TemplateRef        *AgentTemplateReference
    Profile            string
    KubeadpImage       string                   // kubeadp-agent image (server default + /tools provisioning)
    ExecutorImage      string
    AgentImage         string                   // deprecated, ignored
    AttachImage        string                   // deprecated, ignored
    WorkspaceDir       string
    Command            []string
    ServiceAccountName string
    ExtraPorts         []ExtraPort              // Additional Service/Deployment ports
    Contexts           []ContextItem
    Skills             []SkillSource
    Plugins            []PluginSpec              // OpenCode plugins to load
    Config             *runtime.RawExtension     // Inline OpenCode config (mutually exclusive with ConfigRef)
    ConfigRef          *OpenCodeConfigSource     // OpenCode config from ConfigMap/Secret (mutually exclusive with Config)
    Credentials        []Credential
    CABundle           *CABundleConfig
    Proxy              *ProxyConfig
    ImagePullSecrets   []corev1.LocalObjectReference
    PodSpec            *AgentPodSpec
    Port               int32
    MaxConcurrentJobs  *int32
    Quota              *QuotaConfig              // Start-rate window and/or provider quota enforcement
    Persistence        *PersistenceConfig
    Suspend            bool
    Standby            *StandbyConfig
    Share              *ShareConfig
    WebTerminal        *WebTerminalConfig        // Authenticated web terminal (worker: pod exec via the server, orchestrator: ttyd)
    Engine             *AgentEngine              // Execution engine (opencode, antigravity, claude-code)
    Worker             *WorkerConfig             // Typed worker configuration
    Role               string                    // worker (default) or orchestrator; immutable
    Projects           []ProjectReference        // Shared project configuration (default: one project named "default")
    TeamRef            *TeamReference            // Team reference for cross-agent team tokens and A2A
    Orchestrator       *OrchestratorConfig       // Orchestrator-only configuration (A2A, web terminal, preview, instructions, supervisor, adoption)
}

type SessionInfo struct {
    ID      string          // Session ID (e.g. "ses_ff34a1b2...")
    Title   string          // Session title: "kubeadp/<namespace>/<job-name>"
    Summary *SessionSummary // Session statistics, populated when the Job completes
}

type SessionSummary struct {
    MessageCount int32        // Total messages in the session
    TokenUsage   *TokenUsage  // Token consumption: input, output, reasoning, cache
    Cost         string       // Estimated cost in USD (string for precision)
    FilesChanged int32        // Number of files modified
    Additions    int32        // Lines added
    Deletions    int32        // Lines deleted
}

type TokenUsage struct {
    Input     int64 // Input tokens consumed
    Output    int64 // Output tokens generated
    Reasoning int64 // Reasoning tokens (for models that support reasoning)
    Cache     int64 // Cache hits
}

type InitContainerOverrides struct {
    ExtraEnv         []corev1.EnvVar      // Additional environment variables for this container
    ExtraVolumeMounts []corev1.VolumeMount // Additional volume mounts for this container
}

type SystemContainerOverrides struct {
    OpenCodeInit *InitContainerOverrides // Overrides for the kubeadp-init container (copies binaries to /tools)
    ContextInit  *InitContainerOverrides // Overrides for the context-init container (copies ConfigMap content)
    GitInit      *InitContainerOverrides // Overrides for ALL git-init-* containers (clones Git repos)
    RepoSync     *InitContainerOverrides // Overrides for the repo-sync init container and sidecar (Git sync)
    PluginInit   *InitContainerOverrides // Overrides for the plugin-init container (installs OpenCode plugins)
}

type AgentPodSpec struct {
    Labels              map[string]string           // Custom labels for the pod
    Annotations         map[string]string           // Custom annotations for the Deployment
    Scheduling          *PodScheduling              // Node selector, tolerations, and affinity
    RuntimeClassName    *string                     // Runtime class (e.g., "sysbox" for DinD)
    Resources           *corev1.ResourceRequirements // Container resource limits/requests
    SecurityContext     *corev1.SecurityContext      // Container-level security context
    PodSecurityContext  *corev1.PodSecurityContext   // Pod-level security context
    Lifecycle           *corev1.Lifecycle            // Container lifecycle hooks (e.g., postStart)
    ExtraVolumes        []corev1.Volume              // Additional volumes for the pod
    ExtraVolumeMounts   []corev1.VolumeMount         // Additional volume mounts (executor container)
    ExtraEnv            []corev1.EnvVar              // Additional env vars (all containers)
    SystemContainers    *SystemContainerOverrides   // Per-container-type overrides for system containers
}

type PodScheduling struct {
    NodeSelector map[string]string    // Node selection constraints
    Tolerations  []corev1.Toleration  // Pod tolerations
    Affinity     *corev1.Affinity     // Pod affinity/anti-affinity
}

type QuotaConfig struct {
    MaxJobStarts  *int32         // Maximum number of Job starts within the window (optional; set together with WindowSeconds)
    WindowSeconds *int32         // Time window in seconds (60-86400; the pair enables the start-rate window)
    Provider      *QuotaProvider // Provider-backed quota enforcement (separate spending quota)
}

type ExtraPort struct {
    Name        string // Port name (DNS-label format)
    Port        int32  // Port number
    TargetPort  int32  // Target port on the container
    Protocol    string // TCP or UDP (default: TCP)
}

type ShareConfig struct {
    Enabled    bool          // Enable/disable the share link
    ExpiresAt  *metav1.Time  // Optional expiry time (link invalid after this)
    AllowedIPs []string      // Optional CIDR allowlist (empty = all IPs allowed)
}

type ShareStatus struct {
    SecretName string // Name of the Secret containing the share token
    URL        string // Full URL for the share link (/s/{token})
    Active     bool   // Whether the share link is currently active
}

type PersistenceConfig struct {
    Sessions  *VolumePersistence // Persist conversation history (OpenCode SQLite)
    Workspace *VolumePersistence  // Persist workspace files
}

type VolumePersistence struct {
    StorageClassName *string // StorageClass (default: cluster default)
    Size             string  // PVC size (e.g., "10Gi")
}

type StandbyConfig struct {
    IdleTimeout string // Duration after which to suspend (e.g., "30m", "1h")
}

type PluginSpec struct {
    Name    string             // Plugin name (e.g., "cc-safety-net" or "@scope/plugin-name")
    Options *runtime.RawExtension // Plugin-specific configuration options
}

type Credential struct {
    Name      string           // Credential identifier
    SecretRef *SecretReference // Reference to a Kubernetes Secret
    Env       string           // Environment variable name (for env injection)
    MountPath string           // File mount path inside container
    FileMode  *int32          // File permission mode (default: 0600)
}

type SecretReference struct {
    Name string // Secret name (in the same namespace)
    Key  string // Optional: specific key in Secret (default: all keys)
}

type CABundleConfig struct {
    ConfigMapRef *CABundleReference // CA bundle from ConfigMap (default key: "ca-bundle.crt")
    SecretRef    *CABundleReference // CA bundle from Secret (default key: "ca.crt")
}

type CABundleReference struct {
    Name string // ConfigMap/Secret name
    Key  string // Key within the ConfigMap/Secret
}

type OpenCodeConfigSource struct {
    ConfigMapRef *OpenCodeConfigMapReference   // ConfigMap source (mutually exclusive with SecretRef)
    SecretRef   *OpenCodeConfigSecretReference // Secret source (mutually exclusive with ConfigMapRef)
}

type OpenCodeConfigMapReference struct {
    Name string // ConfigMap name (in the same namespace)
    Key  string // Key within the ConfigMap (default: "opencode.json")
}

type OpenCodeConfigSecretReference struct {
    Name string // Secret name (in the same namespace)
    Key  string // Key within the Secret (default: "opencode.json")
}

type ProxyConfig struct {
    HttpProxy  string // HTTP proxy URL (sets HTTP_PROXY and http_proxy)
    HttpsProxy string // HTTPS proxy URL (sets HTTPS_PROXY and https_proxy)
    NoProxy    string // Comma-separated bypass list (.svc,.cluster.local always appended)
}

type GitSync struct {
    Enabled  bool   // Enable auto-sync
    Interval string // Sync interval (e.g., "5m")
    Policy   string // HotReload or Rollout
}

type GitSyncStatus struct {
    Name       string      // Agent context name
    LastCommit string      // Last synced commit SHA
    LastSync   *metav1.Time // Last successful sync time
    Phase      string      // SyncPhase: Syncing, Ready, Error
    Message    string      // Status message or error
}

type JobStartRecord struct {
    JobName string       // Name of the Job
    JobUID  types.UID    // UID of the Job
    StartTime *metav1.Time // When the Job started
}

// KubeadpConfig defines system-level configuration
type KubeadpConfig struct {
    Spec KubeadpConfigSpec
}

type KubeadpConfigSpec struct {
    ClusterDomain string             // Cluster domain for in-cluster URLs (default: "cluster.local")
    SystemImage   *SystemImageConfig
    Cleanup       *CleanupConfig
    Proxy         *ProxyConfig
    Observability *ObservabilitySpec // OpenTelemetry telemetry for agent Pods
}

type CleanupConfig struct {
    TTLSecondsAfterFinished *int32 // TTL for cleaning up finished Jobs (nil = disabled)
    MaxRetainedJobs        *int32 // Max completed Jobs to retain per namespace (nil = unlimited)
}
```

---

## KubeadpConfig (System Configuration)

KubeadpConfig provides **cluster-wide** settings for container image configuration and Job cleanup policies.

> **Note**: KubeadpConfig is a **cluster-scoped singleton** resource. Following OpenShift convention, it must be named `cluster`.

```yaml
apiVersion: kubeadp.io/v1alpha1
kind: KubeadpConfig
metadata:
  name: cluster  # Required singleton name
spec:
  # System image for internal components (git-init, context-init)
  systemImage:
    image: ghcr.io/cjblackout/kubeadp:latest
    imagePullPolicy: Always  # Always/Never/IfNotPresent (default: IfNotPresent)

  # Job cleanup (optional)
  cleanup:
    ttlSecondsAfterFinished: 3600  # Delete finished Jobs after 1 hour
    maxRetainedJobs: 100          # Keep at most 100 per namespace

  # Cluster-wide proxy (Agent-level proxy overrides this)
  proxy:
    httpProxy: "http://proxy.corp.example.com:8080"
    httpsProxy: "http://proxy.corp.example.com:8080"
    noProxy: "localhost,127.0.0.1,10.0.0.0/8"

  # OpenTelemetry observability (optional)
  observability:
    openTelemetry:
      enabled: true
      endpoint: "http://otel-collector.observability:4318"
      enableLLMTraces: true
```

| Field | Type | Description |
|-------|------|-------------|
| `systemImage.image` | string | System image for internal components (default: built-in) |
| `systemImage.imagePullPolicy` | string | Pull policy: Always/Never/IfNotPresent (default: IfNotPresent) |
| `cleanup.ttlSecondsAfterFinished` | *int32 | TTL for finished Jobs. nil = disabled |
| `cleanup.maxRetainedJobs` | *int32 | Max completed Jobs per namespace. nil = unlimited |
| `proxy` | *ProxyConfig | Cluster-wide proxy. See [Enterprise](features/enterprise.md#httphttps-proxy-configuration) |
| `observability` | *ObservabilitySpec | OpenTelemetry telemetry for agent Pods. See [Observability](features/observability.md) |
| `clusterDomain` | string | Cluster domain name for in-cluster service URLs (default: "cluster.local") |

**Job Cleanup behavior:**
- **TTL-based**: Jobs deleted after `ttlSecondsAfterFinished` seconds from completion
- **Retention-based**: Only the most recent `maxRetainedJobs` completed Jobs retained per namespace
- **Combined**: Both can be used together. TTL checked first, then retention count
- **Cascading deletion**: Deleting a Job automatically deletes its associated Pod and ConfigMap
- Cleanup is disabled by default

---

## Web UI & REST API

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

**Key Design:**
- Single server binary (`kubeadp server` subcommand)
- React UI embedded in Go binary via `embed` package
- Kubernetes bearer-token authentication (TokenReview) and, optionally, login with an external OIDC provider; every route is authorized per capability by a SubjectAccessReview (see [Security](security.md))
- No external dependencies (no database)

### REST API Endpoints

The full list, with the Kubernetes permission each route needs, is the [REST API Authorization Matrix](security.md#rest-api-authorization-matrix). The main groups:

| Group | Endpoints (under `/api/v1/namespaces/{ns}`) |
|-------|---------------------------------------------|
| Jobs | `jobs`, `jobs/{name}` (get, create, delete), `jobs/{name}/{retry,kill,interrupt,pause,resume,message,compact,fork,revert,unrevert,commit,discard,review,clean}` (declarative actions), `jobs/{name}/{diff,files,cat,todo,events,job-log,export}` (reads from the worker), `jobs/{name}/permissions` |
| CronJobs | `cronjobs`, `cronjobs/{name}` (+ `suspend`, `resume`, `trigger`, `history`) |
| Agents | `agents`, `agents/{name}` (+ `suspend`, `resume`, `share`, `terminal`) |
| Agent worker | `agents/{name}/worker/{info,capabilities,models,quota,projects,jobs,auth/*,remote-control/*,gc,init,jobs/repair,jobsets/{id}/end}` |
| Projects | `projects`, `projects/{name}`, `projects/{name}/repos/{repo}/branches` |
| ServiceAccounts | `serviceaccounts`, `serviceaccounts/{name}` |
| Sessions | `agentsessions`, `agentsessions/{name}` (+ `start`, `stop`, `restart`, `log`, `message`) |
| Other | `agenttemplates`, `registries`, `/api/v1/config`, `/api/v1/info`, `/api/v1/namespaces` |
| Login (public) | `/auth/config`, `/auth/login`, `/auth/callback`, `/auth/refresh`, `/auth/session`, `/auth/logout` (OIDC) |

### Deployment

Enable the UI server in Helm:

```yaml
server:
  enabled: true
  containerPort: 2746      # port inside the pod
  service:
    type: ClusterIP
    port: 2746             # port of the Service
    # name: dashboard      # optional Service name (default <release>-server)
    # annotations: {}      # for example service.cilium.io/global: "true"
  auth:
    enabled: true
    # oidc: {...}          # login with an external OIDC provider, see Security
```

A server-only release next to the controller of another release is possible with `controller.enabled=false`.

Access via port-forward:

```bash
kubectl port-forward -n kubeadp-system svc/kubeadp-server 2746:2746
```

---

## kubectl Usage

```bash
# Job operations
kubectl apply -f job.yaml
kubectl get jobs -n kubeadp-system
kubectl get job update-service-a -w
kubectl logs $(kubectl get job update-service-a -o jsonpath='{.status.podName}')
kubectl annotate job my-job kubeadp.io/stop=true

# Agent operations
kubectl get agents -n kubeadp-system
kubectl apply -f agent.yaml
kubectl get agent my-agent -o yaml

# CronJob operations
kubectl get cronjobs -n kubeadp-system
kubectl annotate cronjob daily-scan kubeadp.io/trigger=true

# Batch operations with Helm
helm template my-jobs ./chart | kubectl apply -f -
```

---

## Feature Reference

For detailed usage and configuration of each feature, see the [Features](features/index.md) section:

- [Live Agents](features/live-agents.md) — Persistent agents, interactive access, agent vs template jobs
- [Flexible Context System](features/context-system.md) — Text, ConfigMap, Git, Runtime, URL contexts
- [Agent Configuration](features/agent-configuration.md) — All Agent spec fields and configuration reference
- [Agent Templates](features/agent-templates.md) — Reusable blueprints, merge behavior
- [Skills](features/skills.md) — External SKILL.md from Git repos
- [Plugins](features/plugins.md) — OpenCode plugins for deep agent customization
- [CronJob](features/cronjob.md) — Scheduled execution, concurrency policy
- [Concurrency & Quota](features/concurrency-quota.md) — Job limits, rate limiting
- [Persistence & Lifecycle](features/persistence.md) — PVCs, suspend/resume, standby
- [Enterprise](features/enterprise.md) — Proxy, CA certificates, private registry
- [Pod Configuration](features/pod-configuration.md) — Security context, scheduling, system containers
- [OpenTelemetry Observability](features/observability.md) — LLM call traces, token usage, and application-level spans
- [Job Timeout](features/job-timeout.md) — Automatic timeout for long-running jobs
- [Job Stop](features/job-stop.md) — Stop running jobs via annotation
- [Job Cleanup](features/job-cleanup.md) — Automatic cleanup of finished Jobs
- [Agent Share Link](features/share-link.md) — Share terminal access via URL
- [Git Auto-Sync](features/git-auto-sync.md) — Automatic sync with remote Git repositories
- [Multi-AI Support](features/multi-ai.md) — Use different agent images for various AI backends
