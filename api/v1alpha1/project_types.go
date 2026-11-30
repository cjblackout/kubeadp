// Copyright Contributors to the KubeOpenCode project

package v1alpha1

import (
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

	// Plugins are added to every attached Agent, before the Agent's own plugins.
	// +optional
	Plugins []PluginSpec `json:"plugins,omitempty"`
}

// ProjectStatus is the observed state of a Project.
type ProjectStatus struct {
	// ObservedGeneration is the generation the status describes.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// Agents are the Agents of the namespace the Project is attached to.
	// +optional
	Agents []string `json:"agents,omitempty"`

	// Conditions of the Project.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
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
