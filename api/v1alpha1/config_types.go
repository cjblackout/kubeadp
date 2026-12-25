// Copyright Contributors to the kubeadp project

package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// +genclient
// +genclient:nonNamespaced
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object
// +kubebuilder:resource:scope="Cluster",shortName=ktc
// +kubebuilder:printcolumn:JSONPath=`.metadata.creationTimestamp`,name="Age",type=date
// +kubebuilder:validation:XValidation:rule="self.metadata.name == 'cluster'",message="KubeadpConfig must be named 'cluster'"

// KubeadpConfig defines system-level configuration for kubeadp.
// This CRD provides cluster-wide settings for the kubeadp system.
// It is a cluster-scoped singleton resource that must be named "cluster".
// Following the OpenShift convention for cluster-wide configuration resources.
type KubeadpConfig struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// Spec defines the kubeadp configuration
	Spec KubeadpConfigSpec `json:"spec"`
}

// KubeadpConfigSpec defines the system-level configuration
type KubeadpConfigSpec struct {
	// ClusterDomain specifies the cluster domain name (e.g., "cluster.local").
	// This is used for constructing in-cluster service URLs.
	// If not specified, "cluster.local" is used as the default.
	// +optional
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`
	// +kubebuilder:validation:MaxLength=253
	ClusterDomain string `json:"clusterDomain,omitempty"`
	// SystemImage configures the kubeadp system image used for internal components
	// such as the context-init and plugin-init containers.
	// If not specified, uses the built-in default image with IfNotPresent policy.
	// +optional
	SystemImage *SystemImageConfig `json:"systemImage,omitempty"`

	// Cleanup configures automatic cleanup of completed Jobs.
	// When configured, completed/failed Jobs are automatically deleted based on
	// TTL (time-to-live) and/or retention count policies.
	// If not specified, Jobs are not automatically deleted (default behavior).
	// +optional
	Cleanup *CleanupConfig `json:"cleanup,omitempty"`

	// Proxy configures cluster-wide HTTP/HTTPS proxy settings for all generated Pods.
	// Agent-level proxy settings take precedence over cluster-level settings.
	// If not specified, no proxy environment variables are injected.
	// +optional
	Proxy *ProxyConfig `json:"proxy,omitempty"`

	// Observability configures OpenTelemetry telemetry for OpenCode agent Pods.
	// When enabled, the controller injects OTLP environment variables into Pod specs
	// so that OpenCode's built-in OTel support is activated automatically.
	// If not specified, no telemetry is produced.
	// +optional
	Observability *ObservabilitySpec `json:"observability,omitempty"`

	// AgentDefaults are the settings of every Agent of the cluster that neither the Agent nor
	// its template sets, so that a template does not have to repeat them.
	// +optional
	AgentDefaults *AgentDefaultsConfig `json:"agentDefaults,omitempty"`

	// WorkerDefaults provides cluster-wide default settings for kubeadp-agent workers.
	// Merged into Agent/Template worker settings as the base layer.
	// +optional
	WorkerDefaults *WorkerConfig `json:"workerDefaults,omitempty"`

	// JobDefaults provides cluster-wide default settings for job execution.
	// +optional
	JobDefaults *JobDefaultsConfig `json:"jobDefaults,omitempty"`

	// A2A configures cluster-wide A2A (Agent-to-Agent) settings.
	// +optional
	A2A *A2AConfig `json:"a2a,omitempty"`
}

// AgentDefaultsConfig defines cluster-wide default settings of Agents.
type AgentDefaultsConfig struct {
	// Engine is the cluster-wide default execution engine for Agents that set neither
	// spec.engine nor a template engine (built-in default: opencode).
	// +optional
	// +kubebuilder:validation:Enum=opencode;antigravity;claude-code
	Engine *AgentEngine `json:"engine,omitempty"`

	// WorkspaceDir is the working directory of an Agent (built-in default: /workspace).
	// +optional
	// +kubebuilder:validation:Pattern=`^/.*`
	WorkspaceDir string `json:"workspaceDir,omitempty"`

	// PodSpec is combined with the podSpec of the template and the Agent: scheduling,
	// resources, security context, extra volumes and environment variables.
	// +optional
	PodSpec *AgentPodSpec `json:"podSpec,omitempty"`

	// CABundle configures custom CA certificates for TLS verification.
	// +optional
	CABundle *CABundleConfig `json:"caBundle,omitempty"`

	// ImagePullSecrets are added to the ones of the template and the Agent. The Secrets must
	// exist in the namespace of each Agent.
	// +optional
	ImagePullSecrets []corev1.LocalObjectReference `json:"imagePullSecrets,omitempty"`

	// Compaction is the cluster-wide default compaction settings for every Agent that
	// sets neither spec.compaction nor a template compaction; per-field, the Agent wins
	// over the template over these defaults.
	// +optional
	Compaction *CompactionConfig `json:"compaction,omitempty"`
}

// A2AConfig defines cluster-wide A2A settings.
type A2AConfig struct {
	// Audit configures A2A metadata audit logging and streaming to the operator.
	// Disabled by default.
	// +optional
	Audit *A2AAuditConfig `json:"audit,omitempty"`
}

// A2AAuditConfig defines A2A audit settings.
type A2AAuditConfig struct {
	// Enabled controls whether daemons record and stream A2A audit events and
	// the operator stores them. Default: false.
	// +optional
	// +kubebuilder:default=false
	Enabled bool `json:"enabled,omitempty"`
}

// JobDefaultsConfig defines cluster-wide default settings for jobs.
type JobDefaultsConfig struct {
	// Model default for jobs.
	// +optional
	Model string `json:"model,omitempty"`

	// Effort default for jobs.
	// +optional
	Effort string `json:"effort,omitempty"`

	// Sandbox default for jobs.
	// +optional
	Sandbox *bool `json:"sandbox,omitempty"`

	// Hindsight default for jobs.
	// +optional
	Hindsight *JobHindsight `json:"hindsight,omitempty"`

	// Proxy default for jobs.
	// +optional
	Proxy string `json:"proxy,omitempty"`
}

// CleanupConfig defines cleanup policies for completed/failed Jobs.
// Both TTL and retention-based cleanup can be configured independently or combined.
// When both are configured, TTL is checked first, then retention count.
type CleanupConfig struct {
	// TTLSecondsAfterFinished specifies the TTL for cleaning up finished Jobs.
	// If set, completed/failed Jobs will be deleted after this duration from CompletionTime.
	// If unset or nil, TTL-based cleanup is disabled.
	//
	// Example:
	//   ttlSecondsAfterFinished: 3600  # Delete after 1 hour
	// +optional
	// +kubebuilder:validation:Minimum=0
	TTLSecondsAfterFinished *int32 `json:"ttlSecondsAfterFinished,omitempty"`

	// MaxRetainedJobs specifies the maximum number of completed/failed Jobs to retain
	// per namespace. When exceeded, the oldest Jobs (by CompletionTime) are deleted first.
	// If unset or nil, retention-based cleanup is disabled.
	//
	// Note: This is a cluster-wide configuration that applies the same limit to each namespace.
	// TTL cleanup takes precedence - Jobs exceeding TTL are deleted regardless of this limit.
	// This count only applies to Jobs that haven't exceeded TTL yet.
	//
	// Example:
	//   maxRetainedJobs: 100  # Keep at most 100 completed Jobs per namespace
	// +optional
	// +kubebuilder:validation:Minimum=0
	MaxRetainedJobs *int32 `json:"maxRetainedJobs,omitempty"`
}

// SystemImageConfig configures the kubeadp system image used for internal components
// such as the context-init and plugin-init containers.
type SystemImageConfig struct {
	// Image specifies the system image to use for internal kubeadp components.
	// If not specified, defaults to the built-in DefaultOperatorImage.
	// Example: "ghcr.io/cjblackout/kubeadp:v0.2.0"
	// +optional
	Image string `json:"image,omitempty"`

	// ImagePullPolicy specifies the image pull policy for the system image.
	// Defaults to IfNotPresent if not specified.
	// +optional
	// +kubebuilder:validation:Enum=Always;Never;IfNotPresent
	ImagePullPolicy corev1.PullPolicy `json:"imagePullPolicy,omitempty"`
}

// ObservabilitySpec configures OpenTelemetry telemetry for kubeadp.
// kubeadp produces OTLP data and sends it to the user-configured endpoint.
// Collector deployment, processing, storage, and visualization are the user's responsibility.
type ObservabilitySpec struct {
	// OpenTelemetry configures OpenTelemetry telemetry integration.
	// When enabled, the controller injects OTLP environment variables into agent Pods
	// so that OpenCode's built-in OTel support is activated automatically.
	// +optional
	OpenTelemetry *OpenTelemetryConfig `json:"openTelemetry,omitempty"`
}

// OpenTelemetryConfig configures OpenTelemetry telemetry for OpenCode agent Pods.
// OpenCode has built-in OTel support activated by setting OTEL_EXPORTER_OTLP_ENDPOINT.
// kubeadp injects this env var and related configuration into Pod specs.
//
// OpenCode's OTel support has three complementary layers:
// - Layer 1 (Infrastructure): TracerProvider + ContextManager + Exporter (activated by endpoint)
// - Layer 2 (LLM traces): AI SDK experimental_telemetry with GenAI semantic conventions (activated by enableLLMTraces)
// - Layer 3 (App spans): Session/turn/lifecycle spans (automatically active with Layer 1)
// +kubebuilder:validation:XValidation:rule="!self.enabled || size(self.endpoint) > 0",message="endpoint is required when enabled is true"
type OpenTelemetryConfig struct {
	// Enabled determines whether OpenTelemetry telemetry is produced.
	// When true, the controller injects OTEL_EXPORTER_OTLP_ENDPOINT and related
	// environment variables into agent Pod specs.
	// +required
	Enabled bool `json:"enabled"`

	// Endpoint is the OTLP/HTTP endpoint for the user's OpenTelemetry Collector.
	// This is the user's existing observability infrastructure —
	// kubeadp does NOT deploy or manage Collectors.
	// Required when enabled is true.
	// Examples:
	//   - Gateway mode:  http://otel-collector.observability:4318
	//   - Sidecar mode:  http://localhost:4318
	//   - External SaaS: https://api.honeycomb.io
	//
	// Note: OpenCode uses OTLP/HTTP (port 4318), not gRPC (port 4317).
	// The configured endpoint MUST point to an OTLP/HTTP receiver.
	// +optional
	// +kubebuilder:validation:Pattern=`^https?://.+$`
	Endpoint string `json:"endpoint,omitempty"`

	// Headers specifies optional headers for collector authentication (e.g., SaaS API keys).
	// Values can be inline or resolved from a Secret via valueFrom.secretKeyRef
	// to avoid leaking API keys in the KubeadpConfig.
	// +optional
	Headers map[string]OTelHeaderValueSource `json:"headers,omitempty"`

	// EnableLLMTraces injects experimental.openTelemetry into OpenCode config
	// to enable LLM call traces with GenAI semantic conventions.
	// When true, every LLM call produces spans with model, token counts, and latency
	// that nest within the application-level turn spans (Layer 3).
	// Requires endpoint to be set (Layer 1 must be active for Layer 2 to work).
	// +optional
	EnableLLMTraces bool `json:"enableLLMTraces,omitempty"`

	// RecordContent determines whether to record full prompt/response content on LLM spans.
	// Default false; set true only in trusted environments.
	// When true, the controller injects OTEL_INSTRUMENTATION_GENAI_CAPTURE_MESSAGE_CONTENT=true
	// per OTel GenAI spec. This may expose sensitive data (API keys, PII, proprietary code).
	// +optional
	RecordContent bool `json:"recordContent,omitempty"`

	// ResourceAttributes specifies additional resource attributes to add to all spans.
	// The controller also automatically injects standard attributes:
	// kubeadp.job.name, kubeadp.job.namespace, kubeadp.agent.name,
	// k8s.namespace.name, k8s.pod.name.
	// +optional
	ResourceAttributes map[string]string `json:"resourceAttributes,omitempty"`
}

