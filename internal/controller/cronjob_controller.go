// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	stderrors "errors"
	"fmt"
	"sort"
	"time"

	"github.com/robfig/cron/v3"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	utilrand "k8s.io/apimachinery/pkg/util/rand"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/logging"
)

const (
	// MaxMissedSchedules is the maximum number of missed cron schedules to track
	// before resetting. Prevents infinite loops during clock skew or long suspends.
	MaxMissedSchedules = 100
)

// jobAdmissionRefused is returned by createJob when the API server refuses
// the Job at admission (for example the provider quota refusal by the
// admission policy). The CronJob records it as a skipped run; the next
// schedule tries again.
type jobAdmissionRefused struct {
	message string
}

func (e *jobAdmissionRefused) Error() string {
	return e.message
}

// CronJobReconciler reconciles a CronJob object
type CronJobReconciler struct {
	client.Client
	Scheme   *runtime.Scheme
	Recorder events.EventRecorder
}

// +kubebuilder:rbac:groups=kubeadp.io,resources=cronjobs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups=kubeadp.io,resources=cronjobs/status,verbs=get;update;patch
// +kubebuilder:rbac:groups=kubeadp.io,resources=cronjobs/finalizers,verbs=update
// +kubebuilder:rbac:groups=kubeadp.io,resources=jobs,verbs=get;list;watch;create;update;patch;delete
// +kubebuilder:rbac:groups="",resources=events,verbs=create;patch

