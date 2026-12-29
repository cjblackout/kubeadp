// Copyright Contributors to the kubeadp project

package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ProjectReference names a Project of the same namespace.
type ProjectReference struct {
	// Name of the Project.
	// +required
	Name string `json:"name"`
}

// ProjectRepo is one Git repository of a Project. Every Agent the Project is attached to
// checks it out at ${WORKSPACE_DIR}/<name> and keeps it current, and the name is the
// worker project name that Jobs use (Job.spec.project).
type ProjectRepo struct {
	// Name of the repository inside the Project; also its directory under the workspace.
	// +required
	// +kubebuilder:validation:MaxLength=63
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Name string `json:"name"`

	// Description documents what the repository is for.
	// +optional
	Description string `json:"description,omitempty"`

	// Git is the repository (URL, ref, depth, credentials Secret, sync).
	// +required
	Git GitContext `json:"git"`

	// BaseBranch is the default base branch for jobs that do not set spec.gitRef.
	// When unset, the worker starts from the default branch of the remote.
	// +optional
	// +kubebuilder:validation:MaxLength=256
	BaseBranch string `json:"baseBranch,omitempty"`
}

// ProjectSpec defines the configuration a Project gives to every Agent it is attached to.
type ProjectSpec struct {
	// DisplayName is a human readable name.
	// +optional
	DisplayName string `json:"displayName,omitempty"`

	// Description of the Project.
	// +optional
	Description string `json:"description,omitempty"`

	// Repos are the repositories of the Project. Every attached Agent gets all of them.
	// +optional
	// +listType=map
	// +listMapKey=name
	Repos []ProjectRepo `json:"repos,omitempty"`

	// Contexts are added to every attached Agent, before the Agent's own contexts.
	// +optional
	Contexts []ContextItem `json:"contexts,omitempty"`

	// Skills are added to every attached Agent, before the Agent's own skills.
	// +optional
	Skills []SkillSource `json:"skills,omitempty"`

	// Grants specifies default sandbox grants (env, roPaths, rwPaths) for every run of this Project.
	// +optional
	Grants *SessionGrants `json:"grants,omitempty"`

	// MCPServers configures MCP servers for every run of this Project.
	// +optional
	// +listType=map
	// +listMapKey=name
	MCPServers []MCPServerSpec `json:"mcpServers,omitempty"`

	// Instructions selects a ConfigMap key holding project-wide instructions,
	// joined between the Agent's instructions and the run's instructions.
	// +optional
	Instructions *corev1.ConfigMapKeySelector `json:"instructions,omitempty"`

	// Plugins are added to every attached Agent, before the Agent's own plugins.
	// +optional
	Plugins []PluginSpec `json:"plugins,omitempty"`

	// Credentials attach Secrets of the namespace to every run (Job or AgentSession)
	// of this Project over the daemon's private per-run directory. They are not
	// mounted into attached Agent pods. The Secret can be one of ExternalSecrets below.
	// +optional
	Credentials []Credential `json:"credentials,omitempty"`

	// ExternalSecrets are Secrets synchronised from an external secret store (OpenBao, Vault,
	// Bitwarden, ...) by the External Secrets Operator: the controller creates one ExternalSecret per
	// entry, owned by the Project, and ESO writes the Secret <project>-<name>. Reference that Secret
	// from Credentials. Needs the External Secrets Operator in the cluster.
	// +optional
	// +listType=map
	// +listMapKey=name
	ExternalSecrets []ProjectExternalSecret `json:"externalSecrets,omitempty"`

	// Hindsight configures Hindsight memory defaults for this Project.
	// +optional
	Hindsight *ProjectHindsight `json:"hindsight,omitempty"`
}

// ProjectHindsight configures Hindsight memory defaults for a Project.
type ProjectHindsight struct {
	// Enabled toggles Hindsight memory for this Project (inherits worker default when unset).
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Bank is the Hindsight memory bank name. Defaults to the Project name when empty.
	// +optional
	// +kubebuilder:validation:MaxLength=64
	Bank string `json:"bank,omitempty"`

	// Tag specifies the project tag used for Hindsight recall/retain filtering.
	// +optional
	// +kubebuilder:validation:MaxLength=64
	Tag string `json:"tag,omitempty"`

	// AutoRecall specifies whether Hindsight context should automatically be recalled at job start.
	// +optional
	AutoRecall *bool `json:"autoRecall,omitempty"`

	// AutoRetain specifies whether Hindsight memory should automatically retain learnings at job end.
	// +optional
	AutoRetain *bool `json:"autoRetain,omitempty"`

	// TurnSync specifies whether per-turn Hindsight recall/retain is enabled (off by default).
	// +optional
	TurnSync *bool `json:"turnSync,omitempty"`
}

