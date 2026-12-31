# Architecture & API Design

## System Overview

kubeadp brings Agentic AI capabilities into the Kubernetes ecosystem. By leveraging Kubernetes, it enables AI agents to be deployed as services, run in isolated virtual environments, and integrate with enterprise management and governance frameworks.

### Core Goals

- Use Kubernetes CRDs to define Job and Agent resources
- Use Controller pattern to manage resource lifecycle
- Agents run as persistent Deployments; Jobs run on the worker of their Agent (submitted by the operator)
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
            Agent["Agent Deployment<br/><i>kubeadp-agent run (persistent)</i>"]
            AgentSvc["Agent Service<br/><i>ClusterIP</i>"]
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
    Controller -- "POST /api/v1/jobs" --> AgentSvc
    AgentSvc --> Agent
    API --> etcd
    Agent --> PVC
    Agent --> CM
```

### Component Roles

| Component | Responsibility |
|-----------|----------------|
| **Controller** | Watches Job/Agent/CronJob/AgentSession CRs, creates Deployments/Services/ConfigMaps, submits each Job to the Agent's worker and binds it to that worker job, keeping the two in step |
| **Server** | REST API + embedded React UI. Authenticates callers (Kubernetes token or external OIDC), authorizes every route with a SubjectAccessReview, and acts as the caller |
| **Agent Deployment** | Persistent `kubeadp-agent run`: runs the jobs of its Agent with their worktrees and conversations, supervises its interactive sessions (`AgentSession`), A2A messaging, preview ports (what it hosts: `spec.hosts`) |

### Server Container Pattern

Every Agent runs one image, `spec.kubeadpImage`. Its server container runs `kubeadp-agent` directly from that image; no init container copies binaries. To add your own tools, build an image `FROM` the `kubeadp-agent` image and set it as `spec.kubeadpImage`.

### Image Resolution

| Field | Container | Default |
|-------|-----------|---------|
| `kubeadpImage` | Server container of the Agent | `agent.image` of the Helm chart |

### Job Execution Flow

```mermaid
flowchart LR
    Created["Job Created"] --> Submit["Submit to Agent's<br/>worker over HTTP"]
    Submit --> Started["Worker job started<br/>status.jobId"]
    Started --> Running["Phase: Running"]
    Running --> Done["Phase: Completed / Failed"]