// Reconcile is part of the main kubernetes reconciliation loop
func (r *CronJobReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := log.FromContext(ctx)

	// Get CronJob
	cronJob := &kubeadpv1alpha1.CronJob{}
	if err := r.Get(ctx, req.NamespacedName, cronJob); err != nil {
		if errors.IsNotFound(err) {
			return ctrl.Result{}, nil
		}
		return ctrl.Result{}, err
	}

	// Parse the cron schedule
	sched, err := r.parseSchedule(cronJob)
	if err != nil {
		logReconcileFailure(log, err, "parse the cron schedule", cronJob, logging.Str("schedule", cronJob.Spec.Schedule), logging.Action("gave-up"), logging.Hint("fix the spec.schedule of the CronJob"))
		r.setCondition(cronJob, ConditionReady, metav1.ConditionFalse, "InvalidSchedule", fmt.Sprintf("Invalid cron schedule: %v", err))
		if statusErr := r.Status().Update(ctx, cronJob); statusErr != nil {
			logReconcileFailure(log, statusErr, "update the CronJob status", cronJob)
		}
		return ctrl.Result{}, nil // Don't requeue, schedule is invalid
	}

	// List all child Jobs owned by this CronJob
	childJobs, err := r.ListChildJobs(ctx, cronJob)
	if err != nil {
		return ctrl.Result{}, err
	}

	// Consume the manual-trigger annotation before mutating status in
	// memory: the patch response replaces the object and would drop the
	// unsaved status changes.
	triggerPending := cronJob.Annotations != nil &&
		cronJob.Annotations[kubeadpv1alpha1.CronJobTriggerAnnotation] == "true"
	if triggerPending {
		if err := r.consumeTriggerAnnotation(ctx, cronJob); err != nil {
			return ctrl.Result{}, err
		}
	}

	// Categorize child Jobs
	var activeJobs, finishedJobs []*kubeadpv1alpha1.Job
	for i := range childJobs {
		t := &childJobs[i]
		if isJobFinished(t.Status.Phase) {
			finishedJobs = append(finishedJobs, t)
		} else {
			activeJobs = append(activeJobs, t)
		}
	}

	// Update lastSuccessfulTime from finished jobs
	r.updateLastSuccessfulTime(cronJob, finishedJobs)

	// Calculate and set next schedule time
	now := time.Now()
	nextScheduleTime := sched.Next(now)
	cronJob.Status.NextScheduleTime = &metav1.Time{Time: nextScheduleTime}

	// Update active count and refs
	cronJob.Status.Active = int32(len(activeJobs)) //nolint:gosec // activeJobs count is bounded by maxRetainedJobs (default 10)
	cronJob.Status.ActiveRefs = make([]corev1.ObjectReference, 0, len(activeJobs))
	for _, t := range activeJobs {
		cronJob.Status.ActiveRefs = append(cronJob.Status.ActiveRefs, corev1.ObjectReference{
			Kind:      "Job",
			Name:      t.Name,
			Namespace: t.Namespace,
			UID:       t.UID,
		})
	}

	// Check if suspended. A trigger annotation set while suspended is
	// consumed (dropped) above so it cannot leak and fire after a resume.
	if cronJob.Spec.Suspend != nil && *cronJob.Spec.Suspend {
		log.V(1).Info("CronJob is suspended, skipping scheduling")
		r.setCondition(cronJob, ConditionReady, metav1.ConditionFalse, "Suspended", "CronJob is suspended")
		cronJob.Status.NextScheduleTime = nil
		if statusErr := r.Status().Update(ctx, cronJob); statusErr != nil {
			return ctrl.Result{}, statusErr
		}
		return ctrl.Result{}, nil
	}

	// Handle manual trigger annotation through the same gate as the
	// scheduled path (retained limit + concurrency policy).
	if triggerPending {
		log.Info("manual trigger detected")

		reason, message, err := r.decideJobCreation(ctx, cronJob, childJobs)
		if err != nil {
			return ctrl.Result{}, err
		}
		if reason != "" {
			status := metav1.ConditionTrue
			eventType := corev1.EventTypeNormal
			if reason == "MaxRetainedJobsReached" {
				status = metav1.ConditionFalse
				eventType = corev1.EventTypeWarning
			}
			r.setCondition(cronJob, ConditionReady, status, reason, message)
			r.Recorder.Eventf(cronJob, nil, eventType, reason, "Trigger", "%s", message)
		} else if created, err := r.createJob(ctx, cronJob, now, true); err != nil {
			var refused *jobAdmissionRefused
			if !stderrors.As(err, &refused) {
				return ctrl.Result{}, err
			}
			// The run was refused at admission (provider quota): record it as
			// a skipped run. The trigger is already consumed; the next trigger
			// or schedule tries again.
			r.setCondition(cronJob, ConditionReady, metav1.ConditionFalse, "RunSkipped", refused.message)
			r.Recorder.Eventf(cronJob, nil, corev1.EventTypeWarning, "RunSkipped", "Trigger",
				"Triggered run skipped: %s", refused.message)
		} else if created {
			cronJob.Status.LastScheduleTime = &metav1.Time{Time: now}
			cronJob.Status.TotalExecutions++
			r.setCondition(cronJob, ConditionReady, metav1.ConditionTrue, "Scheduled", "Job created successfully")
			r.Recorder.Eventf(cronJob, nil, corev1.EventTypeNormal, "Triggered", "CreateJob", "Manually triggered Job creation")
		}

		if statusErr := r.Status().Update(ctx, cronJob); statusErr != nil {
			return ctrl.Result{}, statusErr
		}
		return ctrl.Result{}, nil // Will be re-reconciled due to annotation removal
	}

	// Determine missed schedules
	scheduledTime, missedCount := r.getMostRecentScheduleTime(cronJob, sched, now)

	if scheduledTime == nil {
		// No schedule due yet. Preserve an active blocking condition
		// (ActiveJobExists / MaxRetainedJobsReached) until the block clears.
		if cond := meta.FindStatusCondition(cronJob.Status.Conditions, ConditionReady); cond != nil &&
			(cond.Reason == "ActiveJobExists" || cond.Reason == "MaxRetainedJobsReached") {
			reason, message, err := r.decideJobCreation(ctx, cronJob, childJobs)
			if err != nil {
				return ctrl.Result{}, err
			}
			if reason != "" {
				status := metav1.ConditionTrue
				if reason == "MaxRetainedJobsReached" {
					status = metav1.ConditionFalse
				}
				r.setCondition(cronJob, ConditionReady, status, reason, message)
				if statusErr := r.Status().Update(ctx, cronJob); statusErr != nil {
					return ctrl.Result{}, statusErr
				}
				return ctrl.Result{RequeueAfter: time.Until(nextScheduleTime)}, nil
			}
		}
		r.setCondition(cronJob, ConditionReady, metav1.ConditionTrue, "Scheduled", "Waiting for next schedule")
		if statusErr := r.Status().Update(ctx, cronJob); statusErr != nil {
			return ctrl.Result{}, statusErr
		}
		return ctrl.Result{RequeueAfter: time.Until(nextScheduleTime)}, nil
	}

	// Check starting deadline
	if cronJob.Spec.StartingDeadlineSeconds != nil {
		deadline := scheduledTime.Add(time.Duration(*cronJob.Spec.StartingDeadlineSeconds) * time.Second)
		if now.After(deadline) {
			log.Info("missed starting deadline", "scheduledTime", scheduledTime, "deadline", deadline)
			r.Recorder.Eventf(cronJob, nil, corev1.EventTypeWarning, "MissedDeadline", "Schedule",
				"Missed starting deadline for schedule at %s (deadline: %ds)", scheduledTime.Format(time.RFC3339), *cronJob.Spec.StartingDeadlineSeconds)
			r.setCondition(cronJob, ConditionReady, metav1.ConditionTrue, "MissedDeadline", "Missed starting deadline, waiting for next schedule")
			if statusErr := r.Status().Update(ctx, cronJob); statusErr != nil {
				return ctrl.Result{}, statusErr
			}
			return ctrl.Result{RequeueAfter: time.Until(nextScheduleTime)}, nil
		}
	}

	if missedCount > MaxMissedSchedules {
		// Too many missed schedules — likely clock skew or long suspend. Reset.
		log.Info("too many missed schedules, resetting", "missed", missedCount)
		r.Recorder.Eventf(cronJob, nil, corev1.EventTypeWarning, "TooManyMissed", "Schedule",
			"Missed %d schedules, resetting to next future schedule", missedCount)
		cronJob.Status.LastScheduleTime = &metav1.Time{Time: now}
		r.setCondition(cronJob, ConditionReady, metav1.ConditionTrue, "Scheduled", "Reset after too many missed schedules")
		if statusErr := r.Status().Update(ctx, cronJob); statusErr != nil {
			return ctrl.Result{}, statusErr
		}
		return ctrl.Result{RequeueAfter: time.Until(nextScheduleTime)}, nil
	}

	// Check maxRetainedJobs and ConcurrencyPolicy (shared with the manual
	// trigger path)
	reason, message, err := r.decideJobCreation(ctx, cronJob, childJobs)
	if err != nil {
		return ctrl.Result{}, err
	}
	if reason == "MaxRetainedJobsReached" {
		log.Info("maxRetainedJobs reached, skipping Job creation")
		r.setCondition(cronJob, ConditionReady, metav1.ConditionFalse, reason, message)
		r.Recorder.Eventf(cronJob, nil, corev1.EventTypeWarning, reason, "Schedule", "%s", message)
		if statusErr := r.Status().Update(ctx, cronJob); statusErr != nil {
			return ctrl.Result{}, statusErr
		}
		// Requeue periodically to check if cleanup has freed space
		return ctrl.Result{RequeueAfter: 30 * time.Second}, nil
	}
	if reason == "ActiveJobExists" {
		log.V(1).Info("concurrency policy Forbid: active Job exists, skipping")
		r.setCondition(cronJob, ConditionReady, metav1.ConditionTrue, reason, message)
		r.Recorder.Eventf(cronJob, nil, corev1.EventTypeNormal, "JobStillActive", "Schedule", "%s", message)
		if statusErr := r.Status().Update(ctx, cronJob); statusErr != nil {
			return ctrl.Result{}, statusErr
		}
		return ctrl.Result{RequeueAfter: time.Until(nextScheduleTime)}, nil
	}

	// Create the scheduled Job
	created, err := r.createJob(ctx, cronJob, *scheduledTime, false)
	var refused *jobAdmissionRefused
	switch {
	case stderrors.As(err, &refused):
		// The run was refused at admission (provider quota): record it as a
		// skipped run, mark the schedule as consumed (no retry in the loop)
		// and try again on the next schedule.
		log.Info("scheduled run skipped at admission", "reason", refused.message)
		cronJob.Status.LastScheduleTime = &metav1.Time{Time: *scheduledTime}
		r.setCondition(cronJob, ConditionReady, metav1.ConditionFalse, "RunSkipped", refused.message)
		r.Recorder.Eventf(cronJob, nil, corev1.EventTypeWarning, "RunSkipped", "Schedule",
			"Run at %s skipped: %s", scheduledTime.Format(time.RFC3339), refused.message)
	case err != nil:
		return ctrl.Result{}, err
	default:
		// Update status only if a new Job was actually created
		cronJob.Status.LastScheduleTime = &metav1.Time{Time: *scheduledTime}
		if created {
			cronJob.Status.TotalExecutions++
		}
		r.setCondition(cronJob, ConditionReady, metav1.ConditionTrue, "Scheduled", "Job created successfully")
	}

	if statusErr := r.Status().Update(ctx, cronJob); statusErr != nil {
		return ctrl.Result{}, statusErr
	}

	return ctrl.Result{RequeueAfter: time.Until(nextScheduleTime)}, nil
}

