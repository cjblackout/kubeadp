// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// A Job and the worker job it is bound to share one lifecycle: the Job holds a
// finalizer from the moment it knows the worker job id, and deleting the Job
// kills (when running) and cleans the worker job, unless the annotation
// kubeadp.io/retain-worker-job is "true". A Job created with spec.attach is
// bound to an existing worker job instead of starting one.

// ensureWorkerFinalizer adds the worker-job finalizer once the worker job id is known.
func (r *JobReconciler) ensureWorkerFinalizer(ctx context.Context, job *kubeadpv1alpha1.Job) error {
	if job.Status.JobID == "" || !job.DeletionTimestamp.IsZero() {
		return nil
	}
	if controllerutil.ContainsFinalizer(job, kubeadpv1alpha1.WorkerJobFinalizer) {
		return nil
	}
	controllerutil.AddFinalizer(job, kubeadpv1alpha1.WorkerJobFinalizer)
	return r.Update(ctx, job)
}

// reconcileJobAccess reconciles the Job's own access bindings, prunes revoked
// entries, reports status in status.access, and manages the access finalizer.
// It is called before the job is submitted to the worker.
func (r *JobReconciler) reconcileJobAccess(ctx context.Context, job *kubeadpv1alpha1.Job) error {
	hasFinalizer := controllerutil.ContainsFinalizer(job, AccessFinalizer)
	if !accessEnabled(job.Spec.Access) && !hasFinalizer && !hasExistingAccessStatus(job.Status.Access) {
		return nil
	}
	needsFinalizer := accessSpecNeedsFinalizer(job.Spec.Access, job.Namespace)
	if needsFinalizer && !hasFinalizer {
		controllerutil.AddFinalizer(job, AccessFinalizer)
		if err := r.Update(ctx, job); err != nil {
			return err
		}
		hasFinalizer = true
	}
	status, err := reconcileAccess(ctx, r.Client, r.Scheme, r.AccessConfig, job, job.Spec.Access, a2a.JobSAName(job.Name))
	if err != nil {
		return err
	}
	if !needsFinalizer && hasFinalizer {
		controllerutil.RemoveFinalizer(job, AccessFinalizer)
		if err := r.Update(ctx, job); err != nil {
			return err
		}
	}
	job.Status.Access = status
	setStatusConditionSanitized(&job.Status.Conditions, AccessGrantedCondition(status, job.Generation))
	return nil
}

// failJobForRefusedAccess cleans up any partially created bindings and marks
// the Job Failed with reason AccessRefused instead of waiting indefinitely.
func (r *JobReconciler) failJobForRefusedAccess(ctx context.Context, job *kubeadpv1alpha1.Job, reason string) (ctrl.Result, error) {
	clearRunAccessToken(ctx, r.Client, jobAccessTokenRun(job))
	if err := reconcileAccessCleanup(ctx, r.Client, job, job.Spec.Access); err != nil {
		return ctrl.Result{}, err
	}
	if controllerutil.ContainsFinalizer(job, AccessFinalizer) {
		controllerutil.RemoveFinalizer(job, AccessFinalizer)
		// Update replaces the object with the stored one, which does not have
		// the refused entries yet.
		status := job.Status.DeepCopy()
		if err := r.Update(ctx, job); err != nil {
			return ctrl.Result{}, err
		}
		job.Status = *status
	}
	now := metav1.Now()
	job.Status.Phase = kubeadpv1alpha1.JobPhaseFailed
	job.Status.CompletionTime = &now
	job.Status.ObservedGeneration = job.Generation
	setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
		Type:               kubeadpv1alpha1.ConditionTypeSucceeded,
		Status:             metav1.ConditionFalse,
		Reason:             "AccessRefused",
		Message:            reason,
		ObservedGeneration: job.Generation,
	})
	setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
		Type:               kubeadpv1alpha1.AccessGranted,
		Status:             metav1.ConditionFalse,
		Reason:             "AccessRefused",
		Message:            reason,
		ObservedGeneration: job.Generation,
	})
	if err := r.Status().Update(ctx, job); err != nil {
		if apierrors.IsConflict(err) {
			return ctrl.Result{Requeue: true}, nil
		}
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// cleanupFinishedJobAccess revokes access bindings and owned roles once a Job
// reaches a terminal phase (Completed or Failed).
func (r *JobReconciler) cleanupFinishedJobAccess(ctx context.Context, job *kubeadpv1alpha1.Job) error {
	// The token of a finished run is removed before the bindings are revoked.
	clearRunAccessToken(ctx, r.Client, jobAccessTokenRun(job))
	hasFinalizer := controllerutil.ContainsFinalizer(job, AccessFinalizer)
	if !hasFinalizer && !accessEnabled(job.Spec.Access) && (job.Status.Access == nil || len(job.Status.Access.Bindings) == 0) {
		return nil
	}
	if err := reconcileAccessCleanup(ctx, r.Client, job, job.Spec.Access); err != nil {
		return err
	}
	if hasFinalizer {
		controllerutil.RemoveFinalizer(job, AccessFinalizer)
		if err := r.Update(ctx, job); err != nil {
			return err
		}
	}
	// A refused entry stays: it tells which role was refused and why.
	if job.Status.Access != nil && slices.ContainsFunc(job.Status.Access.Bindings, accessBindingNotRefused) {
		refused := firstRefusedAccessReason(job.Status.Access) != ""
		job.Status.Access.Bindings = slices.DeleteFunc(job.Status.Access.Bindings, accessBindingNotRefused)
		jobAccessTokenRun(job).setRevoked("The run ended; its token was removed")
		if !refused {
			setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
				Type:               kubeadpv1alpha1.AccessGranted,
				Status:             metav1.ConditionFalse,
				Reason:             "AccessRevoked",
				Message:            "Job finished; access bindings revoked",
				ObservedGeneration: job.Generation,
			})
		}
		if err := r.Status().Update(ctx, job); err != nil && !apierrors.IsConflict(err) {
			return err
		}
	}
	return nil
}

