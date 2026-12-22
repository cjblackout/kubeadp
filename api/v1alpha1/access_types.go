// Copyright Contributors to the kubeadp project

package v1alpha1

// AccessRoleKind is the kind of role an access entry binds.
// +kubebuilder:validation:Enum=Role;ClusterRole
type AccessRoleKind string

const (
	// AccessRoleKindRole binds a namespaced Role to the run's ServiceAccount.
	AccessRoleKindRole AccessRoleKind = "Role"
	// AccessRoleKindClusterRole binds a ClusterRole to the run's ServiceAccount.
	AccessRoleKindClusterRole AccessRoleKind = "ClusterRole"
)

// AccessRole references an existing Role or ClusterRole whose permissions are
// granted to the run's ServiceAccount.
type AccessRole struct {
	// Kind is the role kind: Role or ClusterRole.
	// +kubebuilder:validation:Required
	Kind AccessRoleKind `json:"kind"`
	// Name is the name of the Role or ClusterRole.
	// +kubebuilder:validation:Required
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Name string `json:"name"`
	// Namespace is required for a Role. For a ClusterRole it may be set to bind
	// the ClusterRole in that namespace only; when empty the ClusterRole is
	// bound cluster-wide.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Namespace string `json:"namespace,omitempty"`
}

// AccessRule declares one own permission granted to the run's ServiceAccount.
// When Namespace is set the operator creates a Role there; without it the
// operator creates a ClusterRole. Either way the created role is owned by this
// object and bound to its ServiceAccount only.
type AccessRule struct {
	// Namespace is the namespace for a namespaced Role. When empty the rule is
	// rendered as a ClusterRole.
	// +optional
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=253
	Namespace string `json:"namespace,omitempty"`
	// APIGroups lists the API groups the rule applies to. Empty means the core
	// group. "*" matches all groups.
	// +optional
	// +listType=atomic
	APIGroups []string `json:"apiGroups,omitempty"`
	// Resources lists the resources the rule applies to. "*" matches all.
	// +optional
	// +listType=atomic
	Resources []string `json:"resources,omitempty"`
	// ResourceNames restricts the rule to the named resource instances. Empty
	// matches all names.
	// +optional
	// +listType=atomic
	ResourceNames []string `json:"resourceNames,omitempty"`
	// Verbs lists the verbs the rule permits.
	// +optional
	// +listType=atomic
	Verbs []string `json:"verbs,omitempty"`
}

// AccessSpec declares the Kubernetes access a run is granted through its own
// ServiceAccount. It is not inherited by the runs of an Agent: an Agent
// declares its own access only.
type AccessSpec struct {
	// Roles binds existing Roles or ClusterRoles to the run's ServiceAccount.
	// +optional
	// +listType=atomic
	// +kubebuilder:validation:MaxItems=12
	Roles []AccessRole `json:"roles,omitempty"`
	// Rules declares own permissions rendered as a Role (with namespace) or
	// ClusterRole (without) owned by this object and bound to its
	// ServiceAccount.
	// +optional
	// +kubebuilder:validation:MaxItems=12
	Rules []AccessRule `json:"rules,omitempty"`
}

// HasRoles reports whether the spec requests any role bindings.
func (a *AccessSpec) HasRoles() bool {
	return a != nil && len(a.Roles) > 0
}

// HasRules reports whether the spec requests any own rules.
func (a *AccessSpec) HasRules() bool {
	return a != nil && len(a.Rules) > 0
}

// HasAccess reports whether the spec requests any access at all.
func (a *AccessSpec) HasAccess() bool {
	return a.HasRoles() || a.HasRules()
}

// AccessBindingState is the state of a single role binding or rule.
// +kubebuilder:validation:Enum=granted;pending;refused
type AccessBindingState string

const (
	// AccessBindingGranted means the binding exists and is current.
	AccessBindingGranted AccessBindingState = "granted"
	// AccessBindingPending means the binding does not exist yet but is expected.
	AccessBindingPending AccessBindingState = "pending"
	// AccessBindingRefused means the binding could not be created and the reason
	// is reported.
	AccessBindingRefused AccessBindingState = "refused"
)

// AccessBinding describes the observed state of one role binding or own-rule.
type AccessBinding struct {
	// Kind is the role kind for a role binding, or "Role"/"ClusterRole" for an
	// own rule depending on whether the rule carries a namespace.
	Kind AccessRoleKind `json:"kind"`
	// Name is the Role or ClusterRole name.
	Name string `json:"name"`
	// Namespace is the namespace in which a Role is bound, or the namespace in
	// which a ClusterRole is bound; empty for a cluster-wide binding.
	// +optional
	Namespace string `json:"namespace,omitempty"`
	// State is granted, pending or refused.
	State AccessBindingState `json:"state"`
	// Reason explains a refused or pending state.
	// +optional
	Reason string `json:"reason,omitempty"`
}

// AccessStatus reports the observed state of the access granted to a run.
type AccessStatus struct {
	// ServiceAccountName is the ServiceAccount created for the run.
	// +optional
	ServiceAccountName string `json:"serviceAccountName,omitempty"`
	// Bindings is the observed state of each requested role binding and rule.
	// +optional
	// +listType=atomic
	Bindings []AccessBinding `json:"bindings,omitempty"`
}

// AccessGranted is the name of the condition reflecting access bindings.
const AccessGranted = "AccessGranted"
