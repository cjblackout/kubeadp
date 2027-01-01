// Copyright Contributors to the kubeadp project

package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// JobPhase represents the current phase of a job
// +kubebuilder:validation:Enum=Pending;Queued;Running;Completed;Failed
type JobPhase string

const (
	// JobPhasePending means the job has not started yet
	JobPhasePending JobPhase = "Pending"
	// JobPhaseQueued means the job is waiting for Agent capacity.
	// This occurs when the Agent has maxConcurrentJobs set and the limit is reached.
	// The job will automatically transition to Running when capacity becomes available.
	JobPhaseQueued JobPhase = "Queued"
	// JobPhaseRunning means the job is currently executing
	JobPhaseRunning JobPhase = "Running"
	// JobPhaseCompleted means the job execution finished (the worker job ended).
	// This indicates the agent completed its work, not necessarily that the job "succeeded".
	// The actual outcome should be determined by examining the agent's output.
	JobPhaseCompleted JobPhase = "Completed"
	// JobPhaseFailed means the job had a failure
	// (e.g. missing Agent, refused by the worker, or lost).
	JobPhaseFailed JobPhase = "Failed"
)

const (
	// ConditionTypeReady is the condition type for Job readiness
	ConditionTypeReady = "Ready"
	// ConditionTypeQueued is the condition type for Job queuing
	ConditionTypeQueued = "Queued"
	// ConditionTypeStopped is the condition type for Job stop
	ConditionTypeStopped = "Stopped"
	// ConditionTypeSucceeded is the standard condition type for execution outcome
	ConditionTypeSucceeded = "Succeeded"
	// ConditionTypeWorkerReachable indicates whether the worker API was reachable
	ConditionTypeWorkerReachable = "WorkerReachable"
	// ConditionTypeConfigValid indicates whether the configuration is valid
	ConditionTypeConfigValid = "ConfigValid"
	// ConditionTypeActionQueued is True while an action that starts execution on a finished Job (a
	// retry) waits for the Agent: for a free slot (maxConcurrentJobs), quota, a ready server or a
	// free worker slot (the worker's max_parallel). The action stays in spec.actionRequests, is not
	// in status.actions yet and runs, in the order it was requested, once the Agent admits it.
	ConditionTypeActionQueued = "ActionQueued"
	// ConditionTypeAgentAvailable is True while the Job's referenced Agent resolves, and False
	// while it is missing. Its LastTransitionTime anchors the "missing since" window for the
	// AgentNotFound failure (see job_sync.go); it is a dedicated condition precisely because the
	// Ready condition may have been False earlier for an unrelated reason, and CreationTimestamp
	// reflects the Job's creation, not the first observation of the missing Agent.
	ConditionTypeAgentAvailable = "AgentAvailable"

	// ReasonActionWaitingForCapacity: the Agent runs maxConcurrentJobs Jobs, or older waiting Jobs go first.
	ReasonActionWaitingForCapacity = "WaitingForCapacity"
	// ReasonActionWaitingForQuota: the Agent's start quota (quota.maxJobStarts) is used up.
	ReasonActionWaitingForQuota = "WaitingForQuota"
	// ReasonActionWaitingForAgent: the Agent is suspended or its server is not ready.
	ReasonActionWaitingForAgent = "WaitingForAgent"
	// ReasonActionWaitingForWorker: the worker refused the start because its own max_parallel is reached.
	ReasonActionWaitingForWorker = "WaitingForWorker"

	// ReasonAgentError is the reason for Agent errors
	ReasonAgentError = "AgentError"
	// ReasonAgentNotFound is the reason when the Job's referenced Agent no longer exists
	ReasonAgentNotFound = "AgentNotFound"
	// ReasonAgentRequired is the reason when a Job names no Agent
	ReasonAgentRequired = "AgentRequired"
	// ReasonProjectNotAttached is the reason when a Job names a Project the Agent
	// is not attached to
	ReasonProjectNotAttached = "ProjectNotAttached"
	// ReasonRepositoryRequired is the reason when a Job names no repository and
	// its Project does not have exactly one repository
	ReasonRepositoryRequired = "RepositoryRequired"
	// ReasonAgentDoesNotHostJobs is the reason when a Job targets an Agent that does not host jobs.
	ReasonAgentDoesNotHostJobs = "AgentDoesNotHostJobs"
	// ReasonAgentAtCapacity is the reason for Agent capacity limit
	ReasonAgentAtCapacity = "AgentAtCapacity"
	// ReasonQuotaExceeded is the reason for Agent quota limit
	ReasonQuotaExceeded = "QuotaExceeded"
	// ReasonContextError is the reason for Context errors
	ReasonContextError = "ContextError"
	// ReasonUserStopped is the reason for user-initiated stop
	ReasonUserStopped = "UserStopped"
	// ReasonNoLimits is the reason for no limits configured
	ReasonNoLimits = "NoLimits"
	// ReasonCapacityAvailable is the reason for capacity availability
	ReasonCapacityAvailable = "CapacityAvailable"
	// ReasonPermissionRequired is the reason when agent needs permission approval
	ReasonPermissionRequired = "PermissionRequired"
	// ReasonQuestionAsked is the reason when agent asks a question
	ReasonQuestionAsked = "QuestionAsked"
	// ReasonAgentSuspended is the reason when agent is suspended (scaled to 0)
	ReasonAgentSuspended = "AgentSuspended"
	// ReasonAgentServerNotReady is the reason when agent server is not yet ready
	ReasonAgentServerNotReady = "AgentServerNotReady"
	// ReasonUpdatePending is the reason when the agent holds a pod-template
	// update while jobs run; new jobs stay queued until it is applied
	ReasonUpdatePending = "UpdatePending"
	// ReasonAgentSandboxNotReady is the reason when the sandbox of the agent
	// cannot start; jobs stay queued until it can
	ReasonAgentSandboxNotReady = "AgentSandboxNotReady"
	// ReasonTimeout is the reason when a job is stopped due to exceeding its timeout
	ReasonTimeout = "Timeout"

	// The reasons below are condition reasons, which the API server only accepts as
	// CamelCase-like tokens (^[A-Za-z]([A-Za-z0-9_,:]*[A-Za-z0-9_])?$): a worker status such
	// as "quota-exhausted" must never be used as a reason verbatim, the write is rejected.

	// ReasonJobFailed is set when the worker job status is failed
	ReasonJobFailed = "Failed"
	// ReasonJobIncomplete is set when the worker job status is incomplete
	ReasonJobIncomplete = "Incomplete"
	// ReasonJobQuotaExhausted is set when the worker job status is quota-exhausted
	ReasonJobQuotaExhausted = "QuotaExhausted"
	// ReasonJobKilled is set when the worker job was killed
	ReasonJobKilled = "Killed"
	// ReasonJobSelfTerminated is set when the worker job self-terminated
	ReasonJobSelfTerminated = "SelfTerminated"
	// ReasonJobLost is set when the worker job record was lost on the worker
	ReasonJobLost = "Lost"
	// ReasonJobStalled is set when a Job was aborted after exhausting its
	// stallPolicy retries: the worker reported the job process alive but
	// idle (with no busy child) across the configured threshold.
	ReasonJobStalled = "JobStalled"
	// ReasonJobResumed is set when a Job that ended self-terminated (or was
	// given up as lost) is reopened because the worker runs its job again after
	// a restart of the agent. The first startTime, the timeout and the stall
	// state are kept; only the worker-side start is renewed.
	ReasonJobResumed = "JobResumed"
	// ReasonJobPaused is set while the worker job is paused: the slot is freed
	// and the Job waits for a resume, with held messages intact.
	ReasonJobPaused = "JobPaused"
	// ReasonJobInterrupted is set when the worker's running turn was interrupted:
	// the Job stays Running and holds its slot, waiting for a message or a retry.
	ReasonJobInterrupted = "JobInterrupted"

	// ReasonSubmitFailed is set when the worker did not accept the job
	ReasonSubmitFailed = "SubmitFailed"
	// ReasonWorkerUnreachable is set when the worker API cannot be reached
	ReasonWorkerUnreachable = "WorkerUnreachable"
	// ConditionTypeJobLost indicates that the worker job record was lost
	ConditionTypeJobLost = "JobLost"
	// ConditionTypeWorkerSyncStale indicates that the mirrored worker state is stale or unverified.
	ConditionTypeWorkerSyncStale = "WorkerSyncStale"
	// ConditionTypeJobStalled indicates that stall recovery is active for a
	// Running Job (waiting on backoff, restarting, or recovered from a stall).
	// It is cleared when stallPolicy is disabled or the Job leaves Running.
	ConditionTypeJobStalled = "JobStalled"
	// ConditionTypeReconcileError indicates that the controller hit an unexpected error or panic while reconciling.
	ConditionTypeReconcileError = "ReconcileError"

	// ReasonWorkerSyncStale is the CamelCase reason when worker sync is stale.
	ReasonWorkerSyncStale = "WorkerSyncStale"
	// ReasonWorkerSyncFresh is the CamelCase reason when worker sync is fresh.
	ReasonWorkerSyncFresh = "WorkerSyncFresh"
	// ReasonLivenessUnverified is the CamelCase reason when running liveness is unverified.
	ReasonLivenessUnverified = "LivenessUnverified"
	// ReasonReconcileError is the CamelCase reason for a reconcile error.
	ReasonReconcileError = "ReconcileError"
	// ReasonReconcilePanic is the CamelCase reason when Reconcile recovered from a panic.
	ReasonReconcilePanic = "ReconcilePanic"
	// ConditionTypeInstructionsLoaded reports the state of the worker's global
	// instructions file. True when the worker loaded it; False with reason
	// NotConfigured (informational, no event) or Missing (configured but not
	// readable, with a Warning event).
	ConditionTypeInstructionsLoaded = "InstructionsLoaded"
	// ReasonInstructionsNotConfigured is the reason when no global instructions are configured.
	ReasonInstructionsNotConfigured = "NotConfigured"
	// ReasonInstructionsMissing is the reason when instructions are configured but unreadable/missing.
	ReasonInstructionsMissing = "Missing"
	// ReasonInstructionsLoaded is the reason when the worker loaded its global instructions.
	ReasonInstructionsLoaded = "Loaded"
	// ReasonInstructionsExceedLimit is the reason when global instructions were loaded
	// and exceed the engine's per-file limit (nothing is lost; the agent handles splitting).
	ReasonInstructionsExceedLimit = "ExceedLimit"
	// ConditionTypeSandboxReady reports whether the sandbox every job and session
	// runs in can start in the Pod of the Agent.
	ConditionTypeSandboxReady = "SandboxReady"
	// ReasonSandboxProbePassed is the reason when the sandbox can start.
	ReasonSandboxProbePassed = "ProbePassed"
	// ReasonSandboxProbeFailed is the reason when the sandbox cannot start.
	ReasonSandboxProbeFailed = "ProbeFailed"
	// ConditionTypeEngineSetupRequired reports whether the engine requires
	// administrator action (such as declaring terms acceptance) before a session
	// or job can start. Written only when the agent program reports engine_setup.
	ConditionTypeEngineSetupRequired = "EngineSetupRequired"
	// ReasonEngineSetupReady is the reason when the engine setup is ready.
	ReasonEngineSetupReady = "Ready"
	// ReasonEngineSetupRequired is the reason when the engine requires setup before starting.
	ReasonEngineSetupRequired = "SetupRequired"
	// ReasonEngineSetupBlocked is the reason when the engine is blocked on an unknown setup screen.
	ReasonEngineSetupBlocked = "SetupBlocked"
	// ConditionTypeMountsVisible reports volume mounts or environment variables
	// a job cannot see: mounted under the sandbox /tmp or under the server HOME
	// without being covered by spec.grants.roPaths / env of the Job, Session
	// or Project.
	ConditionTypeMountsVisible = "MountsVisible"
	// ReasonMountsVisibleInvisible is the reason when files/env a job is expected
	// to use are not visible inside the job sandbox.
	ReasonMountsVisibleInvisible = "Invisible"
	// ReasonMountsVisible is the reason when all mounted files and environment
	// variables are visible inside the job sandbox.
	ReasonMountsVisible = "Visible"
	// ConditionTypeStorageBounded reports whether the Agent's persistent
	// storage (sessions and workspace volumes) stays within the size requested
	// on their claims. True when both volumes are within their requested size;
	// False with reason StorageExceeded plus a Warning event when the used
	// space of either volume exceeds its requested size; Unknown when the
	// worker does not report storage usage yet (older daemon version).
	ConditionTypeStorageBounded = "StorageBounded"
	// ReasonStorageBounded is the reason when both volumes are within their
	// requested size.
	ReasonStorageBounded = "Bounded"
	// ReasonStorageExceeded is the reason when the used space of a volume
	// exceeds its requested size.
	ReasonStorageExceeded = "StorageExceeded"
	// ConditionTypeMemoryReady reports whether Hindsight memory saves are
	// succeeding. True when the last save succeeded; False with reason
	// SavesFailing when saves have been failing for more than 10 minutes.
	ConditionTypeMemoryReady = "MemoryReady"
	// ReasonMemoryReady is the reason when memory saves are succeeding.
	ReasonMemoryReady = "Ready"
	// ReasonMemorySavesFailing is the reason when memory saves have been
	// failing for more than 10 minutes.
	ReasonMemorySavesFailing = "SavesFailing"
	// AnnotationProjectFallback is the annotation fallback key for project
	AnnotationProjectFallback = "kubeadp.io/project"
	// WorkerJobFinalizer keeps the Job until its worker job has been cleaned up.
	WorkerJobFinalizer = "kubeadp.io/worker-job"
	// AnnotationRetainWorkerJob ("true") keeps the worker job when the Job is deleted.
	AnnotationRetainWorkerJob = "kubeadp.io/retain-worker-job"
	// LabelForkedFrom names the Job a forked Job was created from.
	LabelForkedFrom = "kubeadp.io/forked-from"

	// LabelReviewedFrom names the Job a review Job reviews.
	LabelReviewedFrom = "kubeadp.io/reviewed-from"

	// AnnotationRetryNonce is the annotation key to trigger a declarative retry
	AnnotationRetryNonce = "kubeadp.io/retry"
	// AnnotationRetryPrompt is the optional follow-up prompt for a retry annotation
	AnnotationRetryPrompt = "kubeadp.io/retry-prompt"
	// AnnotationRetryCompact is the optional compaction flag for a retry
	// annotation. Valid values are "true" and "false"; any other value is
	// refused with an event. Unset means the effective default applies.
	AnnotationRetryCompact = "kubeadp.io/retry-compact"

	// ConditionTypeQuotaWarning is True while a Job is held because an enforcement
	// of Warn would have been denied by provider quota. The Job stays in phase
	// Pending with reason HeldForQuota until a user overrides it or re-applies it.
	ConditionTypeQuotaWarning = "QuotaWarning"
	// ConditionTypeQuotaDenied is True when provider quota refused a Job start
	// under enforcement of Strict.
	ConditionTypeQuotaDenied = "QuotaDenied"
	// ReasonHeldForQuota is the reason for a Job held by enforcement of Warn.
	ReasonHeldForQuota = "HeldForQuota"
	// ReasonProviderQuotaDenied is the reason for a Job refused by enforcement of Strict.
	ReasonProviderQuotaDenied = "ProviderQuotaDenied"
	// ReasonQuotaUnreadable is the reason for a Job held because the provider
	// quota cannot be read (no reading at all or the newest reading is stale).
	ReasonQuotaUnreadable = "QuotaUnreadable"

	// AnnotationQuotaAudit records the would-deny reason on a Job that was admitted
	// under enforcement of Audit.
	AnnotationQuotaAudit = "kubeadp.io/quota-audit"
	// AnnotationQuotaOverride ("true") releases a held Job in Warn mode only.
	AnnotationQuotaOverride = "kubeadp.io/quota-override"
	// LabelQuotaWarning names the window that triggered a Warn hold.
	LabelQuotaWarning = "kubeadp.io/quota-warning"
	// LabelQuotaWarningUnreadable is the LabelQuotaWarning value when the hold
	// is caused by an unreadable provider quota (no window is violated).
	LabelQuotaWarningUnreadable = "quota-unreadable"

	// AnnotationTrackerTask identifies the external task-tracker task bound to this Job.
	AnnotationTrackerTask = "kubeadp.io/tracker-task"
	// AnnotationTrackerURL is the HTTP(S) URL of the external task-tracker task.
	AnnotationTrackerURL = "kubeadp.io/tracker-url"
	// AnnotationTrackerReported records the last Job state reported back to the tracker.
	AnnotationTrackerReported = "kubeadp.io/tracker-reported"
)