// OTelHeaderValueSource represents a header value that can be specified inline
// or resolved from a Kubernetes Secret.
// +kubebuilder:validation:XValidation:rule="(has(self.value) && size(self.value) > 0) || (has(self.valueFrom) && has(self.valueFrom.secretKeyRef))",message="either a non-empty value or valueFrom.secretKeyRef must be specified"
type OTelHeaderValueSource struct {
	// Value specifies the header value inline.
	// Use for non-sensitive values. For sensitive values (API keys), use valueFrom.secretKeyRef.
	// +optional
	Value string `json:"value,omitempty"`

	// ValueFrom specifies the source for the header value.
	// Use this for sensitive values like SaaS API keys to avoid leaking them in the KubeadpConfig.
	// +optional
	ValueFrom *OTelHeaderValueSourceFrom `json:"valueFrom,omitempty"`
}

// OTelHeaderValueSourceFrom represents the source for a header value.
type OTelHeaderValueSourceFrom struct {
	// SecretKeyRef references a key in a Secret containing the header value.
	// The Secret must be in the same namespace as the KubeadpConfig controller
	// (kubeadp-system by default).
	SecretKeyRef *corev1.SecretKeySelector `json:"secretKeyRef,omitempty"`
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// KubeadpConfigList contains a list of KubeadpConfig
type KubeadpConfigList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []KubeadpConfig `json:"items"`
}
