// Copyright Contributors to the kubeadp project

package v1alpha1

// CompactionConfig configures conversation compaction for an Agent. It applies to
// every session and every job of the Agent, on every engine. A field that is not
// set is inherited: from the Agent's template, then from the platform defaults
// (KubeadpConfig.spec.agentDefaults), then the built-in default.
// +kubebuilder:validation:XValidation:rule="self.keepTokens == null || self.thresholdTokens == null || self.keepTokens < self.thresholdTokens",message="keepTokens must be smaller than thresholdTokens"
type CompactionConfig struct {
	// Auto enables automatic compaction of the conversation before the context is
	// full. Built-in default: true.
	// +optional
	Auto *bool `json:"auto,omitempty"`

	// ThresholdTokens is the context size in tokens at which automatic compaction
	// happens. Minimum 1000.
	// +optional
	// +kubebuilder:validation:Minimum=1000
	ThresholdTokens *int64 `json:"thresholdTokens,omitempty"`

	// KeepTokens is the size in tokens of the newest part of the conversation that
	// stays word for word after a compaction. Minimum 0; when both are set it must be
	// smaller than thresholdTokens.
	// +optional
	// +kubebuilder:validation:Minimum=0
	KeepTokens *int64 `json:"keepTokens,omitempty"`

	// Model is the model that writes the compaction summary. Maximum 256.
	// +optional
	// +kubebuilder:validation:MaxLength=256
	Model string `json:"model,omitempty"`

	// Instructions is free text that describes what the compaction summary must keep.
	// Maximum 4096.
	// +optional
	// +kubebuilder:validation:MaxLength=4096
	Instructions string `json:"instructions,omitempty"`

	// BeforeRetry compacts the conversation before a Job of the Agent is continued
	// with a retry. An unset value is inherited; the built-in default is true.
	// +optional
	BeforeRetry *bool `json:"beforeRetry,omitempty"`
}

// JobCompaction configures compaction for a single Job. It only carries
// beforeRetry and overrides the value of the Agent for this Job; a field that is
// not set follows the Agent.
type JobCompaction struct {
	// BeforeRetry compacts the conversation before this Job is continued with a
	// retry. An unset value follows the Agent's compaction.beforeRetry.
	// +optional
	BeforeRetry *bool `json:"beforeRetry,omitempty"`
}