// +genclient
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope="Namespaced",shortName=kj
// +kubebuilder:printcolumn:JSONPath=`.status.phase`,name="Phase",type=string
// +kubebuilder:printcolumn:JSONPath=`.status.agentRef.name`,name="Agent",type=string
// +kubebuilder:printcolumn:JSONPath=`.status.jobId`,name="Job ID",type=string
// +kubebuilder:printcolumn:JSONPath=`.status.worker.status`,name="Worker",type=string
// +kubebuilder:printcolumn:JSONPath=`.metadata.creationTimestamp`,name="Age",type=date

// Job represents a single job execution.
// Job is the primary API for users who want to execute AI-powered jobs.
type Job struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// Spec defines the desired state of Job
	// The rules live here and not on JobSpec, because the job template of a
	// CronJob uses the same type and stays editable.
	// +kubebuilder:validation:XValidation:rule="has(self.agentRef)",message="agentRef is required: a job runs on an Agent"
	// +kubebuilder:validation:XValidation:rule="has(oldSelf.agentRef) == has(self.agentRef)",message="agentRef cannot be added or removed on an existing job"
	// +kubebuilder:validation:XValidation:rule="!has(self.agentRef) || !has(oldSelf.agentRef) || self.agentRef == oldSelf.agentRef",message="agentRef is immutable"
	// +kubebuilder:validation:XValidation:rule="has(self.project)",message="project is required: a job runs in a Project"
	// +kubebuilder:validation:XValidation:rule="has(oldSelf.project) == has(self.project)",message="project cannot be added or removed on an existing job"
	// +kubebuilder:validation:XValidation:rule="!has(self.project) || !has(oldSelf.project) || self.project == oldSelf.project",message="project is immutable"
	// +kubebuilder:validation:XValidation:rule="has(self.model) && size(self.model) > 0",message="model is required: a job names its model"
	Spec JobSpec `json:"spec"`

	// Status represents the current status of the Job
	// +optional
	Status JobExecutionStatus `json:"status,omitempty"`
}

