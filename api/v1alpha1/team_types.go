// Copyright Contributors to the kubeadp project

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TeamReference is a reference to a Team in the same namespace.
type TeamReference struct {
	// Name is the name of the Team resource.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
}

// TeamA2ASpec configures agent-to-agent communication within a Team.
type TeamA2ASpec struct {
	// Enabled controls whether A2A communication is enabled within the Team. Defaults to true.
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
}

// TeamSpec defines the desired state of a Team.
type TeamSpec struct {
	// DisplayName is a human-readable name for the Team.
	// +optional
	DisplayName string `json:"displayName,omitempty"`

	// Description explains the purpose of the Team.
	// +optional
	Description string `json:"description,omitempty"`

	// A2A configures agent-to-agent communication within the Team.
	// +optional
	A2A *TeamA2ASpec `json:"a2a,omitempty"`
}

// TeamMemberStatus describes the observed state of a single Agent in the Team.
type TeamMemberStatus struct {
	// Agent is the name of the Agent resource.
	Agent string `json:"agent"`

	// Hosts lists the workload kinds hosted by this Agent (jobs, sessions, or both).
	// +optional
	Hosts []AgentHost `json:"hosts,omitempty"`

	// Ready indicates whether the Agent is ready.
	Ready bool `json:"ready"`

	// Suspended indicates whether the Agent is suspended.
	Suspended bool `json:"suspended,omitempty"`

	// ActiveJobs is the number of active jobs on this Agent.
	ActiveJobs int32 `json:"activeJobs,omitempty"`

	// Sessions is the number of active sessions on this Agent.
	Sessions int32 `json:"sessions,omitempty"`
}

// TeamCRStatus defines the observed state of a Team.
type TeamCRStatus struct {
	// Members lists the Agents currently belonging to this Team.
	// +optional
	Members []TeamMemberStatus `json:"members,omitempty"`

	// JobAgents is the count of Agents in this Team that host jobs.
	// +optional
	JobAgents int32 `json:"jobAgents,omitempty"`

	// SessionAgents is the count of Agents in this Team that host sessions.
	// +optional
	SessionAgents int32 `json:"sessionAgents,omitempty"`

	// Conditions represent the latest available observations of the Team's state.
	// Standard conditions: Ready, MembersReady, A2AReady.
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// ObservedGeneration is the most recent generation observed by the controller.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=tm
// +kubebuilder:printcolumn:name="Display Name",type=string,JSONPath=`.spec.displayName`
// +kubebuilder:printcolumn:name="Jobs",type=integer,JSONPath=`.status.jobAgents`
// +kubebuilder:printcolumn:name="Sessions",type=integer,JSONPath=`.status.sessionAgents`
// +kubebuilder:printcolumn:name="Ready",type=string,JSONPath=`.status.conditions[?(@.type=="Ready")].status`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// Team is the Schema for the teams API.
type Team struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   TeamSpec     `json:"spec,omitempty"`
	Status TeamCRStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// TeamList contains a list of Team.
type TeamList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Team `json:"items"`
}
