// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

const (
	// pendingJobCleanupsAnnotation stores a bounded JSON array of worker job IDs
	// that belonged to deleted Job objects and could not be cleaned while the
	// Agent was unreachable. It survives operator restarts without introducing a
	// new object kind.
	pendingJobCleanupsAnnotation = "kubeadp.io/pending-job-cleanups"

	// maxPendingJobCleanups bounds the number of deferred job IDs kept on an Agent.
	// When exceeded, the oldest entry is dropped with a warning.
	maxPendingJobCleanups = 200

	// maxPendingJobCleanupsPerSync bounds the number of deferred job IDs acted on
	// during a single worker sync; the rest continue on the next sync.
	maxPendingJobCleanupsPerSync = 10
)

// sharedWorktreeLogged tracks deferred job IDs whose shared-worktree skip has
// already been logged, so the message is emitted once rather than on every sync.
var sharedWorktreeLogged sync.Map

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
			if id := job.Status.JobID; id != "" && job.Spec.AgentRef != nil && !apierrors.IsNotFound(err) {
				r.postponeWorkerJobCleanup(ctx, job, id, err)
			} else {
				// The Agent is gone or no worker job id was bound: there is nothing left to clean.
				logger.Info("worker job not cleaned: worker unavailable", "jobId", job.Status.JobID, "error", err.Error())
			}
		} else if id, running := r.boundWorkerJob(ctx, client, job); id != "" {
			if running {
				if err := client.Kill(ctx, id); err != nil && !isWorkerNotFound(err) {
					logger.Info("killing worker job failed", "jobId", id, "error", err.Error())
				}
			}
			if err := client.Clean(ctx, id, true, false); err != nil && !isWorkerNotFound(err) {
				// Do not block the deletion on a worker that is down; remember it on the Agent.
				r.postponeWorkerJobCleanup(ctx, job, id, err)
			}
		}
	}

	controllerutil.RemoveFinalizer(job, kubeadpv1alpha1.WorkerJobFinalizer)
	if err := r.Update(ctx, job); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// postponeWorkerJobCleanup records a deleted Job's worker job ID on its Agent
// so the cleanup is retried once the worker is reachable again. Deletion of the
// Job is never blocked. Emits one log line and one Warning event.
func (r *JobReconciler) postponeWorkerJobCleanup(ctx context.Context, job *kubeadpv1alpha1.Job, jobID string, cause error) {
	logger := log.FromContext(ctx)
	agentKey := types.NamespacedName{Namespace: job.Namespace, Name: job.Spec.AgentRef.Name}
	if err := enqueuePendingJobCleanup(ctx, r.Client, agentKey, jobID); err != nil {
		logger.Info("worker job cleanup postponed failed to persist on agent", "jobId", jobID, "agent", agentKey.Name, "error", err.Error(), "cause", cause.Error())
	} else {
		logger.Info("worker job cleanup postponed until agent is reachable", "jobId", jobID, "agent", agentKey.Name, "error", cause.Error())
	}
	if r.Recorder != nil {
		r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "WorkerJobNotCleaned", "Delete", "worker job %s was not cleaned and is queued for cleanup when agent %s is reachable: %v", jobID, agentKey.Name, cause)
	}
}

func parsePendingJobCleanups(annotations map[string]string) []string {
	raw := annotations[pendingJobCleanupsAnnotation]
	if raw == "" {
		return nil
	}
	var ids []string
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		return nil
	}
	return ids
}

func enqueuePendingJobCleanup(ctx context.Context, c client.Client, agentKey types.NamespacedName, jobID string) error {
	if jobID == "" {
		return nil
	}
	for attempt := 0; attempt < 3; attempt++ {
		agent := &kubeadpv1alpha1.Agent{}
		if err := c.Get(ctx, agentKey, agent); err != nil {
			if apierrors.IsNotFound(err) {
				return nil
			}
			return err
		}
		ids := parsePendingJobCleanups(agent.Annotations)
		if slices.Contains(ids, jobID) {
			return nil
		}
		ids = append(ids, jobID)
		if len(ids) > maxPendingJobCleanups {
			dropped := ids[:len(ids)-maxPendingJobCleanups]
			ids = ids[len(ids)-maxPendingJobCleanups:]
			for _, d := range dropped {
				log.FromContext(ctx).Info("dropping oldest pending job cleanup because queue limit was reached",
					"agent", agentKey.Name, "droppedJobId", d, "limit", maxPendingJobCleanups)
			}
		}
		raw, err := json.Marshal(ids)
		if err != nil {
			return err
		}
		patched := agent.DeepCopy()
		if patched.Annotations == nil {
			patched.Annotations = map[string]string{}
		}
		patched.Annotations[pendingJobCleanupsAnnotation] = string(raw)
		if err := c.Patch(ctx, patched, client.MergeFromWithOptions(agent, client.MergeFromWithOptimisticLock{})); err != nil {
			if apierrors.IsConflict(err) {
				continue
			}
			return err
		}
		return nil
	}
	return errors.New("conflict updating pending job cleanups annotation on agent")
}