// AgentReference specifies which Agent to use for job execution.
// The Agent must be in the same namespace as the Job.
type AgentReference struct {
	// Name of the Agent.
	// +required
	Name string `json:"name"`
}

// JobHindsight specifies Hindsight memory configuration for a single job run.
type JobHindsight struct {
	// Enabled toggles Hindsight memory for this job run.
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Query specifies a custom query to prime Hindsight context.
	// +optional
	Query string `json:"query,omitempty"`

	// TurnSync specifies whether per-turn Hindsight recall/retain is enabled (off by default).
	// +optional
	TurnSync *bool `json:"turnSync,omitempty"`
}

// FromPatchSource specifies a patch source to apply before job execution.
// Exactly one of configMapKeyRef or text must be specified.
//
// +kubebuilder:validation:XValidation:rule="(has(self.configMapKeyRef) && !has(self.text)) || (!has(self.configMapKeyRef) && has(self.text) && size(self.text) > 0)",message="exactly one of configMapKeyRef or non-empty text must be specified"
type FromPatchSource struct {
	// ConfigMapKeyRef selects a key of a ConfigMap containing the patch content.
	// +optional
	ConfigMapKeyRef *corev1.ConfigMapKeySelector `json:"configMapKeyRef,omitempty"`

	// Text contains the patch content directly inline.
	// +optional
	Text string `json:"text,omitempty"`
}