```

### A Job Is One Worker Job

Every Job names the Agent it runs on (`spec.agentRef`, required); the Job and the job on that Agent's worker are bound one to one and share one lifecycle:

- **Identity.** The controller submits the job to the worker over HTTP (the Job UID is the idempotency key); the worker assigns the job id, which the controller stores in `status.jobId` (a `kubectl get jobs.kubeadp.io` column). The controller mirrors the worker's state (status, engine, model, times, branch, commit, diff, todo, usage, result) into `status.worker`.
- **Control.** `spec.actionRequests` carries declarative actions (retry, kill, message, commit, fork, ...). The controller executes each request once, in order, and records the outcome in `status.actions`. The REST API and the UI write the same requests, so `kubectl` and the dashboard behave identically. A fork becomes its own Job when the worker has a job record for it.
- **Deletion.** A finalizer (`kubeadp.io/worker-job`) kills the worker job if it is running and cleans it up; the annotation `kubeadp.io/retain-worker-job: "true"` keeps it.
- **Loss.** If the worker no longer knows the job (for example a pod restart without persistence), the Job fails with worker status `lost`. Enable Agent persistence (`sessions` for the job records, `workspace` for worktrees) to keep jobs across restarts.

See [Job actions](features/job-actions.md) for the full list and the mapping to the worker API.

### Agent Roles and Sessions

`Agent.spec.hosts` selects which workloads the Agent's pod hosts: `jobs`, `sessions`, or both (default: both). Session hosting is configured by `spec.sessions` (A2A, preview ports, instructions, supervisor options). `AgentSession` resources exist on Agents that host `sessions`; each declares the session's project, repository, sandbox and grants, and runs the Agent's engine. See [Agent roles](features/agent-roles.md).

### Control plane: the operator-daemon contract

The controller talks to every `kubeadp-agent` daemon through one typed Go client (`internal/kubeadp`), shared by the controllers and the API server. The control plane is layered: Kubernetes objects hold desired state, the daemon holds live state, and the operator keeps them in agreement.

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
| **AgentTemplate** | Reusable base configuration for Agents | Stable |
| **Project** | Shared repositories, contexts, skills, MCP servers, plugins, instructions, grants and credentials for the runs of attached Agents | Alpha |
| **Team** | Named record of a group of Agents (display name, A2A policy, membership status) | Alpha |
| **AgentSession** | Supervised interactive session on an Agent that hosts sessions | Alpha |
| **KubeadpConfig** | Cluster-scoped system-level configuration (singleton named `cluster`) | Stable |

### Key Design Decisions

#### 1. Job as Primary API

Simple, focused API for single job execution. For batch operations, use Helm/Kustomize to create multiple Jobs.

#### 2. Agent (not KubeadpConfig)

- **Stable**: Independent of project name — won't change even if project renames
- **Semantic**: "Agent = AI + permissions + tools"

#### 3. No Batch/BatchRun

Kubernetes-native approach — use Helm, Kustomize, or other templating tools to create multiple Jobs. Reduces API complexity and leverages existing Kubernetes tooling.

#### 4. Retry Resumes the Same Job

AI jobs are not deterministic functions: a re-run may produce different output and repeat side effects (PRs, file changes). So the platform never retries automatically. A retry is an explicit action: the `retry` action request resumes the **same worker job** (its worktree and conversation) with an optional follow-up prompt, and the Job goes back to Running. To run the work again from scratch, create a new Job (for example the UI's Rerun). For workflows that need automatic retries, use [Argo Workflows](https://argoproj.github.io/argo-workflows/) or [Tekton Pipelines](https://tekton.dev/) around Jobs.

### Resource Hierarchy

```
Job (single job execution)
├── JobSpec
│   ├── description: string                 (the job instruction/prompt)
│   ├── contexts: []ContextItem             (inline context definitions)
│   ├── agentRef: *AgentReference           (Agent reference, same namespace; required and immutable)
│   ├── timeout: *metav1.Duration          (max execution duration, excludes queue time)
│   ├── project, repository, gitRef, model, effort, sandbox, addDirs, plan, printTimeout,
│   │   hindsight, proxy, fromWorktree, fromPatch, maxRuntime   (worker job start options)
│   ├── stallPolicy, grants, skills, mcpServers, instructions, compaction,
│   │   credentials, access                  (run settings for this Job)
│   └── actionRequests: []JobActionRequest (declarative actions, executed once per id)
└── JobExecutionStatus
    ├── observedGeneration: int64
    ├── phase: JobPhase
    ├── agentRef: *AgentReference          (resolved Agent reference)
    ├── queuedAt: *metav1.Time             (when the Job first started to wait for its Agent; stable FIFO queue place while waiting, cleared on admission)
    ├── session: *SessionInfo              (session info, where resolvable)
    ├── jobId: string                      (the worker job this Job is bound to)
    ├── worker: *WorkerJobStatus           (state mirrored from the worker job)
    ├── actions: []JobAction               (history of executed actionRequests)
    ├── startTime: *metav1.Time            (set when Job enters Running phase)
    ├── completionTime: *metav1.Time
    └── conditions: []metav1.Condition

Agent (running AI agent instance — always creates Deployment + Service)
└── AgentSpec
    ├── templateRef: *TemplateReference (AgentTemplate base, with an optional omit list)
    ├── teamRef: TeamReference         (Team membership; required, also with a templateRef)
    ├── profile: string                (brief human-readable summary)
    ├── engine: *AgentEngine           (opencode, antigravity, claude-code; single source of truth)
    ├── engineTerms: *EngineTerms      (Antigravity: dataSharing)
    ├── hosts: []AgentHost             (workloads hosted: jobs and/or sessions; default both)
    ├── projects: []ProjectReference   (Projects the Agent is attached to; required, MinItems 1, no default)
    ├── kubeadpImage: string           (image of the Agent; default from the Helm chart)
    ├── workspaceDir: string           (default: "/workspace")
    ├── port: int32                    (agent API port, default: 4096)
    ├── extraPorts: []ExtraPort        (additional Service/Deployment ports for DinD, VS Code, etc.)
    ├── maxConcurrentJobs: *int32      (limit concurrent Jobs)
    ├── plugins: []PluginSpec          (OpenCode plugins to load)
    ├── config: *runtime.RawExtension  (inline engine config, YAML object)
    ├── configRef: *OpenCodeConfigSource (engine config from ConfigMap/Secret; mutually exclusive with config)
    ├── credentials: []Credential      (engine sign-in and provider keys)
    ├── caBundle: *CABundleConfig      (custom CA certificates for TLS)
    ├── proxy: *ProxyConfig            (HTTP/HTTPS proxy settings)
    ├── imagePullSecrets: []LocalObjectReference  (private registry auth)
    ├── podSpec: *AgentPodSpec
    ├── persistence: *PersistenceConfig  (session/workspace PVCs)
    ├── suspend: bool                  (scale Deployment to 0 replicas)
    ├── standby: *StandbyConfig        (automatic suspend/resume)
    ├── updatePolicy: *UpdatePolicy    (bounds the wait for a rollout)
    ├── quota: *QuotaConfig            (start-rate window and/or provider quota enforcement)
    ├── worker: *WorkerConfig          (daemon configuration: stall policy, GC, default effort, hindsight, A2A)
    ├── compaction: *CompactionConfig  (automatic compaction before a retry)
    ├── sessions: *OrchestratorConfig  (session hosting: A2A, preview, instructions, supervisor)
    └── instructions: *OrchestratorInstructions (global instruction file from a ConfigMap)

