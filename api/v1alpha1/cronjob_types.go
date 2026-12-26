// Copyright Contributors to the kubeadp project

package v1alpha1

import (
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// ConcurrencyPolicy describes how the CronJob controller handles
// concurrent executions of Jobs created by a CronJob.
// +kubebuilder:validation:Enum=Allow;Forbid;Replace
type ConcurrencyPolicy string

const (
	// AllowConcurrent allows concurrent Job executions.
	AllowConcurrent ConcurrencyPolicy = "Allow"

	// ForbidConcurrent skips the new Job creation if the previous Job is still running.
	ForbidConcurrent ConcurrencyPolicy = "Forbid"

	// ReplaceConcurrent stops the currently running Job and creates a new one.
	ReplaceConcurrent ConcurrencyPolicy = "Replace"
)

const (
	// CronJobLabelKey is the label key added to Jobs created by a CronJob.
	// The value is the CronJob name.
	CronJobLabelKey = "kubeadp.io/cronjob"

	// CronJobTriggerAnnotation is the annotation key used to manually trigger
	// a CronJob to create a Job immediately.
	CronJobTriggerAnnotation = "kubeadp.io/trigger"
)

// +genclient
// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope="Namespaced",shortName=kcj
// +kubebuilder:printcolumn:JSONPath=`.spec.schedule`,name="Schedule",type=string
// +kubebuilder:printcolumn:JSONPath=`.spec.suspend`,name="Suspend",type=boolean
// +kubebuilder:printcolumn:JSONPath=`.status.active`,name="Active",type=integer,priority=1
// +kubebuilder:printcolumn:JSONPath=`.status.lastScheduleTime`,name="Last Schedule",type=date
// +kubebuilder:printcolumn:JSONPath=`.status.nextScheduleTime`,name="Next Schedule",type=date,priority=1
// +kubebuilder:printcolumn:JSONPath=`.metadata.creationTimestamp`,name="Age",type=date

// CronJob defines a scheduled Job execution.
// CronJob is a Job factory that creates Job objects on a cron schedule.
// It is analogous to Kubernetes CronJob, but creates Jobs instead of Jobs.
type CronJob struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	// Spec defines the desired state of CronJob
	Spec CronJobSpec `json:"spec"`

	// Status represents the current status of the CronJob
	// +optional
	Status CronJobStatus `json:"status,omitempty"`
}

// CronJobSpec defines the CronJob configuration.
type CronJobSpec struct {
	// Schedule in Cron format.
	// Uses standard 5-field cron syntax: minute hour day-of-month month day-of-week.
	//
	// Examples:
	//   "0 9 * * 1-5"   → Every weekday at 09:00
	//   "*/30 * * * *"  → Every 30 minutes
	//   "0 0 1 * *"     → First day of every month at midnight
	// +required
	Schedule string `json:"schedule"`

	// TimeZone is the IANA timezone for the cron schedule.
	// If not specified, UTC is used.
	//
	// Example: "Asia/Shanghai", "America/New_York", "Europe/London"
	// +optional
	TimeZone *string `json:"timeZone,omitempty"`

	// ConcurrencyPolicy specifies how to handle concurrent executions
	// of Jobs created by this CronJob.
	//
	// - "Allow": allows concurrent Job executions (multiple Jobs can run simultaneously)
	// - "Forbid": skips the new Job if the previous one is still running (default)
	// - "Replace": stops the running Job and creates a new one
	// +optional
	// +kubebuilder:default=Forbid
	ConcurrencyPolicy ConcurrencyPolicy `json:"concurrencyPolicy,omitempty"`

	// Suspend tells the controller to suspend subsequent executions.
	// Existing running Jobs are not affected. Defaults to false.
	// +optional
	Suspend *bool `json:"suspend,omitempty"`

	// StartingDeadlineSeconds is the deadline in seconds for starting
	// the Job if it misses its scheduled time for any reason.
	// Missed Jobs past this deadline are counted as missed and skipped.
	// If not specified, there is no deadline.
	// +optional
	// +kubebuilder:validation:Minimum=0
	StartingDeadlineSeconds *int64 `json:"startingDeadlineSeconds,omitempty"`

	// MaxRetainedJobs is the maximum number of child Jobs (in any state)
	// that can exist for this CronJob. When the limit is reached, new
	// scheduled Jobs are skipped until existing Jobs are cleaned up
	// (by global KubeadpConfig cleanup or manual deletion).
	//
	// This acts as a safety valve to prevent unbounded Job accumulation.
	// Defaults to 10.
	// +optional
	// +kubebuilder:default=10
	// +kubebuilder:validation:Minimum=1
	MaxRetainedJobs *int32 `json:"maxRetainedJobs,omitempty"`

	// SkipOnFailure controls what happens when a scheduled run is refused
	// at submission, for example by the provider-quota admission check.
	//
	// When true, a refused run creates no Job and is recorded on the
	// CronJob (condition and event) with the refusal message; the next
	// scheduled run tries again. When false (the default), the Job is
	// created as usual and the provider-quota gate at job start applies
	// (a Warn-mode Job is held, a Strict-mode Job fails).
	// +optional
	SkipOnFailure bool `json:"skipOnFailure,omitempty"`

	// JobTemplate is the template for Jobs created by this CronJob.
	// +required
	JobTemplate JobTemplateSpec `json:"jobTemplate"`
}

