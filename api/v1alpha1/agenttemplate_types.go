// Copyright Contributors to the kubeadp project

package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
)

// +genclient
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope="Namespaced",shortName=agt
// +kubebuilder:printcolumn:JSONPath=`.spec.kubeadpImage`,name="Image",type=string,priority=1
// +kubebuilder:printcolumn:JSONPath=`.spec.workspaceDir`,name="WorkspaceDir",type=string,priority=1
// +kubebuilder:printcolumn:JSONPath=`.metadata.creationTimestamp`,name="Age",type=date

// AgentTemplate is a type of Agent: an engine, a role and the settings that belong to
// them. An Agent is an instance of it and sets only what is its own.
//
// +kubebuilder:validation:XValidation:rule="!has(self.spec.engine) || !has(self.spec.worker) || !has(self.spec.worker.defaultEngine) || self.spec.engine == self.spec.worker.defaultEngine",message="spec.engine must match spec.worker.defaultEngine when both are set"
// +kubebuilder:validation:XValidation:rule="!has(self.spec.orchestrator) || self.spec.role == 'orchestrator'",message="spec.orchestrator requires spec.role=orchestrator"
// +kubebuilder:validation:XValidation:rule="self.spec.role != 'orchestrator' || !has(self.spec.worker)",message="spec.worker is not allowed when spec.role=orchestrator"
// +kubebuilder:validation:XValidation:rule="!has(self.spec.config) || !has(self.spec.configRef)",message="spec.config and spec.configRef are mutually exclusive"
// +kubebuilder:validation:XValidation:rule="!has(self.spec.teamRef) || !has(self.spec.projectRef)",message="a template belongs to a team or to a project, not to both"
type AgentTemplate struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// Spec defines the template configuration
	Spec AgentTemplateSpec `json:"spec"`

	// Status represents the current status of the AgentTemplate
	// +optional
	Status AgentTemplateStatus `json:"status,omitempty"`
}