// SessionHindsight configures Hindsight memory settings for an AgentSession.
// The memory bank always comes from the session's Project.
type SessionHindsight struct {
	// Enabled toggles Hindsight memory for this session (inherits Project/worker default when unset).
	// +optional
	Enabled *bool `json:"enabled,omitempty"`

	// Tag specifies the project tag used for Hindsight recall/retain filtering.
	// +optional
	// +kubebuilder:validation:MaxLength=64
	Tag string `json:"tag,omitempty"`

	// AutoRetain specifies whether Hindsight memory should automatically retain learnings at session end.
	// +optional
	AutoRetain *bool `json:"autoRetain,omitempty"`

	// TurnSync specifies whether per-turn Hindsight retain is enabled.
	// It defaults on once memory (Enabled) is switched on; an explicit false
	// turns it off. Sessions never recall Hindsight context by themselves.
	// +optional
	TurnSync *bool `json:"turnSync,omitempty"`
}

// ProjectExternalSecret describes a Secret kept in sync from an external store by the External
// Secrets Operator.
// +kubebuilder:validation:XValidation:rule="(has(self.data) && size(self.data) > 0) || (has(self.dataFrom) && size(self.dataFrom) > 0)",message="at least one of data or dataFrom is required"
type ProjectExternalSecret struct {
	// Name of the entry; the Secret is named <project>-<name>.
	// +required
	// +kubebuilder:validation:MaxLength=40
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Name string `json:"name"`

	// StoreRef selects the (Cluster)SecretStore, for example a ClusterSecretStore backed by OpenBao.
	// +required
	StoreRef ExternalSecretStoreRef `json:"storeRef"`

	// RefreshInterval is how often the store is read again (default 1h).
	// +optional
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Pattern=`^(|[0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$`
	RefreshInterval *metav1.Duration `json:"refreshInterval,omitempty"`

	// Data maps keys of the store to keys of the Secret.
	// +optional
	Data []ExternalSecretData `json:"data,omitempty"`

	// DataFrom copies every key of the given store entries into the Secret.
	// +optional
	DataFrom []ExternalSecretExtract `json:"dataFrom,omitempty"`
}

// ExternalSecretStoreRef names a SecretStore or ClusterSecretStore.
type ExternalSecretStoreRef struct {
	// Name of the store.
	// +required
	Name string `json:"name"`

	// Kind of the store.
	// +optional
	// +kubebuilder:default=ClusterSecretStore
	// +kubebuilder:validation:Enum=SecretStore;ClusterSecretStore
	Kind string `json:"kind,omitempty"`
}

// ExternalSecretData maps one value of the store to one key of the Secret.
type ExternalSecretData struct {
	// SecretKey is the key in the Kubernetes Secret.
	// +required
	SecretKey string `json:"secretKey"`

	// Key is the path of the entry in the store (for OpenBao KV: the secret path).
	// +required
	Key string `json:"key"`

	// Property selects one field of the entry (for OpenBao KV: the key inside the secret).
	// +optional
	Property string `json:"property,omitempty"`

	// Version of the entry.
	// +optional
	Version string `json:"version,omitempty"`
}

// ExternalSecretExtract copies all keys of one store entry.
type ExternalSecretExtract struct {
	// Key is the path of the entry in the store.
	// +required
	Key string `json:"key"`
}

// ProjectStatus is the observed state of a Project.
type ProjectStatus struct {
	// ObservedGeneration is the generation the status describes.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Secrets reports the synchronisation of each ExternalSecret entry.
	// +optional
	Secrets []ProjectSecretStatus `json:"secrets,omitempty"`

	// Agents are the Agents of the namespace the Project is attached to.
	// +optional
	Agents []string `json:"agents,omitempty"`

	// HindsightBank is the effective default Hindsight memory bank for this Project.
	// +optional
	HindsightBank string `json:"hindsightBank,omitempty"`

	// Conditions of the Project.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// ProjectSecretStatus is the state of one ExternalSecret entry.
type ProjectSecretStatus struct {
	// Name of the entry.
	Name string `json:"name"`
	// SecretName is the Secret the entry produces.
	SecretName string `json:"secretName"`
	// Ready is true once the Secret has been synchronised.
	Ready bool `json:"ready"`
	// Message explains a Secret that is not ready.
	// +optional
	Message string `json:"message,omitempty"`
}

// +genclient
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced
// +kubebuilder:printcolumn:name="Display Name",type=string,JSONPath=`.spec.displayName`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// Project holds configuration (repositories, contexts, skills, plugins) that every Agent it
// is attached to (Agent.spec.projects) receives, and groups the Jobs run for it.
type Project struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ProjectSpec   `json:"spec,omitempty"`
	Status ProjectStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// ProjectList contains a list of Project.
type ProjectList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Project `json:"items"`
}