// JobTemplateSpec describes the Job that will be created by a CronJob.
type JobTemplateSpec struct {
	// Metadata is the metadata to apply to created Jobs.
	// Only labels and annotations are supported.
	// +optional
	Metadata JobTemplateMeta `json:"metadata,omitempty"`

	// Spec is the JobSpec for created Jobs.
	// +kubebuilder:validation:XValidation:rule="has(self.agentRef)",message="agentRef is required: a job runs on an Agent"
	// +kubebuilder:validation:XValidation:rule="has(self.project)",message="project is required: a job runs in a Project"
	// +kubebuilder:validation:XValidation:rule="has(self.model) && size(self.model) > 0",message="model is required: a job names its model"
	// +required
	Spec JobSpec `json:"spec"`
}

// JobTemplateMeta is a subset of metav1.ObjectMeta for Job templates.
// Only labels and annotations are supported; other metadata fields are
// controlled by the CronJob controller.
type JobTemplateMeta struct {
	// Labels to apply to the created Job.
	// +optional
	Labels map[string]string `json:"labels,omitempty"`

	// Annotations to apply to the created Job.
	// +optional
	Annotations map[string]string `json:"annotations,omitempty"`
}

// CronJobStatus defines the observed state of CronJob.
type CronJobStatus struct {
	// Active is the number of currently active (Pending/Queued/Running) Jobs
	// created by this CronJob.
	// +optional
	Active int32 `json:"active,omitempty"`

	// ActiveRefs is the list of references to currently active Jobs.
	// +optional
	ActiveRefs []corev1.ObjectReference `json:"activeRefs,omitempty"`

	// LastScheduleTime is the last time a Job was successfully scheduled
	// (created) by this CronJob.
	// +optional
	LastScheduleTime *metav1.Time `json:"lastScheduleTime,omitempty"`

	// LastSuccessfulTime is the last time a Job created by this CronJob
	// completed successfully (phase = Completed).
	// +optional
	LastSuccessfulTime *metav1.Time `json:"lastSuccessfulTime,omitempty"`

	// NextScheduleTime is the next calculated schedule time.
	// +optional
	NextScheduleTime *metav1.Time `json:"nextScheduleTime,omitempty"`

	// TotalExecutions is the total number of Jobs created by this CronJob
	// since its creation.
	// +optional
	TotalExecutions int64 `json:"totalExecutions,omitempty"`

	// Conditions represent the latest available observations of the CronJob's state.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
}

// +k8s:deepcopy-gen:interfaces=k8s.io/apimachinery/pkg/runtime.Object

// CronJobList contains a list of CronJob
type CronJobList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []CronJob `json:"items"`
}