AgentTemplate (a type of Agent; an Agent is an instance of it)
└── AgentTemplateSpec
    ├── (shares most fields with AgentSpec)
    └── (except: profile, port, persistence, suspend, standby, templateRef; adds teamRef/projectRef scope)

Project (namespaced bundle of shared run configuration)
└── ProjectSpec
    ├── displayName, description
    ├── repos: []ProjectRepo         (each a Git repo with an optional baseBranch)
    ├── contexts, skills, mcpServers, instructions, grants   (shared by every run of the Project)
    ├── plugins, credentials, externalSecrets
    └── hindsight: *ProjectHindsight  (memory bank, default the Project name)

Team (namespaced record of a group of Agents)
└── TeamSpec
    ├── displayName, description
    └── a2a: *TeamA2A                (declared A2A policy)

AgentSession (supervised interactive session on an Agent that hosts sessions)
└── AgentSessionSpec
    ├── displayName
    ├── agentRef: *AgentReference    (immutable)
    ├── project: string              (required, immutable)
    ├── repository, baseBranch       (repository of the Project and the branch to start from)
    ├── sessionId, remoteName        (conversation of the engine, name in its app)
    ├── repo: *SessionRepo           (clone of 2026.12.1, use repository)
    ├── acceptTerms: *bool           (terms of the engine, mandatory, default true)
    ├── remoteControl: *bool         (default true for claude-code and antigravity)
    ├── claudeArgs
    ├── instructions, sandbox: *bool (default true), grants, contexts, skills, mcpServers
    ├── readinessPollSecs, hangTimeoutSecs, killGraceSecs
    ├── maxCrashes, crashWindowSecs, failedCooldownSecs, suspended
    ├── hindsight, credentials, access
    └── share: *ShareConfig          (shareable terminal link; readOnly by default)

CronJob (scheduled/recurring job execution)
└── CronJobSpec
    ├── schedule: string             (cron expression)
    ├── timeZone: *string            (IANA timezone, default: UTC)
    ├── concurrencyPolicy: string    (Allow/Forbid/Replace, default: Forbid)
    ├── suspend: *bool
    ├── startingDeadlineSeconds: *int64
    ├── maxRetainedJobs: *int32     (default: 10; blocks creation, does not delete)
    ├── skipOnFailure: *bool
    └── jobTemplate: JobTemplateSpec

