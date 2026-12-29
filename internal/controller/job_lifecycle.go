// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"errors"
	"slices"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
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
// finalizer from the moment before it asks the worker to start, and deleting the Job
// kills (when running) and cleans the worker job, unless the annotation
// kubeadp.io/retain-worker-job is "true".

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

// holdForWorkerJob adds the worker-job finalizer before the worker is asked to
// start the job. A Job deleted while the start is under way is then kept until
// its worker job is found and stopped. It reports false when the Job was changed
// or deleted meanwhile; nothing may be started then. The unsaved status of the
// Job is left as it is.
func (r *JobReconciler) holdForWorkerJob(ctx context.Context, job *kubeadpv1alpha1.Job) (bool, error) {
	if !job.DeletionTimestamp.IsZero() {
		return false, nil
	}
	if controllerutil.ContainsFinalizer(job, kubeadpv1alpha1.WorkerJobFinalizer) {
		return true, nil
	}
	held := job.DeepCopy()
	controllerutil.AddFinalizer(held, kubeadpv1alpha1.WorkerJobFinalizer)
	if err := r.Patch(ctx, held, client.MergeFromWithOptions(job, client.MergeFromWithOptimisticLock{})); err != nil {
		if apierrors.IsNotFound(err) || apierrors.IsConflict(err) {
			return false, nil
		}
		return false, err
	}
	job.Finalizers = held.Finalizers
	job.ResourceVersion = held.ResourceVersion
	return true, nil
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

// reconcileStartedJobAccess applies a change of spec.access, and of the roles it
// names, to a Job that already runs: a right that is taken away must not last
// until the Job ends. A role that is refused now does not end the Job.
func (r *JobReconciler) reconcileStartedJobAccess(ctx context.Context, job *kubeadpv1alpha1.Job) error {
	if job.Status.JobID == "" {
		return nil
	}
	before := job.Status.DeepCopy()
	if err := r.reconcileJobAccess(ctx, job); err != nil {
		return err
	}
	if equality.Semantic.DeepEqual(before, &job.Status) {
		return nil
	}
	return r.Status().Update(ctx, job)
}

// failJobForRefusedAccess cleans up any partially created bindings and marks
// the Job Failed with reason AccessRefused instead of waiting indefinitely.
func (r *JobReconciler) failJobForRefusedAccess(ctx context.Context, job *kubeadpv1alpha1.Job, reason string) (ctrl.Result, error) {
	clearRunAccessToken(ctx, r.Client, jobAccessTokenRun(job))
	clearRunCreds(ctx, r.Client, jobRunCredsRun(job))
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
	clearRunCreds(ctx, r.Client, jobRunCredsRun(job))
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
	clearRunCreds(ctx, r.Client, jobRunCredsRun(job))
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

	if job.Annotations[kubeadpv1alpha1.AnnotationRetainWorkerJob] != "true" && job.Labels[legacyAdoptedLabel] != "true" {
		client, err := r.workerClientForJob(ctx, job)
		if err != nil {
			// The Agent is gone or has no URL: there is nothing left to clean.
			logger.Info("worker job not cleaned: worker unavailable", "jobId", job.Status.JobID, "error", err.Error())
		} else if id, running := r.boundWorkerJob(ctx, client, job); id != "" {
			if running {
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

	controllerutil.RemoveFinalizer(job, kubeadpv1alpha1.WorkerJobFinalizer)
	if err := r.Update(ctx, job); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// boundWorkerJob returns the id of the worker job of a Job and whether it still
// runs. A Job that is deleted or stopped right after its start may not have
// status.jobId yet; its worker job is then found by the Job UID, which the
// worker stores as the idempotency key. Without this the worker job would keep
// running and hold a slot of the Agent.
func (r *JobReconciler) boundWorkerJob(ctx context.Context, worker *kubeadp.Client, job *kubeadpv1alpha1.Job) (string, bool) {
	if id := job.Status.JobID; id != "" {
		return id, job.Status.Worker != nil && job.Status.Worker.Status == "running"
	}
	listCtx, cancel := context.WithTimeout(ctx, directSubmitTimeout)
	defer cancel()
	started, err := worker.List(listCtx, kubeadp.ListFilter{})
	if err != nil {
		log.FromContext(ctx).Info("worker jobs not listed: a worker job of this Job may keep running", "error", err.Error())
		return "", false
	}
	for i := range started {
		if started[i].IdempotencyKey == string(job.UID) && job.UID != "" {
			return started[i].JobID, !isTerminalJobStatus(started[i].Status)
		}
	}
	return "", false
}

// killWorkerJob stops the worker job bound to the Job, best effort: a stopped or timed-out Job must not
// leave its worker job running. A worker that is down or no longer knows the job is not an error.
func (r *JobReconciler) killWorkerJob(ctx context.Context, job *kubeadpv1alpha1.Job) {
	logger := log.FromContext(ctx)
	client, err := r.workerClientForJob(ctx, job)
	if err != nil {
		logger.Info("worker job not killed: worker unavailable", "jobId", job.Status.JobID, "error", err.Error())
		return
	}
	id, _ := r.boundWorkerJob(ctx, client, job)
	if id == "" {
		return
	}
	job.Status.JobID = id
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