// AgentTemplateSpec defines the shareable agent configuration.
//
// Order of precedence: Agent, then template, then KubeadpConfig.spec.agentDefaults. A single
// value of the Agent replaces the one of the template; lists with named entries (contexts,
// skills, plugins, credentials, extraPorts, imagePullSecrets) are combined, and the Agent's
// entry wins on the same name (spec.templateRef.omit leaves entries out).
type AgentTemplateSpec struct {
	// TeamRef reserves the template for the Agents of one Team of the namespace.
	// A template without teamRef and projectRef is for every Agent of the namespace.
	// +optional
	TeamRef *TeamReference `json:"teamRef,omitempty"`

	// ProjectRef reserves the template for the Agents of one Project of the namespace.
	// +optional
	ProjectRef *ProjectReference `json:"projectRef,omitempty"`

	// AgentImage specifies the OpenCode init container image.
	//
	// Deprecated: ignored. The kubeadp-agent image bundles the opencode CLI
	// engine, so no separate opencode init container image is
	// used any more. Kept for CRD compatibility.
	// +optional
	AgentImage string `json:"agentImage,omitempty"`

	// KubeadpImage specifies the kubeadp-agent image.
	// This image contains the kubeadp-agent and kubeadp-cli binaries and the
	// bundled CLI engines; it runs the worker or orchestrator directly as the
	// main container.
	// If not specified, defaults to the kubeadp-agent image pinned by the operator release.
	// +optional
	KubeadpImage string `json:"kubeadpImage,omitempty"`

	// AttachImage specifies the lightweight image used for --attach Pods.
	//
	// Deprecated: ignored. Kept for CRD compatibility.
	// +optional
	AttachImage string `json:"attachImage,omitempty"`

	// WorkspaceDir specifies the working directory inside the agent container.
	// This is where projects and context files are placed.
	// +optional
	// +kubebuilder:validation:Pattern=`^/.*`
	// +kubebuilder:validation:MinLength=1
	WorkspaceDir string `json:"workspaceDir,omitempty"`

	// Deprecated: ignored. The kubeadp-agent of the image starts the engine. Kept for CRD
	// compatibility.
	// +optional
	Command []string `json:"command,omitempty"`

	// Contexts provides default contexts for all jobs using Agents derived from this template.
	// +optional
	Contexts []ContextItem `json:"contexts,omitempty"`

	// Skills defines external skill sources for Agents derived from this template.
	// Skills are SKILL.md files in Git repositories.
	// +optional
	Skills []SkillSource `json:"skills,omitempty"`

	// Plugins declares OpenCode plugins to load for Agents derived from this template.
	// The controller merges these into the OpenCode configuration's plugin array.
	// +optional
	Plugins []PluginSpec `json:"plugins,omitempty"`

	// MCPServers declares Model Context Protocol servers for Agents derived
	// from this template. Installed into the shared /plugins volume and wired
	// into every engine's MCP configuration; combined with the Agent's own
	// mcpServers (the Agent's entry wins on the same name).
	// +optional
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=16
	MCPServers []MCPServerSpec `json:"mcpServers,omitempty"`

	// Config provides OpenCode configuration as an inline object.
	// Mutually exclusive with configRef.
	// +optional
	// +kubebuilder:pruning:PreserveUnknownFields
	// +kubebuilder:validation:Schemaless
	// +kubebuilder:validation:Type=object
	Config *runtime.RawExtension `json:"config,omitempty"`

	// ConfigRef references an external source for the OpenCode configuration JSON.
	// The controller reads the referenced resource and uses its content the same way as inline config.
	// Mutually exclusive with config.
	// +optional
	ConfigRef *OpenCodeConfigSource `json:"configRef,omitempty"`

	// Credentials defines secrets that should be available to the agent.
	// +optional
	Credentials []Credential `json:"credentials,omitempty"`

	// PodSpec defines advanced Pod configuration for agent pods.
	// +optional
	PodSpec *AgentPodSpec `json:"podSpec,omitempty"`

	// CABundle configures custom CA certificates for TLS verification.
	// +optional
	CABundle *CABundleConfig `json:"caBundle,omitempty"`

	// Proxy configures HTTP/HTTPS proxy settings for all containers in generated Pods.
	// +optional
	Proxy *ProxyConfig `json:"proxy,omitempty"`

	// ImagePullSecrets is a list of references to secrets for pulling container images
	// from private registries.
	// +optional
	ImagePullSecrets []corev1.LocalObjectReference `json:"imagePullSecrets,omitempty"`

	// ExtraPorts defines additional ports to expose on the Agent's Service and Deployment.
	// +optional
	ExtraPorts []ExtraPort `json:"extraPorts,omitempty"`

	// MaxConcurrentJobs provides a default concurrency limit for Agents derived from this template.
	// Agents can override this value in their own spec. nil or 0 means unlimited.
	// +optional
	// +kubebuilder:validation:Minimum=0
	MaxConcurrentJobs *int32 `json:"maxConcurrentJobs,omitempty"`

	// Quota provides default rate limiting for Agents derived from this template.
	// Agents can override this value in their own spec.
	// +optional
	Quota *QuotaConfig `json:"quota,omitempty"`

	// UpdatePolicy controls when the controller applies pending pod-template
	// updates to the Deployment of Agents derived from this template.
	// Agents can override this value in their own spec.
	// +optional
	UpdatePolicy *UpdatePolicy `json:"updatePolicy,omitempty"`

	// Engine is the engine of every Agent of this template. An Agent that names another one is
	// refused. Without it the template is for the default engine.
	// +optional
	// +kubebuilder:validation:Enum=opencode;antigravity;claude-code
	Engine *AgentEngine `json:"engine,omitempty"`

	// EngineTerms declares default engine terms acceptance and data-sharing
	// settings for Agents of this template. The Agent's own engineTerms wins
	// when set. kubeadp never accepts terms itself.
	// +optional
	EngineTerms *EngineTermsConfig `json:"engineTerms,omitempty"`

	// Worker configures default worker daemon settings for Agents using this template.
	// +optional
	Worker *WorkerConfig `json:"worker,omitempty"`

	// Persistence provides default persistent storage settings for Agents using this
	// template. An Agent's own persistence settings win when set.
	// +optional
	Persistence *PersistenceConfig `json:"persistence,omitempty"`

	// Role is the role of every Agent of this template. An Agent with another role is refused.
	// +optional
	// +kubebuilder:default=worker
	Role AgentRole `json:"role,omitempty"`

	// Orchestrator holds default orchestrator settings; only allowed when role=orchestrator.
	// +optional
	Orchestrator *OrchestratorConfig `json:"orchestrator,omitempty"`

	// WebTerminal configures the authenticated ttyd web terminal (default: enabled on port 8443).
	// +optional
	WebTerminal *WebTerminalConfig `json:"webTerminal,omitempty"`
}

// AgentTemplateStatus defines the observed state of AgentTemplate
type AgentTemplateStatus struct {
	// ObservedGeneration is the most recent generation observed by the controller.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Conditions represent the latest available observations of the AgentTemplate's state.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// AgentTemplateList contains a list of AgentTemplate
type AgentTemplateList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []AgentTemplate `json:"items"`
}