KubeadpConfig (system configuration, cluster-scoped singleton named "cluster")
└── KubeadpConfigSpec
    ├── clusterDomain: string
    ├── systemImage: *SystemImageConfig
    ├── cleanup: *CleanupConfig
    ├── proxy: *ProxyConfig
    ├── observability: *ObservabilitySpec
    ├── agentDefaults: *AgentDefaults   (cluster-wide Agent defaults)
    ├── workerDefaults: *WorkerDefaults (cluster-wide daemon defaults)
    ├── jobDefaults: *JobDefaults       (cluster-wide Job defaults)
    └── a2a: *A2AConfig                 (A2A mesh settings, incl. audit)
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
    Description   string                  // The job instruction/prompt
    Contexts      []ContextItem           // Inline context definitions
    AgentRef      *AgentReference         // Agent reference (same namespace; required, immutable)
    Timeout       *metav1.Duration        // Max execution duration (from Running phase, excludes queue time)
    Project       string                  // Project the Job runs in (the repository comes from it)
    Repository    string                  // Repository within the Project (multi-repo Projects)
    GitRef        string                  // Git ref (branch/commit/tag) for the worktree
    Model         string                  // Model identifier
    Effort        string                  // Reasoning effort level
    Sandbox       *bool                   // Sandbox execution toggle
    AddDirs       []string                // Additional directories exposed to the job
    Plan          *bool                   // Plan-only mode
    PrintTimeout  *metav1.Duration        // Output print timeout
    Hindsight     *JobHindsight           // Hindsight memory settings
    Proxy         string                  // Job proxy URL
    FromWorktree  string                  // Existing worktree path or job ID to branch from
    FromPatch     *FromPatchSource        // Patch applied before job execution
    MaxRuntime    *metav1.Duration        // Maximum runtime for the worker job
    StallPolicy   *JobStallPolicy         // Stall detection and retry policy
    Grants        *SessionGrants          // Sandbox visibility (env, roPaths, rwPaths)
    Skills        []SkillSource           // Skills for this run
    McpServers    []McpServer             // MCP servers for this run
    Instructions  *RunInstructions        // Additional instruction files for this run
    Compaction    *JobCompaction          // Compaction settings (beforeRetry)
    Credentials   []Credential            // Run credentials (e.g. Git host tokens)
    Access        *AccessSpec             // Kubernetes access for the run's ServiceAccount
    ActionRequests []JobActionRequest     // Declarative actions, executed once per id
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
    MountPath   string            // Path below the run's worktree (empty = content added to the run's prompt; URL goes to .kubeadp/contexts/<name>)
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
    AgentRef           *AgentReference          // Resolved Agent reference
    Session            *SessionInfo             // Session info (where resolvable)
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
    TemplateRef      *AgentTemplateReference // Base AgentTemplate (with optional omit list)
    TeamRef          TeamReference           // Team membership (required, also with a templateRef)
    Profile          string
    Engine           *AgentEngine            // Execution engine (opencode, antigravity, claude-code); single source of truth
    EngineTerms      *EngineTerms            // Antigravity: dataSharing
    Hosts            []AgentHost             // Workloads hosted: jobs and/or sessions (default: both)
    Projects         []ProjectReference      // Projects the Agent is attached to (required; no default)
    KubeadpImage     string                  // Image of the Agent; default from the Helm chart
    WorkspaceDir     string
    Port             int32
    ExtraPorts       []ExtraPort             // Additional Service/Deployment ports
    Plugins          []PluginSpec            // OpenCode plugins to load
    Config           *runtime.RawExtension   // Inline engine config (mutually exclusive with ConfigRef)
    ConfigRef        *OpenCodeConfigSource   // Engine config from ConfigMap/Secret (mutually exclusive with Config)
    Credentials      []Credential            // Engine sign-in and provider keys
    CABundle         *CABundleConfig
    Proxy            *ProxyConfig
    ImagePullSecrets []corev1.LocalObjectReference
    PodSpec          *AgentPodSpec
    MaxConcurrentJobs *int32
    Quota            *QuotaConfig            // Start-rate window and/or provider quota enforcement
    Persistence      *PersistenceConfig
    Suspend          bool
    Standby          *StandbyConfig
    UpdatePolicy     *UpdatePolicy           // Bounds the wait for a rollout
    Worker           *WorkerConfig           // Typed daemon configuration
    Compaction       *CompactionConfig       // Automatic compaction before a retry
    Sessions         *OrchestratorConfig     // Session hosting (A2A, preview, instructions, supervisor)
    Instructions     *OrchestratorInstructions // Global instruction file from a ConfigMap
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
    ContextInit  *InitContainerOverrides // Overrides for the context-init container (copies ConfigMap content)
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
    ExtraVolumeMounts   []corev1.VolumeMount         // Additional volume mounts (agent container)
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

// ShareConfig (on AgentSession.spec.share): shareable terminal link
type ShareConfig struct {
    Enabled    bool          // Enable/disable the share link
    ExpiresAt  *metav1.Time  // Optional expiry time (link invalid after this)
    AllowedIPs []string      // Optional CIDR allowlist (empty = all IPs allowed)
    ReadOnly   *bool         // Keep the shared link read-only (default: true)
}