// parseSchedule parses the cron schedule with optional timezone.
func (r *CronJobReconciler) parseSchedule(cronJob *kubeadpv1alpha1.CronJob) (cron.Schedule, error) {
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

	if cronJob.Spec.TimeZone != nil && *cronJob.Spec.TimeZone != "" {
		loc, err := time.LoadLocation(*cronJob.Spec.TimeZone)
		if err != nil {
			return nil, fmt.Errorf("invalid timezone %q: %w", *cronJob.Spec.TimeZone, err)
		}
		sched, err := parser.Parse(cronJob.Spec.Schedule)
		if err != nil {
			return nil, err
		}
		return &cronScheduleWithTZ{Schedule: sched, loc: loc}, nil
	}

	return parser.Parse(cronJob.Spec.Schedule)
}

// cronScheduleWithTZ wraps a cron.Schedule to compute next times in a specific timezone.
type cronScheduleWithTZ struct {
	cron.Schedule
	loc *time.Location
}

func (s *cronScheduleWithTZ) Next(t time.Time) time.Time {
	return s.Schedule.Next(t.In(s.loc))
}

// ListChildJobs returns all child Jobs of the CronJob (labelled with the
// CronJob name).
func (r *CronJobReconciler) ListChildJobs(ctx context.Context, cronJob *kubeadpv1alpha1.CronJob) ([]kubeadpv1alpha1.Job, error) {
	return ListChildJobs(ctx, r.Client, cronJob)
}

