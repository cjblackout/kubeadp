// Copyright Contributors to the kubeadp project

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// A2APolicyEffect is the decision a matching A2APolicy rule renders.
// +kubebuilder:validation:Enum=Allow;Deny
type A2APolicyEffect string

const (
	// A2APolicyEffectAllow permits the action when the rule matches.
	A2APolicyEffectAllow A2APolicyEffect = "Allow"
	// A2APolicyEffectDeny forbids the action when the rule matches. Deny wins
	// over any Allow rule; a principal with no matching Allow is denied
	// (SPEC §7.4: "deny wins, no allow = deny").
	A2APolicyEffectDeny A2APolicyEffect = "Deny"
)

// A2APolicyAction is an action a principal may perform in the mesh. The set is
// the data-plane PEP action list of SPEC §7.9: message plane actions
// (send, reply, read-task, list), the interrupt escalation (SPEC §7.6:
// "interrupt is a policy action") and the job actions the operator authorizes
// for cluster-plane job control (jobs:start, jobs:control).
// +kubebuilder:validation:Enum=send;reply;read-task;list;interrupt;jobs:start;jobs:control
type A2APolicyAction string

// A2APrincipalSelector selects a set of principals (an Agent, an AgentSession
// or a Job) on one side of a rule. Empty fields match anything; labels use the
// agent's labels.
// +kubebuilder:validation:XValidation:rule="has(self.team) || has(self.agent) || has(self.role) || has(self.principalKind) || has(self.labels) || has(self.spiffe)",message="an A2A principal selector must match on at least one field"
type A2APrincipalSelector struct {
	// Team matches principals whose hosting Agent belongs to this Team
	// (the Agent's spec.teamRef).
	// +optional
	Team string `json:"team,omitempty"`

	// Agent matches the principal's hosting Agent by name.
	// +optional
	Agent string `json:"agent,omitempty"`

	// Role matches the hosting Agent's role (worker or orchestrator).
	// +optional
	Role string `json:"role,omitempty"`

	// PrincipalKind matches the principal kind: agent, session or job.
	// +optional
	// +kubebuilder:validation:Enum=agent;session;job
	PrincipalKind string `json:"principalKind,omitempty"`

	// Labels matches the hosting Agent's labels.
	// +optional
	Labels map[string]string `json:"labels,omitempty"`

	// Spiffe matches the principal's SPIFFE ID (glob) when the cluster maps
	// ServiceAccounts to SPIFFE identities.
	// +optional
	Spiffe string `json:"spiffe,omitempty"`
}

// A2APolicyRateLimit overrides the default per-(sender, recipient) rate budget
// of SPEC §7.6 (token bucket capacity 5, refill 1 per 6 s) for the principal
// and target the matching rule applies to.
type A2APolicyRateLimit struct {
	// PerSenderPerRecipient is the token bucket refill rate in requests per
	// minute. When unset, the default refill (1 per 6 s) applies.
	// +optional
	PerSenderPerRecipient *int32 `json:"perSenderPerRecipient,omitempty"`

	// Burst is the token bucket capacity. When unset, the default capacity (5)
	// applies.
	// +optional
	Burst *int32 `json:"burst,omitempty"`
}

// A2APolicyRule is a single authorization rule: a decision (Allow/Deny) for an
// action from a sender selector to a target selector, optionally gated by a CEL
// condition and carrying a rate-limit override for the (sender, target) pair.
type A2APolicyRule struct {
	// Name identifies the rule (used in audit and deny messages).
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`

	// Effect is the decision the rule renders when it matches: Allow or Deny.
	Effect A2APolicyEffect `json:"effect"`

	// From selects the sender principals the rule applies to. When unset the
	// rule matches any sender.
	// +optional
	From *A2APrincipalSelector `json:"from,omitempty"`

	// To selects the target principals the rule applies to. When unset the rule
	// matches any target.
	// +optional
	To *A2APrincipalSelector `json:"to,omitempty"`

	// Actions is the set of actions this rule governs. When empty the rule
	// governs every action.
	// +optional
	Actions []A2APolicyAction `json:"actions,omitempty"`

	// Skills restricts an Allow rule to the listed skills. A request that asks
	// for a skill outside this list is denied; Deny rules ignore this field.
	// +optional
	Skills []string `json:"skills,omitempty"`

	// When is a CEL expression evaluated against the verified claims and the
	// request (request.hop, request.size, request.time, request.state) and the
	// sender/target principals (sender.team, sender.role, sender.principalKind,
	// sender.namespace, sender.name, target.team, target.name, target.role).
	// The rule matches only when the expression evaluates to true. It is
	// evaluated sequentially with the sender filter and the target filter: all
	// three must match. An absent When matches always.
	// +optional
	When string `json:"when,omitempty"`

	// RateLimit overrides the default per-(sender, recipient) message rate
	// budget for the (sender, target) pair this rule matches (SPEC §7.6).
	// +optional
	RateLimit *A2APolicyRateLimit `json:"rateLimit,omitempty"`

	// TTL bounds how long the rule is active. After the TTL has elapsed the
	// rule is ignored by the compiler.
	// +kubebuilder:validation:Type=string
	// +kubebuilder:validation:Pattern=^([0-9]+(\.[0-9]+)?(ns|us|µs|ms|s|m|h))+$
	// +optional
	TTL *metav1.Duration `json:"ttl,omitempty"`
}

// A2APolicySpec defines the desired state of an A2APolicy.
type A2APolicySpec struct {
	// Rules is the ordered list of policy rules. They are evaluated in order
	// against every request; Deny always wins over Allow.
	Rules []A2APolicyRule `json:"rules"`
}

// A2APolicyCRStatus defines the observed state of an A2APolicy.
type A2APolicyCRStatus struct {
	// Conditions represent the latest available observations of the policy's
	// state. Standard condition: Ready (true when every rule is valid and
	// enforceable; false with a reason and message when a rule has an invalid
	// CEL expression or selector).
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`

	// ObservedGeneration is the most recent generation observed by the operator.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`

	// BundleRevision is the revision of the operator's policy bundle that this
	// policy's rules were compiled into (the last compile that included this
	// object). It lets an operator/daemon correlate a policy object with the
	// distributed bundle.
	// +optional
	BundleRevision int64 `json:"bundleRevision,omitempty"`

	// Error is a human-readable summary of the first problem that made the
	// policy not Ready. Empty when the policy is Ready.
	// +optional
	Error string `json:"error,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Namespaced,shortName=pol
// +kubebuilder:printcolumn:name="Rules",type=integer,JSONPath=`.spec.rules.length`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// A2APolicy is the Schema for the a2apolicies API.
type A2APolicy struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   A2APolicySpec     `json:"spec,omitempty"`
	Status A2APolicyCRStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// A2APolicyList contains a list of A2APolicy.
type A2APolicyList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []A2APolicy `json:"items"`
}