// JobSpec defines the Job configuration.
// A Job runs as a job on the worker of the Agent named in agentRef.
// Note: Engine is NOT configurable on Job (engine is an Agent / AgentTemplate property only).
type JobSpec struct {
	// DisplayName is a human readable name, shown in the console and CLI. It is
	// independent of the object Name: it may be changed at any time without
	// restarting or renaming the Job. When a Job is created through the server
	// with a display name but no explicit name, the server derives the object
	// Name from the display name.
	// +optional
	// +kubebuilder:validation:MaxLength=128
	// +kubebuilder:validation:Pattern=`^[^\p{Cc}]*$`
	DisplayName string `json:"displayName,omitempty"`
	// Description is the job instruction/prompt.
	// This is the primary way to tell the agent what to do.
	//
	// Example:
	//   description: "Update all dependencies and create a PR"
	// +optional
	Description *string `json:"description,omitempty"`

	// Contexts provides additional context for the job.
	// A context with a mountPath becomes a file or directory of the job's worktree (mountPath is
	// relative to it); a context without one is added to the instructions of the job. The contexts of
	// the Agent apply in addition. A Secret named by a context must be one the Agent uses itself. A
	// context that cannot be resolved fails the Job with reason ContextError.
	//
	// Example:
	//   contexts:
	//     - type: Text
	//       text: "Always use conventional commits"
	//     - type: Git
	//       mountPath: vendor/repo
	//       git:
	//         repository: https://github.com/org/repo
	//         ref: main
	// +optional
	Contexts []ContextItem `json:"contexts,omitempty"`

	// AgentRef references a running Agent in the same namespace.
	// It is required for a new Job and immutable: a Job stays bound to the Agent that ran it
	// (it matters most for attached jobs, whose lifecycle follows that Agent).
	// +optional
	AgentRef *AgentReference `json:"agentRef,omitempty"`

	// Timeout specifies the maximum duration for job execution (maps to max_runtime).
	// The timeout clock starts when the Job enters the Running phase (status.startTime),
	// not when the Job is created. Queue time (Pending/Queued phases) is excluded.
	//
	// If the Job is still running after this duration, the controller stops it
	// on the worker. The Job transitions to Completed with
	// condition Stopped, reason "Timeout".
	//
	// If not set, the Job runs indefinitely (no timeout).
	//
	// Example: "30m", "1h", "2h30m"
	// +optional
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Pattern=`^(|[0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$`
	Timeout *metav1.Duration `json:"timeout,omitempty"`

	// Project names the Project this Job belongs to. The Project must be attached to the
	// Agent named in agentRef, otherwise the Job fails with condition reason ProjectNotAttached.
	// Maps to POST /api/v1/jobs project field.
	// +optional
	Project string `json:"project,omitempty"`

	// Repository names one repository of the Project this Job runs on. When empty, the
	// Project must have exactly one repository, otherwise the Job fails with condition reason
	// RepositoryRequired.
	// +optional
	Repository string `json:"repository,omitempty"`

	// GitRef specifies the git ref (branch, tag, commit) to checkout for the job.
	// Maps to POST /api/v1/jobs git_ref.
	// +optional
	GitRef string `json:"gitRef,omitempty"`

	// Model specifies the LLM model to use for this job execution. A Job must name one.
	// Maps to POST /api/v1/jobs model.
	// +optional
	Model string `json:"model,omitempty"`

	// Effort specifies the reasoning effort level (e.g. low, medium, high, max).
	// Maps to POST /api/v1/jobs effort.
	// +kubebuilder:validation:Enum=low;medium;high;max
	// +optional
	Effort string `json:"effort,omitempty"`

	// Sandbox adds the sandbox of the engine inside the one of kubeadp, which is always on.
	// Maps to POST /api/v1/jobs sandbox.
	// +optional
	Sandbox *bool `json:"sandbox,omitempty"`

	// AddDirs specifies additional directories to make available in the job worktree.
	// Maps to POST /api/v1/jobs add_dirs.
	// +kubebuilder:validation:MaxItems=32
	// +optional
	AddDirs []string `json:"addDirs,omitempty"`

	// Plan specifies whether the agent should run in plan-only mode.
	// Maps to POST /api/v1/jobs plan.
	// +optional
	Plan *bool `json:"plan,omitempty"`

	// PrintTimeout specifies the timeout for printing job output.
	// Maps to POST /api/v1/jobs print_timeout.
	// +optional
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Pattern=`^(|[0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$`
	PrintTimeout *metav1.Duration `json:"printTimeout,omitempty"`

	// Hindsight specifies Hindsight memory parameters for this job.
	// Maps to POST /api/v1/jobs hindsight, hindsight_query.
	// +optional
	Hindsight *JobHindsight `json:"hindsight,omitempty"`

	// Proxy specifies an explicit HTTP proxy URL for this job.
	// Maps to POST /api/v1/jobs proxy.
	// +kubebuilder:validation:MaxLength=512
	// +optional
	Proxy string `json:"proxy,omitempty"`

	// FromWorktree specifies an existing worktree path or job ID to branch from.
	// Maps to POST /api/v1/jobs from_worktree.
	// +kubebuilder:validation:MaxLength=512
	// +optional
	FromWorktree string `json:"fromWorktree,omitempty"`

	// FromPatch specifies a patch to apply to the repository before the job runs.
	// Maps to POST /api/v1/jobs from_patch_content.
	// +optional
	FromPatch *FromPatchSource `json:"fromPatch,omitempty"`

	// MaxRuntime specifies the maximum runtime for the worker job (maps to max_runtime).
	// If set, takes precedence over Timeout for the worker's max_runtime parameter.
	// +optional
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Pattern=`^(|[0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$`
	MaxRuntime *metav1.Duration `json:"maxRuntime,omitempty"`

	// ActionRequests is an append-only list of declarative lifecycle/git actions
	// to execute on the worker job. Each request is executed once per unique ID.
	// +kubebuilder:validation:MaxItems=100
	// +optional
	ActionRequests []JobActionRequest `json:"actionRequests,omitempty"`

	// StallPolicy configures how the controller reacts when a Running Job is
	// stalled (its worker reports the job process alive but idle with no busy
	// child for longer than threshold). When enabled (default), the controller
	// stops the run and retries the same worker job with a short follow-up
	// prompt that keeps the worktree and conversation, backing off between
	// attempts; after maxRetries stalls the Job is aborted and ends Failed
	// with reason JobStalled.
	//
	// Precedence: Job.spec.stallPolicy > Agent/Template worker config
	// (workerDefaults.stallPolicy) > KubeadpConfig (workerDefaults.stallPolicy)
	// > built-in defaults.
	//
	// When disabled, the controller only reports the stall (WorkerSyncStale
	// condition + Warning event) exactly as today.
	// +optional
	StallPolicy *StallPolicy `json:"stallPolicy,omitempty"`

	// Grants re-expose selected resources (env, roPaths, rwPaths) to a sandboxed Job.
	// +optional
	Grants *SessionGrants `json:"grants,omitempty"`

	// Skills configures external skills for this Job.
	// +optional
	Skills []SkillSource `json:"skills,omitempty"`

	// MCPServers configures MCP servers for this Job.
	// +optional
	// +listType=map
	// +listMapKey=name
	MCPServers []MCPServerSpec `json:"mcpServers,omitempty"`

	// Instructions selects a ConfigMap key holding instructions for this Job,
	// appended after Agent and Project instructions.
	// +optional
	Instructions *corev1.ConfigMapKeySelector `json:"instructions,omitempty"`

	// Compaction configures compaction for this Job only. It only carries beforeRetry
	// and overrides the value of the Agent for this Job; a field that is not set
	// follows the Agent. A CronJob reaches it through spec.jobTemplate.spec.compaction.
	// +optional
	Compaction *JobCompaction `json:"compaction,omitempty"`

	// Credentials attach Secrets of the namespace to this Job only, over the
	// daemon's private per-run directory. They are never mounted into the Agent
	// pod, stored in the state database, or written to logs.
	// +optional
	// +kubebuilder:validation:MaxItems=12
	Credentials []Credential `json:"credentials,omitempty"`

	// Access declares the Kubernetes access granted to this Job's own
	// ServiceAccount. The accessed role bindings must exist before the Job
	// starts. The referenced Agent's access is not inherited.
	// +optional
	Access *AccessSpec `json:"access,omitempty"`
}