type ShareStatus struct {
    SecretName string // Name of the Secret containing the share token ({session-name}-share)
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
    Name    string                // Plugin name (e.g., "cc-safety-net" or "@scope/plugin-name")
    Target  string                // "server" (default) or "tui"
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
    AgentDefaults *AgentDefaults     // Cluster-wide Agent defaults
    WorkerDefaults *WorkerDefaults   // Cluster-wide daemon defaults
    JobDefaults   *JobDefaults       // Cluster-wide Job defaults
    A2A           *A2AConfig         // A2A mesh settings (incl. audit)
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
  # System image for internal components (context-init, url-fetch, plugin-init)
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

### Token and Access Matrix

| Caller | Target | Credential | Allowed Endpoints |
|---|---|---|---|
| Controller / kubeadp server | Agent `/api/v1/*` and `/api/v1/a2a/deliver` | That Agent's own `<agent>-kubeadp` `api-token` | All operator routes on that Agent only (`401` for any other Agent's token) |
| Run (session or job) | kubeadp server `POST /api/v1/namespaces/{ns}/jobs` | Run's pod-bound `kubeadp-mesh` ServiceAccount token | Create jobs in its own namespace, impersonating the run SA (`jobs:start` + `create jobs`; restricted options/contexts checked) |
| Run (session or job) | kubeadp server `/api/v1/a2a/v1/{directory,messages,read,audit}` | Agent's pod-bound `kubeadp-mesh` token | A2A mesh routes authorized by `A2APolicy` |
| Run (session or job) | Own Agent HTTP listener (`127.0.0.1`) | None | No route: a run token is not accepted (`401`). Hooks and MCP tools of a run use the Unix delivery socket |
| User / `kubeadp-cli` | kubeadp server `/api/v1/*` | Kubernetes bearer token or OIDC session cookie + CSRF header | Routes authorized by `SubjectAccessReview` |
| Probes | Agent `/healthz`, `/readyz` | None | Liveness and readiness only |

### REST API Endpoints

The full list, with the Kubernetes permission each route needs, is the [REST API Authorization Matrix](security.md#rest-api-authorization-matrix). The main groups:

| Group | Endpoints (under `/api/v1/namespaces/{ns}`) |
|-------|---------------------------------------------|
| Jobs | `jobs`, `jobs/{name}` (get, create, delete), `jobs/{name}/{stop,retry,kill,interrupt,pause,resume,message,compact,fork,revert,unrevert,commit,discard,review,clean}` (declarative actions), `jobs/{name}/{logs,diff,files,cat,todo,events,job-log,report,export,session,permissions}` (reads from the worker), `jobs/{name}/quota-override` |
| CronJobs | `cronjobs`, `cronjobs/{name}` (+ `suspend`, `resume`, `trigger`, `history`) |
| Agents | `agents`, `agents/{name}` (+ `suspend`, `resume`, `update-now`, `terminal`, `quota`, `quota/refresh`, `pods`, `pods/{pod}/logs`) |
| Agent worker | `agents/{name}/worker/{info,capabilities,models,quota,projects,jobs,auth/*,gc,init,jobs/repair}` |
| Sessions | `agentsessions`, `agentsessions/{name}` (+ `start`, `stop`, `restart`, `log`, `message`, `terminal`, `share`) |
| Projects | `projects`, `projects/{name}`, `projects/{name}/repos/{repo}/branches`, `projects/{name}/contexts/{context}` |
| Teams | `teams`, `teams/{group}` (+ `members/{agent}/move`) |
| A2A | `/api/v1/a2a/v1/{directory,audit}`, `a2apolicies`, `a2a/can-message` |
| Access & Roles | `access/roles`, `access/discovery`, `roles`, `clusterroles` |
| Other | `agenttemplates`, `/api/v1/config`, `/api/v1/info`, `/api/v1/namespaces`, `/api/v1/system/logs` |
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
kubectl get jobs.kubeadp.io -A
kubectl get job.kubeadp.io update-service-a -w
kubectl logs -l kubeadp.io/agent=my-agent -c kubeadp-agent   # a job's log is its worker's log
kubectl annotate job.kubeadp.io my-job kubeadp.io/stop=true

# Agent operations
kubectl get agents -A
kubectl apply -f agent.yaml
kubectl get agent my-agent -o yaml

# CronJob operations
kubectl get cronjobs.kubeadp.io -A
kubectl annotate cronjob.kubeadp.io daily-scan kubeadp.io/trigger=true

# Batch operations with Helm
helm template my-jobs ./chart | kubectl apply -f -
```

---

## Feature Reference

For detailed usage and configuration of each feature, see the [Features](features/index.md) section:

- [Live Agents](features/live-agents.md) — Persistent agents, interactive access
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
- [Projects](features/projects.md) — Shared repositories, contexts, skills and credentials for the runs of attached Agents
- [Teams](features/teams.md) — Groups of Agents with a declared A2A policy
- [Session Share Link](features/share-link.md) — Share a session terminal via URL
- [Git Auto-Sync](features/git-auto-sync.md) — Automatic sync with remote Git repositories
- [Multi-AI Support](features/multi-ai.md) — Run different engines (opencode, claude-code, antigravity) on different Agents