func accessBindingNotRefused(b kubeadpv1alpha1.AccessBinding) bool {
	return b.State != kubeadpv1alpha1.AccessBindingRefused
}

// accessAllGranted reports whether all requested access bindings are granted.
func accessAllGranted(status *kubeadpv1alpha1.AccessStatus) bool {
	if status == nil || len(status.Bindings) == 0 {
		return false
	}
	for _, b := range status.Bindings {
		if b.State != kubeadpv1alpha1.AccessBindingGranted {
			return false
		}
	}
	return true
}

// handleJobDeletion releases the worker job and removes the finalizer.
func (r *JobReconciler) handleJobDeletion(ctx context.Context, job *kubeadpv1alpha1.Job) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	// Clean up access bindings (same-namespace ones use owner references; the
	// cross-namespace and cluster-wide ones are removed here). Only query RBAC
	// lists when the Job holds the access finalizer or declared/had access.
	clearRunAccessToken(ctx, r.Client, jobAccessTokenRun(job))
	hasAccessFinalizer := controllerutil.ContainsFinalizer(job, AccessFinalizer)
	if hasAccessFinalizer || accessEnabled(job.Spec.Access) || hasExistingAccessStatus(job.Status.Access) {
		if err := reconcileAccessCleanup(ctx, r.Client, job, job.Spec.Access); err != nil {
			return ctrl.Result{}, err
		}
	}
	removedAccessFinalizer := hasAccessFinalizer
	controllerutil.RemoveFinalizer(job, AccessFinalizer)

	if !controllerutil.ContainsFinalizer(job, kubeadpv1alpha1.WorkerJobFinalizer) {
		if removedAccessFinalizer {
			if err := r.Update(ctx, job); err != nil {
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{}, nil
	}

	if id := job.Status.JobID; id != "" && job.Annotations[kubeadpv1alpha1.AnnotationRetainWorkerJob] != "true" {
		// A worker job can be referenced by more than one Job object (for
		// example a submitted Job and an adopted duplicate that predated the
		// idempotency-key fix). Deleting one of those Jobs must not kill or
		// clean a worker job another Job still refers to, or the survivor loses
		// its worktree. Skip the kill and clean while that is the case; the
		// finalizer and tombstone are still released so this Job goes away.
		shared, err := r.anotherJobReferencesWorkerJob(ctx, job, id)
		if err != nil {
			// Cleaning is not reversible: retry instead of guessing.
			return ctrl.Result{}, fmt.Errorf("looking for other Jobs of worker job %s: %w", id, err)
		}
		if shared {
			logger.Info("worker job not cleaned: another Job still refers to it", "jobId", id)
			if r.Recorder != nil {
				r.Recorder.Eventf(job, nil, corev1.EventTypeNormal, "WorkerJobRetained", "Delete", "worker job %s kept: another Job still refers to it", id)
			}
		} else {
			client, err := r.workerClientForJob(ctx, job)
			if err != nil {
				// The Agent is gone or has no URL: there is nothing left to clean.
				logger.Info("worker job not cleaned: worker unavailable", "jobId", id, "error", err.Error())
			} else {
				if job.Status.Worker != nil && job.Status.Worker.Status == "running" {
					if err := client.Kill(ctx, id); err != nil && !isWorkerNotFound(err) {
						logger.Info("killing worker job failed", "jobId", id, "error", err.Error())
					}
				}
				if err := client.Clean(ctx, id, true, false); err != nil && !isWorkerNotFound(err) {
					// Do not block the deletion on a worker that is down; report it.
					logger.Info("cleaning worker job failed", "jobId", id, "error", err.Error())
					if r.Recorder != nil {
						r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "WorkerJobNotCleaned", "Delete", "worker job %s was not cleaned: %v", id, err)
					}
				}
			}
		}
	}

	controllerutil.RemoveFinalizer(job, kubeadpv1alpha1.WorkerJobFinalizer)
	// An adopted Job the user deletes must not be re-adopted while the worker
	// job still exists. Record the tombstone before the finalizer is released.
	r.recordAdoptionTombstone(ctx, job)
	if err := r.Update(ctx, job); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// anotherJobReferencesWorkerJob reports whether a different Job in the same
// namespace refers to the same worker job on the same Agent as job. It is the
// guard that keeps handleJobDeletion from killing or cleaning a worker job
// that a surviving Job (a duplicate that predated the idempotency-key fix)
// still binds. A reference is spec.attach.jobId or status.jobId equal to id,
// on the same Agent name. Jobs that are being deleted do not count, so the last
// of several duplicates deleted together still cleans the worker job.
func (r *JobReconciler) anotherJobReferencesWorkerJob(ctx context.Context, job *kubeadpv1alpha1.Job, id string) (bool, error) {
	agentName := jobAgentName(job)
	if agentName == "" {
		// No agentRef: an attached Job or a Job on a templateRef cannot be
		// matched to a peer by agent, so do not block the cleanup.
		return false, nil
	}
	var list kubeadpv1alpha1.JobList
	if err := r.List(ctx, &list, client.InNamespace(job.Namespace)); err != nil {
		return false, err
	}
	for i := range list.Items {
		other := &list.Items[i]
		if other.UID == job.UID || other.Name == job.Name || !other.DeletionTimestamp.IsZero() {
			continue
		}
		if jobAgentName(other) != agentName {
			continue
		}
		var ref string
		if other.Spec.Attach != nil {
			ref = other.Spec.Attach.JobID
		}
		if ref == "" {
			ref = other.Status.JobID
		}
		if ref == id {
			return true, nil
		}
	}
	return false, nil
}

// recordAdoptionTombstone records a deleted adopted Job's worker job id so the
// adoption reconciler does not re-adopt it while the worker job still exists.
// It is called only for Jobs created by the adoption reconciler (label
// kubeadp.io/adopted) and never on its own blocks the deletion.
func (r *JobReconciler) recordAdoptionTombstone(ctx context.Context, job *kubeadpv1alpha1.Job) {
	if job.Labels[AdoptionLabelApp] != "true" {
		return
	}
	id := job.Status.JobID
	if id == "" && job.Spec.Attach != nil {
		id = job.Spec.Attach.JobID
	}
	if id == "" {
		return
	}
	if job.Spec.AgentRef == nil {
		return
	}
	agentName := job.Spec.AgentRef.Name
	name := adoptionTombstoneName(agentName)

	cm := &corev1.ConfigMap{}
	key := client.ObjectKey{Name: name, Namespace: job.Namespace}
	if err := r.Get(ctx, key, cm); err != nil {
		if !apierrors.IsNotFound(err) {
			return
		}
		cm = &corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{
				Name:      name,
				Namespace: job.Namespace,
				Labels:    map[string]string{AgentLabelKey: agentName},
			},
			Data: map[string]string{},
		}
		// Set the agent as owner so a deleted Agent cleans up its tombstones.
		agent := &kubeadpv1alpha1.Agent{}
		if err := r.Get(ctx, client.ObjectKey{Name: agentName, Namespace: job.Namespace}, agent); err == nil {
			if err := controllerutil.SetControllerReference(agent, cm, r.Scheme); err == nil {
				_ = err
			}
		}
		if err := r.Create(ctx, cm); err != nil {
			if !apierrors.IsAlreadyExists(err) {
				return
			}
			// Another reconcile created the ConfigMap concurrently; re-fetch so we
			// preserve its existing entries and ResourceVersion before updating.
			cm = &corev1.ConfigMap{}
			if err := r.Get(ctx, key, cm); err != nil {
				return
			}
		}
	}
	if cm.Data == nil {
		cm.Data = map[string]string{}
	}
	if _, ok := cm.Data[id]; ok {
		return
	}

	// Bounded set: drop the oldest entries (deterministic order by key) when at
	// the limit.
	if len(cm.Data) >= AdoptionMaxTombstones {
		keys := make([]string, 0, len(cm.Data))
		for k := range cm.Data {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		drop := len(cm.Data) - AdoptionMaxTombstones + 1
		for i := 0; i < drop && i < len(keys); i++ {
			delete(cm.Data, keys[i])
		}
	}
	cm.Data[id] = job.CreationTimestamp.UTC().Format(time.RFC3339)

	if err := r.Update(ctx, cm); err != nil {
		// Best effort: a lost tombstone only risks a future re-adoption.
		log.FromContext(ctx).Info("recording adoption tombstone failed", "agent", agentName, "jobId", id, "error", err.Error())
	}
}

// killWorkerJob stops the worker job bound to the Job, best effort: a stopped or timed-out Job must not
// leave its worker job running. A worker that is down or no longer knows the job is not an error.
func (r *JobReconciler) killWorkerJob(ctx context.Context, job *kubeadpv1alpha1.Job) {
	id := job.Status.JobID
	if id == "" {
		return
	}
	logger := log.FromContext(ctx)
	client, err := r.workerClientForJob(ctx, job)
	if err != nil {
		logger.Info("worker job not killed: worker unavailable", "jobId", id, "error", err.Error())
		return
	}
	if err := client.Kill(ctx, id); err != nil {
		if !isWorkerNotFound(err) {
			logger.Info("killing worker job failed", "jobId", id, "error", err.Error())
		}
		return
	}
	// The Job is finished from here on and is no longer synced: record the kill in the mirror.
	// A Job that timed out before the worker job was ever mirrored (status.worker still nil)
	// must still end up with status.worker.status = "killed", so create the mirror with the
	// minimum valid fields (every WorkerJobStatus field is optional in the CRD).
	if job.Status.Worker == nil {
		job.Status.Worker = &kubeadpv1alpha1.WorkerJobStatus{}
	}
	job.Status.Worker.Status = "killed"
}

func isWorkerNotFound(err error) bool {
	var apiErr *kubeadp.APIError
	return errors.As(err, &apiErr) && apiErr.Status == 404
}

// reconcileAttachedJob drives a Job bound to an existing worker job (spec.attach).
func (r *JobReconciler) reconcileAttachedJob(ctx context.Context, job *kubeadpv1alpha1.Job) (ctrl.Result, error) {
	agentName := jobAgentName(job)

	if job.Status.Phase == "" {
		// Metadata first: an Update returns the stored object and would discard
		// status set in memory.
		if agentName != "" {
			if job.Labels == nil {
				job.Labels = map[string]string{}
			}
			if job.Labels[AgentLabelKey] != agentName {
				job.Labels[AgentLabelKey] = agentName
				if err := r.Update(ctx, job); err != nil {
					return ctrl.Result{}, err
				}
			}
		}
		if err := r.ensureAttachedFinalizer(ctx, job); err != nil {
			return ctrl.Result{}, err
		}
		now := metav1.Now()
		job.Status.ObservedGeneration = job.Generation
		job.Status.Phase = kubeadpv1alpha1.JobPhaseRunning
		job.Status.StartTime = &now
		job.Status.JobID = job.Spec.Attach.JobID
		if job.Spec.AgentRef != nil {
			job.Status.AgentRef = &kubeadpv1alpha1.AgentReference{Name: job.Spec.AgentRef.Name}
		}
		job.Status.Worker = &kubeadpv1alpha1.WorkerJobStatus{Status: "running"}
		if err := r.Status().Update(ctx, job); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}

	if err := r.ensureWorkerFinalizer(ctx, job); err != nil {
		return ctrl.Result{}, err
	}

	if changed, err := r.reconcileJobActions(ctx, job); err != nil {
		return ctrl.Result{}, err
	} else if changed && job.Status.Phase == kubeadpv1alpha1.JobPhaseRunning {
		return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
	}

	if d := actionRequeueDelay(job); d > 0 && isJobFinished(job.Status.Phase) {
		return ctrl.Result{RequeueAfter: d}, nil
	}
	if reopened, err := r.reopenFinishedJob(ctx, job); err != nil {
		return ctrl.Result{}, err
	} else if reopened {
		return ctrl.Result{RequeueAfter: JobFastPollInterval}, nil
	}
	if isJobFinished(job.Status.Phase) {
		return r.handleJobCleanup(ctx, job)
	}

	if job.Status.Phase == kubeadpv1alpha1.JobPhaseRunning {
		if isJobTimedOut(job) {
			return r.handleTimeout(ctx, job)
		}
		if isJobStoppedByUser(job) {
			return r.handleStop(ctx, job)
		}
	}

	return r.syncWorkerJob(ctx, job)
}

// ensureAttachedFinalizer adds the finalizer for an attached Job before its
// status is written (the worker job id is known from spec.attach).
func (r *JobReconciler) ensureAttachedFinalizer(ctx context.Context, job *kubeadpv1alpha1.Job) error {
	if controllerutil.ContainsFinalizer(job, kubeadpv1alpha1.WorkerJobFinalizer) {
		return nil
	}
	controllerutil.AddFinalizer(job, kubeadpv1alpha1.WorkerJobFinalizer)
	return r.Update(ctx, job)
}