// StallPolicy governs the controller's retry-with-backoff-then-abort reaction
// to a stalled job. A nil/absent StallPolicy means "use the default" at every
// level (Job, Agent, config); to explicitly disable the behaviour set
// enabled: false.
type StallPolicy struct {
	// Enabled toggles automated stall recovery. Defaults to true. When false
	// the controller only flags the stall (WorkerSyncStale condition +
	// Warning event) and never touches the worker job.
	// +optional
	// +kubebuilder:validation:Type=boolean
	Enabled *bool `json:"enabled,omitempty"`

	// Threshold is how long a job must be idle (with no busy child process)
	// before it is considered stalled. Defaults to 20m.
	// +optional
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$`
	Threshold *metav1.Duration `json:"threshold,omitempty"`

	// MaxRetries is how many times a stalled job is retried before it is
	// aborted (Failed, reason JobStalled). Defaults to 2.
	// +optional
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=10
	MaxRetries *int32 `json:"maxRetries,omitempty"`

	// Backoff is the initial delay between detecting a stall and acting on it
	// (stopping the run and retrying). Each further stall doubles the delay up
	// to BackoffMax. Defaults to 1m.
	// +optional
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$`
	Backoff *metav1.Duration `json:"backoff,omitempty"`

	// BackoffMax caps the backoff delay between stall actions. Defaults to 10m.
	// +optional
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Pattern=`^([0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$`
	BackoffMax *metav1.Duration `json:"backoffMax,omitempty"`
}