// drainPendingJobCleanups cleans worker job IDs that were postponed when their
// Jobs were deleted while the Agent was unreachable. "Not found" counts as
// cleaned. A job ID still bound to a live Job CR, or whose worktree is in use
// by another worker job, is never cleaned.
func drainPendingJobCleanups(ctx context.Context, c client.Client, recorder events.EventRecorder, agent *kubeadpv1alpha1.Agent, wclient *kubeadp.Client) {
	pending := parsePendingJobCleanups(agent.Annotations)
	if len(pending) == 0 {
		return
	}
	logger := log.FromContext(ctx)

	// Never clean a job ID that is still bound to a non-deleting Job CR.
	var jobList kubeadpv1alpha1.JobList
	if err := c.List(ctx, &jobList, client.InNamespace(agent.Namespace)); err != nil {
		logger.Info("deferred worker job cleanup skipped: failed to list jobs", "agent", agent.Name, "error", err.Error())
		return
	}
	boundIDs := make(map[string]bool)
	for i := range jobList.Items {
		j := &jobList.Items[i]
		if !j.DeletionTimestamp.IsZero() || j.Spec.AgentRef == nil || j.Spec.AgentRef.Name != agent.Name {
			continue
		}
		if j.Status.JobID != "" {
			boundIDs[j.Status.JobID] = true
		}
	}

	// List worker jobs once to verify status and ensure no other job shares the worktree.
	listCtx, cancelList := context.WithTimeout(ctx, workerCallTimeout)
	workerJobs, err := wclient.List(listCtx, kubeadp.ListFilter{})
	cancelList()
	if err != nil {
		logger.Info("deferred worker job cleanup skipped: failed to list worker jobs", "agent", agent.Name, "error", err.Error())
		return
	}
	workerByID := make(map[string]kubeadp.Job, len(workerJobs))
	worktreeUsers := make(map[string]map[string]bool)
	for _, wj := range workerJobs {
		workerByID[wj.JobID] = wj
		if wj.Worktree != "" {
			if worktreeUsers[wj.Worktree] == nil {
				worktreeUsers[wj.Worktree] = make(map[string]bool)
			}
			worktreeUsers[wj.Worktree][wj.JobID] = true
		}
	}

	remaining := make([]string, 0, len(pending))
	changed := false
	attempted := 0
	connFailed := false
	for i, id := range pending {
		sharedKey := agent.Namespace + "/" + agent.Name + "/" + id
		if connFailed || attempted >= maxPendingJobCleanupsPerSync {
			remaining = append(remaining, pending[i:]...)
			break
		}
		if boundIDs[id] {
			sharedWorktreeLogged.Delete(sharedKey)
			logger.Info("deferred worker job cleanup skipped: job id is still bound to a Job object", "agent", agent.Name, "jobId", id)
			changed = true
			continue
		}
		wj, exists := workerByID[id]
		if !exists {
			sharedWorktreeLogged.Delete(sharedKey)
			changed = true
			logger.Info("postponed worker job cleanup completed", "agent", agent.Name, "jobId", id, "result", "not_found")
			if recorder != nil {
				recorder.Eventf(agent, nil, corev1.EventTypeNormal, "WorkerJobCleaned", "WorkerSync", "postponed cleanup completed for worker job %s (already absent)", id)
			}
			continue
		}
		if wj.Worktree != "" && len(worktreeUsers[wj.Worktree]) > 1 {
			if _, seen := sharedWorktreeLogged.LoadOrStore(sharedKey, struct{}{}); !seen {
				logger.Info("deferred worker job cleanup skipped: worktree is in use by another worker job", "agent", agent.Name, "jobId", id, "worktree", wj.Worktree)
			}
			remaining = append(remaining, id)
			continue
		}
		sharedWorktreeLogged.Delete(sharedKey)
		attempted++
		if !isTerminalJobStatus(wj.Status) {
			killCtx, cancelKill := context.WithTimeout(ctx, workerCallTimeout)
			killErr := wclient.Kill(killCtx, id)
			cancelKill()
			if killErr != nil && !isWorkerNotFound(killErr) {
				logger.Info("deferred worker job kill failed; will retry", "agent", agent.Name, "jobId", id, "error", killErr.Error())
				remaining = append(remaining, id)
				if !isWorkerAPIError(killErr) {
					connFailed = true
				}
				continue
			}
		}
		cleanCtx, cancelClean := context.WithTimeout(ctx, workerCallTimeout)
		cleanErr := wclient.Clean(cleanCtx, id, true, false)
		cancelClean()
		if cleanErr != nil && !isWorkerNotFound(cleanErr) {
			logger.Info("deferred worker job clean failed; will retry", "agent", agent.Name, "jobId", id, "error", cleanErr.Error())
			remaining = append(remaining, id)
			if !isWorkerAPIError(cleanErr) {
				connFailed = true
			}
			continue
		}
		changed = true
		logger.Info("postponed worker job cleanup completed", "agent", agent.Name, "jobId", id, "result", "cleaned")
		if recorder != nil {
			recorder.Eventf(agent, nil, corev1.EventTypeNormal, "WorkerJobCleaned", "WorkerSync", "postponed cleanup completed for worker job %s", id)
		}
	}

	if !changed {
		return
	}
	patched := agent.DeepCopy()
	if len(remaining) == 0 {
		delete(patched.Annotations, pendingJobCleanupsAnnotation)
	} else {
		raw, err := json.Marshal(remaining)
		if err != nil {
			return
		}
		if patched.Annotations == nil {
			patched.Annotations = map[string]string{}
		}
		patched.Annotations[pendingJobCleanupsAnnotation] = string(raw)
	}
	if err := c.Patch(ctx, patched, client.MergeFromWithOptions(agent, client.MergeFromWithOptimisticLock{})); err != nil {
		logger.Info("failed to update pending job cleanups on agent", "agent", agent.Name, "error", err.Error())
		return
	}
	agent.Annotations = patched.Annotations
	agent.ResourceVersion = patched.ResourceVersion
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

func isWorkerAPIError(err error) bool {
	var apiErr *kubeadp.APIError
	return errors.As(err, &apiErr)
}