// ListChildJobs returns all child Jobs of the CronJob (labelled with the
// CronJob name).
func ListChildJobs(ctx context.Context, c client.Client, cronJob *kubeadpv1alpha1.CronJob) ([]kubeadpv1alpha1.Job, error) {
	jobList := &kubeadpv1alpha1.JobList{}
	if err := c.List(ctx, jobList,
		client.InNamespace(cronJob.Namespace),
		client.MatchingLabels{kubeadpv1alpha1.CronJobLabelKey: cronJob.Name},
	); err != nil {
		return nil, fmt.Errorf("failed to list child Jobs: %w", err)
	}
	return jobList.Items, nil
}

// IsAtRetainedLimit checks if the number of child Jobs has reached
// maxRetainedJobs.
func IsAtRetainedLimit(cronJob *kubeadpv1alpha1.CronJob, childJobs []kubeadpv1alpha1.Job) bool {
	if cronJob.Spec.MaxRetainedJobs == nil {
		return false
	}
	return int32(len(childJobs)) >= *cronJob.Spec.MaxRetainedJobs //nolint:gosec // childJobs count is bounded by maxRetainedJobs
}

// TriggerPrecheck reports whether a manual trigger of the CronJob would be
// skipped and why (reason + message). It mirrors the gates of the reconcile
// path: a suspended CronJob, the retained limit, and a Forbid concurrency
// policy with an active child Job. An empty reason means a Job will be
// created (or, with Replace, active Jobs will be stopped first).
func TriggerPrecheck(ctx context.Context, c client.Client, cronJob *kubeadpv1alpha1.CronJob) (reason, message string, err error) {
	if cronJob.Spec.Suspend != nil && *cronJob.Spec.Suspend {
		return "Suspended", "CronJob is suspended", nil
	}
	childJobs, err := ListChildJobs(ctx, c, cronJob)
	if err != nil {
		return "", "", err
	}
	if IsAtRetainedLimit(cronJob, childJobs) {
		return "MaxRetainedJobsReached", fmt.Sprintf("Cannot create Jobs: %d/%d retained Jobs",
			len(childJobs), *cronJob.Spec.MaxRetainedJobs), nil
	}
	var active int
	for i := range childJobs {
		if !isJobFinished(childJobs[i].Status.Phase) {
			active++
		}
	}
	if active > 0 && effectiveConcurrencyPolicy(cronJob) == kubeadpv1alpha1.ForbidConcurrent {
		return "ActiveJobExists", fmt.Sprintf("%d active Job(s) (concurrencyPolicy: Forbid)", active), nil
	}
	return "", "", nil
}

// effectiveConcurrencyPolicy returns the concurrency policy in effect,
// treating an empty value as Forbid (the API default, which clients without
// CRD defaults may not carry).
func effectiveConcurrencyPolicy(cronJob *kubeadpv1alpha1.CronJob) kubeadpv1alpha1.ConcurrencyPolicy {
	if cronJob.Spec.ConcurrencyPolicy == "" {
		return kubeadpv1alpha1.ForbidConcurrent
	}
	return cronJob.Spec.ConcurrencyPolicy
}