// SessionInfo contains information about the OpenCode session associated with a Job.
// This enables correlation between Kubernetes Jobs and OpenCode conversation sessions.
type SessionInfo struct {
	// ID is the OpenCode session ID (e.g., "ses_ff34a1b2...").
	// +optional
	ID string `json:"id,omitempty"`

	// Title is the session title used when creating the session.
	// Format: "kubeadp/<namespace>/<job-name>"
	// +optional
	Title string `json:"title,omitempty"`

	// Summary is populated when the Job completes with session statistics.
	// +optional
	Summary *SessionSummary `json:"summary,omitempty"`
}

// SessionSummary contains aggregated statistics from an OpenCode session.
type SessionSummary struct {
	// MessageCount is the total number of messages in the session.
	// +optional
	MessageCount int32 `json:"messageCount,omitempty"`

	// TokenUsage is the total token consumption.
	// +optional
	TokenUsage *TokenUsage `json:"tokenUsage,omitempty"`

	// Cost is the total estimated cost in USD (as string for precision).
	// +optional
	Cost string `json:"cost,omitempty"`

	// FilesChanged is the number of files modified during the session.
	// +optional
	FilesChanged int32 `json:"filesChanged,omitempty"`

	// Additions is the total lines added.
	// +optional
	Additions int32 `json:"additions,omitempty"`

	// Deletions is the total lines deleted.
	// +optional
	Deletions int32 `json:"deletions,omitempty"`
}

// TokenUsage contains token consumption details.
type TokenUsage struct {
	// Input tokens consumed.
	// +optional
	Input int64 `json:"input,omitempty"`

	// Output tokens generated.
	// +optional
	Output int64 `json:"output,omitempty"`

	// Reasoning tokens used (for models that support reasoning).
	// +optional
	Reasoning int64 `json:"reasoning,omitempty"`

	// Cache tokens (cache hits).
	// +optional
	Cache int64 `json:"cache,omitempty"`
}

// DiffStat represents summary diff statistics from a completed job.
type DiffStat struct {
	// Files modified count.
	// +optional
	Files int32 `json:"files,omitempty"`

	// Additions line count.
	// +optional
	Additions int32 `json:"additions,omitempty"`

	// Deletions line count.
	// +optional
	Deletions int32 `json:"deletions,omitempty"`
}

// TodoItemStatus represents a todo item returned from the running agent.
type TodoItemStatus struct {
	// Content of the todo item.
	Content string `json:"content"`

	// Status of the todo item (e.g. pending, in_progress, done).
	// +optional
	Status string `json:"status,omitempty"`
}

// JobActionRequest represents a declarative action to execute on a Job's worker job.
type JobActionRequest struct {
	// ID is a unique identifier for this action request (e.g. UUID or nonce).
	// The controller executes each ID at most once.
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=128
	ID string `json:"id"`

	// Type is the action to perform on the worker job.
	// +kubebuilder:validation:Enum=retry;kill;interrupt;pause;resume;message;compact;fork;revert;unrevert;commit;discard;review;clean
	Type string `json:"type"`

	// Prompt is an optional prompt or message (used by retry, resume, message, fork, commit, revert).
	// For revert it is kept as a fallback for manifests that predate the commit field and is
	// deprecated there.
	// +optional
	Prompt string `json:"prompt,omitempty"`

	// Hindsight toggles hindsight for a retry (on|off). off disables hindsight even if the
	// worker has it enabled.
	// +kubebuilder:validation:Enum=on;off
	// +optional
	Hindsight string `json:"hindsight,omitempty"`

	// Compact controls whether a retry compacts the conversation before it starts.
	// Only used by the retry action: unset follows the rule (the effective
	// compaction.beforeRetry), false starts the retry without a compaction.
	// +optional
	Compact *bool `json:"compact,omitempty"`

	// HindsightQuery is a hindsight search query for a retry.
	// +kubebuilder:validation:MaxLength=2000
	// +optional
	HindsightQuery string `json:"hindsightQuery,omitempty"`

	// HindsightTurnSync controls whether a retry stores its turns as they end.
	// +optional
	HindsightTurnSync *bool `json:"hindsightTurnSync,omitempty"`

	// Force forces a clean even when the worker job is still running.
	// +optional
	Force bool `json:"force,omitempty"`

	// PurgeLog also purges the worker job's log on clean.
	// +optional
	PurgeLog bool `json:"purgeLog,omitempty"`

	// Commit is the checkpoint to revert to. Empty reverts to the latest committed
	// checkpoint and is the same as the unrevert action.
	// +kubebuilder:validation:MaxLength=2000
	// +optional
	Commit string `json:"commit,omitempty"`

	// Only restricts commit to these file paths.
	// +optional
	Only []string `json:"only,omitempty"`

	// Exclude excludes these file paths from commit.
	// +optional
	Exclude []string `json:"exclude,omitempty"`

	// Files specifies file paths for discard.
	// +optional
	Files []string `json:"files,omitempty"`

	// Model optionally overrides the model for retry or review.
	// +optional
	Model string `json:"model,omitempty"`

	// By records the identity that requested this action.
	// +optional
	By string `json:"by,omitempty"`
}

// JobAction records an administrative action performed on a job.
type JobAction struct {
	// ID is the unique identifier from the JobActionRequest.
	// +optional
	ID string `json:"id,omitempty"`

	// Type of action (e.g. retry, kill, commit, discard, review, interrupt, pause).
	Type string `json:"type"`

	// By indicates the identity that initiated the action.
	// +optional
	By string `json:"by,omitempty"`

	// Time when the action was executed.
	Time metav1.Time `json:"time"`

	// Result summary of the action.
	// +optional
	Result string `json:"result,omitempty"`

	// Error message if the action failed.
	// +optional
	Error string `json:"error,omitempty"`
}

