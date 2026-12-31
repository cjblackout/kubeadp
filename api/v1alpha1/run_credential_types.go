// Copyright Contributors to the kubeadp project

package v1alpha1

// RunCredentialOrigin identifies where an effective run credential came from.
type RunCredentialOrigin string

const (
	// RunCredentialOriginProject means the credential came from the run's Project.
	RunCredentialOriginProject RunCredentialOrigin = "project"
	// RunCredentialOriginSession means the credential came from the AgentSession spec.
	RunCredentialOriginSession RunCredentialOrigin = "session"
	// RunCredentialOriginJob means the credential came from the Job spec.
	RunCredentialOriginJob RunCredentialOrigin = "job"
)

// RunCredentialState reports the delivery state of a single effective credential.
type RunCredentialState string

const (
	RunCredentialStateDelivered RunCredentialState = "Delivered"
	RunCredentialStatePending   RunCredentialState = "Pending"
	RunCredentialStateMissing   RunCredentialState = "Missing"
	RunCredentialStateInvalid   RunCredentialState = "Invalid"
)

// RunCredentialStatus reports the effective metadata and origin of a credential
// delivered to a single run. Secret values are never stored here.
type RunCredentialStatus struct {
	// Name is the credential name.
	Name string `json:"name"`

	// Origin records whether the credential came from project, session, or job.
	Origin RunCredentialOrigin `json:"origin"`

	// SecretName is the referenced Kubernetes Secret name.
	SecretName string `json:"secretName"`

	// Key is the referenced Secret key, if a single key was selected.
	// +optional
	Key string `json:"key,omitempty"`

	// Env is the environment variable name exposed to the run, if any.
	// +optional
	Env string `json:"env,omitempty"`

	// MountPath is the requested file or directory path, if any.
	// +optional
	MountPath string `json:"mountPath,omitempty"`

	// State is the delivery state of this credential.
	State RunCredentialState `json:"state"`

	// Message explains a pending, missing, or invalid credential (never a value).
	// +optional
	Message string `json:"message,omitempty"`
}

// RunCredentialsCondition is the condition type reporting delivery of per-run credentials.
const RunCredentialsCondition = "Credentials"