// consumeTriggerAnnotation removes the manual-trigger annotation. The spec
// change is applied with a patch (a no-op once the annotation is gone). Call
// it before mutating status in memory: the patch response replaces the
// object and would drop unsaved status changes.
func (r *CronJobReconciler) consumeTriggerAnnotation(ctx context.Context, cronJob *kubeadpv1alpha1.CronJob) error {
	patch := client.MergeFrom(cronJob.DeepCopy())
	delete(cronJob.Annotations, kubeadpv1alpha1.CronJobTriggerAnnotation)
	return r.Patch(ctx, cronJob, patch)
}

// decideJobCreation applies the shared creation gates for both the scheduled
// and the manual-trigger path: the retained limit and the concurrency policy
// (Forbid skips, Replace stops the active Jobs first, Allow proceeds). It
// returns a non-empty reason + message when Job creation must be skipped.
func (r *CronJobReconciler) decideJobCreation(ctx context.Context, cronJob *kubeadpv1alpha1.CronJob, childJobs []kubeadpv1alpha1.Job) (reason, message string, err error) {
	if IsAtRetainedLimit(cronJob, childJobs) {
		return "MaxRetainedJobsReached", fmt.Sprintf("Cannot create Jobs: %d/%d retained Jobs",
			len(childJobs), *cronJob.Spec.MaxRetainedJobs), nil
	}
	var activeJobs []*kubeadpv1alpha1.Job
	for i := range childJobs {
		if !isJobFinished(childJobs[i].Status.Phase) {
			activeJobs = append(activeJobs, &childJobs[i])
		}
	}
	if len(activeJobs) == 0 {
		return "", "", nil
	}
	switch effectiveConcurrencyPolicy(cronJob) {
	case kubeadpv1alpha1.ForbidConcurrent:
		return "ActiveJobExists", fmt.Sprintf("%d active Job(s) (concurrencyPolicy: Forbid)", len(activeJobs)), nil
	case kubeadpv1alpha1.ReplaceConcurrent:
		for _, activeJob := range activeJobs {
			if err := r.stopJob(ctx, activeJob); err != nil {
				return "", "", fmt.Errorf("failed to stop active Job %s: %w", activeJob.Name, err)
			}
		}
		r.Recorder.Eventf(cronJob, nil, corev1.EventTypeNormal, "ReplacedJobs", "Schedule",
			"Stopped %d active Job(s) for replacement (concurrencyPolicy: Replace)", len(activeJobs))
	}
	return "", "", nil
}

// getMostRecentScheduleTime returns the most recent unmet schedule time and how many were missed.
// Returns nil if no schedule is due yet.
func (r *CronJobReconciler) getMostRecentScheduleTime(
	cronJob *kubeadpv1alpha1.CronJob, sched cron.Schedule, now time.Time,
) (*time.Time, int64) {
	// Use the later of: creation time or last schedule time
	earliestTime := cronJob.CreationTimestamp.Time
	if cronJob.Status.LastScheduleTime != nil {
		earliestTime = cronJob.Status.LastScheduleTime.Time
	}

	var missedCount int64
	var mostRecent *time.Time

	t := sched.Next(earliestTime)
	for !t.After(now) {
		tCopy := t
		mostRecent = &tCopy
		missedCount++
		t = sched.Next(t)

		// Safety: prevent infinite loop
		if missedCount > MaxMissedSchedules {
			break
		}
	}

	return mostRecent, missedCount
}