// WorkerJobLiveness summarizes the worker's liveness evidence for a running job.
type WorkerJobLiveness struct {
	// PIDAlive reports whether the worker process is alive, when known.
	// +optional
	PIDAlive *bool `json:"pidAlive,omitempty"`

	// PIDStartTimeMatch reports whether the process start time matches the recorded job.
	// +optional
	PIDStartTimeMatch *bool `json:"pidStartTimeMatch,omitempty"`

	// LastActivityAt is the last time the worker observed activity for the job.
	// +optional
	LastActivityAt *metav1.Time `json:"lastActivityAt,omitempty"`

	// HasBusyChild reports whether the worker observed at least one live
	// (non-zombie) descendant process of the job process at the sample time.
	// A job with a busy child is never considered stalled even when idle:
	// the child is the evidence of ongoing work. Nil means the worker could
	// not assess children (e.g. /proc unavailable) -- then stall detection
	// falls back to the idle-time rule and treats the job conservatively.
	// +optional
	HasBusyChild *bool `json:"hasBusyChild,omitempty"`

	// ChildCount is the number of live (non-zombie) descendant processes
	// observed at the sample time, when known.
	// +optional
	ChildCount *int32 `json:"childCount,omitempty"`

	// Compacting is true while the worker compacts the conversation before a retry
	// starts. The Job is running and holds its slot, but has no process yet.
	// +optional
	Compacting bool `json:"compacting,omitempty"`
}

// WorkerJobStatus reflects the live state mirrored from the kubeadp-agent worker job.
type WorkerJobStatus struct {
	// Status of the job on the worker daemon. It is unset until the controller has heard from the
	// worker (a status written before that would be rejected by the enum below and block every
	// later status update of the Job).
	// +optional
	// +kubebuilder:validation:Enum=running;waiting;paused;interrupted;done;failed;self-terminated;killed;incomplete;quota-exhausted;lost
	Status string `json:"status,omitempty"`

	// Engine executing this job (e.g. opencode, antigravity, claude-code).
	// +optional
	Engine string `json:"engine,omitempty"`

	// Model used for execution.
	// +optional
	Model string `json:"model,omitempty"`

	// ElapsedSeconds is the duration of job execution in seconds.
	// +optional
	ElapsedSeconds int64 `json:"elapsedSeconds,omitempty"`

	// ConversationID associated with this job run.
	// +optional
	ConversationID string `json:"conversationId,omitempty"`

	// Branch created for this job worktree.
	// +optional
	Branch string `json:"branch,omitempty"`

	// Worktree directory path on the worker filesystem.
	// +optional
	Worktree string `json:"worktree,omitempty"`

	// Commit hash produced by this job.
	// +optional
	Commit string `json:"commit,omitempty"`

	// Commits lists commit SHAs produced by this job.
	// +optional
	Commits []string `json:"commits,omitempty"`

	// StartedAt is when the job started on the worker.
	// +optional
	StartedAt *metav1.Time `json:"startedAt,omitempty"`

	// PausedAt is when the controller first saw the job paused. It is unset while the job runs.
	// +optional
	PausedAt *metav1.Time `json:"pausedAt,omitempty"`

	// FinishedAt is when the job finished on the worker.
	// +optional
	FinishedAt *metav1.Time `json:"finishedAt,omitempty"`

	// Result is the job's final response summary text (size-capped).
	// +optional
	Result string `json:"result,omitempty"`

	// Usage holds token usage for this job.
	// +optional
	Usage *TokenUsage `json:"usage,omitempty"`

	// Cost is the estimated cost in USD (as string for precision).
	// +optional
	Cost string `json:"cost,omitempty"`

	// Diff summarizes files changed, additions and deletions.
	// +optional
	Diff *DiffStat `json:"diff,omitempty"`

	// Todo items reported by the agent.
	// +optional
	Todo []TodoItemStatus `json:"todo,omitempty"`

	// PendingPermissions count awaiting approval.
	// +optional
	PendingPermissions int32 `json:"pendingPermissions,omitempty"`

	// LastAction records the last action performed on this job.
	// +optional
	LastAction *JobAction `json:"lastAction,omitempty"`

	// ObservedAt is when the controller last observed this job on the worker.
	// +optional
	ObservedAt *metav1.Time `json:"observedAt,omitempty"`

	// BootID is the worker boot_id observed when this job status was fetched.
	// +optional
	BootID string `json:"bootId,omitempty"`

	// Reason is the worker-reported termination reason for a terminal job (for example
	// why a job was interrupted or failed), surfaced from the worker's job record.
	// +optional
	Reason string `json:"reason,omitempty"`

	// Live summarizes the worker's liveness evidence for this job.
	// +optional
	Live *WorkerJobLiveness `json:"live,omitempty"`

	// QueuedMessages are messages queued for this job that have not yet been
	// injected into a turn; they are delivered at the next resume or retry.
	// +optional
	QueuedMessages []WorkerQueuedMessage `json:"queuedMessages,omitempty"`

	// DeliveredMessages records the recent queue messages that were injected
	// into a turn, with the channel they went out on and when.
	// +optional
	DeliveredMessages []WorkerDeliveredMessage `json:"deliveredMessages,omitempty"`
}

// WorkerQueuedMessage is a message queued for a job, awaiting its next turn.
type WorkerQueuedMessage struct {
	// MessageID is the queue entry id minted by the worker.
	// +required
	MessageID string `json:"messageId"`

	// QueuedAt is the Unix seconds the message was queued.
	// +required
	QueuedAt int64 `json:"queuedAt"`
}

// WorkerDeliveredMessage is a queue message that was injected into a turn.
type WorkerDeliveredMessage struct {
	// Channel is how the message reached the engine (store, resume, drain, turn).
	// +required
	Channel string `json:"channel"`

	// At is the Unix seconds the message was injected.
	// +required
	At int64 `json:"at"`
}

// JobExecutionStatus defines the observed state of Job
type JobExecutionStatus struct {
	// ObservedGeneration is the most recent generation observed by the controller.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Execution phase
	// +optional
	Phase JobPhase `json:"phase,omitempty"`

	// AgentRef is the resolved Agent reference used for this job.
	// Only set when the job was created with agentRef.
	// +optional
	AgentRef *AgentReference `json:"agentRef,omitempty"`

	// QueuedAt is when the Job first started to wait for its Agent. It is set
	// the first time the Job is queued (for any reason) and kept unchanged
	// while it keeps waiting, so the Job's place in the FIFO queue is stable
	// across queue-reason changes and across the admission round trip. It is
	// cleared when the Job is admitted to a slot.
	// +optional
	QueuedAt *metav1.Time `json:"queuedAt,omitempty"`

	// Session contains information about the OpenCode session created for this Job.
	// Only populated for agentRef Jobs where the session can be resolved.
	// +optional
	Session *SessionInfo `json:"session,omitempty"`

	// JobID is the identifier of the worker job this Job is bound to. It is
	// assigned by the worker when the job is started.
	// The Job and the worker job share one lifecycle.
	// +optional
	JobID string `json:"jobId,omitempty"`

	// Worker holds the state mirrored from the kubeadp-agent worker job.
	// +optional
	Worker *WorkerJobStatus `json:"worker,omitempty"`

	// HindsightBank is the effective Hindsight memory bank for this Job (from its Project).
	// +optional
	HindsightBank string `json:"hindsightBank,omitempty"`

	// HindsightMemory reports Hindsight memory save status for this Job.
	// +optional
	HindsightMemory *HindsightMemoryStatus `json:"hindsightMemory,omitempty"`

	// Actions records the history of executed declarative actionRequests.
	// +optional
	Actions []JobAction `json:"actions,omitempty"`

	// Start time
	// +optional
	StartTime *metav1.Time `json:"startTime,omitempty"`

	// Completion time
	// +optional
	CompletionTime *metav1.Time `json:"completionTime,omitempty"`

	// Stall records the operator's stall-recovery state machine. It is written
	// only while stallPolicy.enabled is true and is what lets the controller
	// survive restarts without re-retrying or double-retrying: it is neither
	// reset by worker activity nor by a restart. Worker activity only cancels
	// a pending backoff wait (the fields are left in place).
	// +optional
	Stall *JobStallStatus `json:"stall,omitempty"`

	// Kubernetes standard conditions
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// Effective reports the resolved settings and their origins (job > project > agent > config).
	// +optional
	Effective *RunEffectiveSettings `json:"effective,omitempty"`

	// Credentials reports the effective per-run credentials and their origins
	// (project or job). Secret values are never stored here.
	// +optional
	// +listType=atomic
	Credentials []RunCredentialStatus `json:"credentials,omitempty"`

	// Access reports the observed state of the Kubernetes access granted to
	// this Job's ServiceAccount.
	// +optional
	Access *AccessStatus `json:"access,omitempty"`

	// QuotaNextCheck is when the operator will next re-check the provider
	// quota for this held Job. It is set while the Job is held for provider
	// quota and cleared when the Job is released. It tells the dashboard when
	// the Job can next start on its own.
	// +optional
	QuotaNextCheck *metav1.Time `json:"quotaNextCheck,omitempty"`

	// QuotaOverridePending is set by admission when the start would be
	// blocked by the provider quota and the override annotation lets it
	// through. It is consumed (event plus the Agent's override counter) when
	// the start actually happens, so each start is recorded exactly once.
	// +optional
	QuotaOverridePending bool `json:"quotaOverridePending,omitempty"`
}

// JobStallStatus carries the operator's stall-recovery state between
// reconciles. It survives controller restarts and is never reset by worker
// activity: worker activity merely cancels the pending backoff wait
// (leaving the fields intact) so a later stall continues at the correct
// attempt count.
type JobStallStatus struct {
	// Enabled is the resolved stallPolicy.enabled for this Job (from
	// Job > Agent > config > default). It is recorded so the status readers
	// (dashboard, CLI) can show the effective behaviour.
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Phase is the stall state machine phase:
	// "" (inactive), "Waiting", "Recovered", "Restarting", "Aborted".
	// +optional
	Phase string `json:"phase,omitempty"`

	// Attempt is how many stall reactions have been performed so far
	// (each = one stop-run-and-retry). Starts at 0 while still within the
	// first backoff wait; incremented after each retry is issued. When
	// Attempt > maxRetries was reached the job is aborted.
	// +optional
	Attempt int32 `json:"attempt,omitempty"`

	// MaxRetries is the resolved stallPolicy.maxRetries.
	// +optional
	MaxRetries *int32 `json:"maxRetries,omitempty"`

	// LastStalledAt is when the stall was first detected for the current
	// attempt (the start of the current backoff wait).
	// +optional
	LastStalledAt *metav1.Time `json:"lastStalledAt,omitempty"`

	// NextActionAt is when the next stall action (stop-run-and-retry, or
	// abort) is due. It is nil while the job is not waiting on a stall.
	// +optional
	NextActionAt *metav1.Time `json:"nextActionAt,omitempty"`

	// LastRecoveredAt is when worker activity cancelled a pending backoff
	// wait (the stall resolved on its own). Kept for audit.
	// +optional
	LastRecoveredAt *metav1.Time `json:"lastRecoveredAt,omitempty"`

	// AbortedAt is when the Job was aborted because attempts exceeded
	// maxRetries. The Job ends Failed with reason JobStalled.
	// +optional
	AbortedAt *metav1.Time `json:"abortedAt,omitempty"`

	// Message is a short human-readable description of the current state.
	// +optional
	Message string `json:"message,omitempty"`
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// JobList contains a list of Job
type JobList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Job `json:"items"`
}