// createJob creates a new Job from the CronJob's jobTemplate. The name is
// `<cronjob>-<unix seconds>` of the (schedule or trigger) time; with
// uniqueOnCollision a name collision is retried once with a random suffix so
// that two manual triggers in the same second both create a Job. Without it
// (the scheduled path) a collision is treated as an already-created Job,
// preserving same-tick idempotency. Returns true if a new Job was created.
func (r *CronJobReconciler) createJob(ctx context.Context, cronJob *kubeadpv1alpha1.CronJob, scheduledTime time.Time, uniqueOnCollision bool) (bool, error) {
	log := log.FromContext(ctx)

	// Build labels: merge template labels with CronJob tracking label
	labels := make(map[string]string)
	for k, v := range cronJob.Spec.JobTemplate.Metadata.Labels {
		labels[k] = v
	}
	labels[kubeadpv1alpha1.CronJobLabelKey] = cronJob.Name

	// Build annotations from template
	annotations := make(map[string]string)
	for k, v := range cronJob.Spec.JobTemplate.Metadata.Annotations {
		annotations[k] = v
	}

	attempts := 1
	if uniqueOnCollision {
		attempts = 2
	}
	for i := 0; i < attempts; i++ {
		jobName := fmt.Sprintf("%s-%d", cronJob.Name, scheduledTime.Unix())
		if i > 0 {
			jobName = fmt.Sprintf("%s-%s", jobName, utilrand.String(5))
		}

		job := &kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Name:        jobName,
				Namespace:   cronJob.Namespace,
				Labels:      labels,
				Annotations: annotations,
				OwnerReferences: []metav1.OwnerReference{
					*metav1.NewControllerRef(cronJob, kubeadpv1alpha1.GroupVersion.WithKind("CronJob")),
				},
			},
			Spec: *cronJob.Spec.JobTemplate.Spec.DeepCopy(),
		}

		if err := r.Create(ctx, job); err != nil {
			if errors.IsAlreadyExists(err) {
				if i+1 < attempts {
					log.V(1).Info("Job name collision, retrying with random suffix", "job", jobName)
					continue
				}
				log.V(1).Info("Job already exists, skipping creation", "job", jobName)
				return false, nil
			}
			// An admission refusal (for example the provider quota denial by
			// the admission policy) is not transient: it must not be retried
			// in the reconcile loop. The caller records the skipped run and
			// the next schedule tries again.
			var statusErr *errors.StatusError
			if stderrors.As(err, &statusErr) && statusErr.ErrStatus.Message != "" &&
				(statusErr.ErrStatus.Reason == metav1.StatusReasonForbidden || statusErr.ErrStatus.Reason == metav1.StatusReasonInvalid) {
				return false, &jobAdmissionRefused{message: statusErr.ErrStatus.Message}
			}
			r.Recorder.Eventf(cronJob, nil, corev1.EventTypeWarning, "JobCreationFailed", "CreateJob",
				"Failed to create Job %s: %v", jobName, err)
			return false, fmt.Errorf("failed to create Job %s: %w", jobName, err)
		}

		log.Info("created scheduled Job", "job", jobName)
		r.Recorder.Eventf(cronJob, nil, corev1.EventTypeNormal, "JobCreated", "CreateJob",
			"Created Job %s", jobName)
		return true, nil
	}
	return false, nil
}

// stopJob stops a Job by adding the stop annotation.
func (r *CronJobReconciler) stopJob(ctx context.Context, job *kubeadpv1alpha1.Job) error {
	if job.Annotations == nil {
		job.Annotations = make(map[string]string)
	}
	job.Annotations[AnnotationStop] = "true"
	return r.Update(ctx, job)
}

// updateLastSuccessfulTime updates lastSuccessfulTime from completed child Jobs.
func (r *CronJobReconciler) updateLastSuccessfulTime(cronJob *kubeadpv1alpha1.CronJob, finishedJobs []*kubeadpv1alpha1.Job) {
	// Sort by completion time descending
	sort.Slice(finishedJobs, func(i, j int) bool {
		ti := finishedJobs[i].Status.CompletionTime
		tj := finishedJobs[j].Status.CompletionTime
		if ti == nil {
			return false
		}
		if tj == nil {
			return true
		}
		return ti.After(tj.Time)
	})

	for _, t := range finishedJobs {
		if t.Status.Phase == kubeadpv1alpha1.JobPhaseCompleted &&
			meta.IsStatusConditionTrue(t.Status.Conditions, kubeadpv1alpha1.ConditionTypeSucceeded) &&
			t.Status.CompletionTime != nil {
			cronJob.Status.LastSuccessfulTime = t.Status.CompletionTime
			break
		}
	}
}

// setCondition sets a condition on the CronJob status.
func (r *CronJobReconciler) setCondition(cronJob *kubeadpv1alpha1.CronJob, condType string, status metav1.ConditionStatus, reason, message string) {
	meta.SetStatusCondition(&cronJob.Status.Conditions, metav1.Condition{
		Type:               condType,
		Status:             status,
		ObservedGeneration: cronJob.Generation,
		Reason:             reason,
		Message:            message,
	})
}

// SetupWithManager sets up the controller with the Manager.
func (r *CronJobReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&kubeadpv1alpha1.CronJob{}).
		Owns(&kubeadpv1alpha1.Job{}).
		Complete(r)
}
