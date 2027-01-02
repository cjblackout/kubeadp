// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/logging"
)

// takeKillBeforeStart reports whether a kill is requested for a Job that has no
// worker job yet, and records the request as done: there is no worker to ask, so
// the caller ends the Job the way a stop does.
func takeKillBeforeStart(job *kubeadpv1alpha1.Job) bool {
	for _, req := range job.Spec.ActionRequests {
		done := slices.ContainsFunc(job.Status.Actions, func(a kubeadpv1alpha1.JobAction) bool { return a.ID == req.ID })
		if req.Type == "kill" && req.ID != "" && !done {
			job.Status.Actions = append(job.Status.Actions, kubeadpv1alpha1.JobAction{
				ID: req.ID, Type: req.Type, By: req.By, Time: metav1.Now(), Result: "killed",
			})
			return true
		}
	}
	return false
}

// reconcileJobActions executes any pending declarative actionRequests (and the
// kubeadp.io/retry=<nonce> shortcut annotation) that have not yet been
// recorded in job.Status.Actions. Each action ID is executed at most once.
func (r *JobReconciler) reconcileJobActions(ctx context.Context, job *kubeadpv1alpha1.Job) (bool, error) {
	logger := log.FromContext(ctx)

	if job.Status.JobID == "" {
		return false, nil
	}

	executed := make(map[string]struct{}, len(job.Status.Actions))
	for _, a := range job.Status.Actions {
		if a.ID != "" {
			executed[a.ID] = struct{}{}
		}
	}

	var pending []kubeadpv1alpha1.JobActionRequest
	if nonce := strings.TrimSpace(job.Annotations[kubeadpv1alpha1.AnnotationRetryNonce]); nonce != "" {
		id := "annotation-retry-" + nonce
		if _, ok := executed[id]; !ok {
			// An invalid kubeadp.io/retry-compact value must not start the
			// retry: the annotation stays unprocessed (no worker call, no
			// status.actions entry) until it is corrected, and every reconcile
			// re-emits the warning (identical events aggregate in the k8s API).
			skip := false
			req := kubeadpv1alpha1.JobActionRequest{
				ID:     id,
				Type:   "retry",
				Prompt: job.Annotations[kubeadpv1alpha1.AnnotationRetryPrompt],
				By:     "annotation",
			}
			if raw := strings.TrimSpace(job.Annotations[kubeadpv1alpha1.AnnotationRetryCompact]); raw != "" {
				switch raw {
				case "true":
					v := true
					req.Compact = &v
				case "false":
					v := false
					req.Compact = &v
				default:
					if r.Recorder != nil {
						r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "InvalidRetryCompact", "InvalidRetryCompact",
							"annotation %s has invalid value %q (want \"true\" or \"false\"); the retry will not start until the annotation is corrected", kubeadpv1alpha1.AnnotationRetryCompact, raw)
					}
					skip = true
				}
			}
			if !skip {
				pending = append(pending, req)
			}
		}
	}
	for _, req := range job.Spec.ActionRequests {
		if req.ID == "" {
			continue
		}
		if _, ok := executed[req.ID]; ok {
			continue
		}
		pending = append(pending, req)
	}

	if len(pending) == 0 {
		if setActionQueued(job, nil, 0) {
			if err := r.Status().Update(ctx, job); err != nil {
				return false, err
			}
			return true, nil
		}
		return false, nil
	}

	// Refuse every pending action when the referenced Agent no longer exists. There
	// is no worker to act on, and the Job should surface a clear reason rather than
	// retry forever.
	agentName := jobAgentName(job)
	if agentName != "" {
		var probe kubeadpv1alpha1.Agent
		if err := r.Get(ctx, types.NamespacedName{Name: agentName, Namespace: job.Namespace}, &probe); err != nil && apierrors.IsNotFound(err) {
			for _, req := range pending {
				job.Status.Actions = append(job.Status.Actions, kubeadpv1alpha1.JobAction{
					ID:    req.ID,
					Type:  req.Type,
					By:    req.By,
					Time:  metav1.Now(),
					Error: "the referenced Agent no longer exists",
				})
			}
			setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
				Type:               kubeadpv1alpha1.ConditionTypeReady,
				Status:             metav1.ConditionFalse,
				Reason:             kubeadpv1alpha1.ReasonAgentNotFound,
				Message:            "the referenced Agent no longer exists; the action was not executed",
				ObservedGeneration: job.Generation,
			})
			if err := r.Status().Update(ctx, job); err != nil {
				return false, err
			}
			return true, nil
		}
	}

	// Fork and review each create only a Job object (its own reconcile starts
	// the worker job with the object UID as idempotency key), so they do not
	// need the worker; every other action talks to the worker job directly.
	// Build the client lazily, when the first such action is executed, so a
	// fork/review-only set works even if the Agent has no worker URL (e.g. the
	// agent object in a unit test lacks a status URL).
	jobID := job.Status.JobID
	changed := false
	needsWorker := false
	for _, req := range pending {
		if req.Type != "fork" && req.Type != "review" {
			needsWorker = true
			break
		}
	}
	var wc *kubeadp.Client
	var err error
	if needsWorker {
		// A failed client build returns the error to the caller: the
		// reconcile logs the failure once at its handling point.
		wc, err = r.workerClientForJob(ctx, job)
		if err != nil {
			return false, err
		}
	}

	// record stores the outcome of an action in status.actions (each action ID runs at most once).
	record := func(req kubeadpv1alpha1.JobActionRequest, resultMsg string, actionErr error) kubeadpv1alpha1.JobAction {
		rec := kubeadpv1alpha1.JobAction{
			ID:   req.ID,
			Type: req.Type,
			By:   req.By,
			Time: metav1.Now(),
		}
		if actionErr != nil {
			rec.Error = actionErr.Error()
			rec.Result = ""
		} else {
			rec.Result = resultMsg
		}
		job.Status.Actions = append(job.Status.Actions, rec)
		if job.Status.Worker == nil {
			job.Status.Worker = &kubeadpv1alpha1.WorkerJobStatus{}
		}
		job.Status.Worker.LastAction = &rec
		executed[req.ID] = struct{}{}
		changed = true
		return rec
	}

	// A retry of a finished Job starts execution, so it needs a slot like a new Job (see
	// job_scheduling.go): it waits, in the order it was requested, until the Agent admits it. Other
	// actions act on the current state and are never held back.
	var waiting []kubeadpv1alpha1.JobActionRequest
	var blocked *admission
	cancelWaiting := func(why string) {
		for _, w := range waiting {
			record(w, "", errors.New(why))
		}
		waiting, blocked = nil, nil
	}
	// A retry that waited when the user stopped the Job is cancelled. A retry that comes after the
	// stop was carried out continues the Job: the annotation has done its work and goes away,
	// otherwise it would stop the new run at once.
	stopMarked := isJobStoppedByUser(job)
	cancelRetries := stopMarked && !stopCarriedOut(job)
	if stopMarked && !cancelRetries && slices.ContainsFunc(pending, func(req kubeadpv1alpha1.JobActionRequest) bool { return consumesSlot(job, req) }) {
		if err := r.dropStopAnnotation(ctx, job); err != nil {
			return false, err
		}
	}
	for _, req := range pending {
		slot := consumesSlot(job, req)
		// A message to an interrupted job resumes it: the message becomes the
		// newest user message of the new turn, so the request goes through the
		// retry path (per-run credentials, compaction forced off) and is
		// recorded as a message action.
		asRetry := req.Type == "retry" ||
			(req.Type == "message" && job.Status.Worker != nil && job.Status.Worker.Status == workerStatusInterrupted)
		if slot {
			if cancelRetries {
				record(req, "", errors.New("cancelled: the Job is stopped"))
				continue
			}
			// The agent restarted and the worker may have resumed the job on its
			// own, which only the restart end states say (self-terminated, or a
			// job given up as lost). When the worker runs the job again, the retry
			// that waits for it is answered as done by the resumed run, no second
			// turn starts, and the Job counts against the capacity once (its own
			// worker job runs). A retry with a prompt delivers the prompt to the
			// running job as a message; while that fails, the request stays queued.
			if req.Type == "retry" && wc != nil && job.Status.Worker != nil &&
				(job.Status.Worker.Status == "self-terminated" || job.Status.Worker.Status == "lost") &&
				workerJobRuns(ctx, wc, jobID, nil) {
				if req.Prompt != "" {
					if _, err := wc.Message(ctx, jobID, req.Prompt); err != nil {
						blocked = &admission{reason: kubeadpv1alpha1.ReasonActionWaitingForWorker, message: "the retry prompt is not delivered to the resumed job yet", requeue: DefaultQueuedRequeueDelay}
						waiting = append(waiting, req)
						continue
					}
				}
				result := "the agent restarted and resumed the job; the retry was answered by the resumed run, no second turn was started"
				if req.Prompt != "" {
					result = "the agent restarted and resumed the job; the prompt was delivered to the running job as a message, no second turn was started"
				}
				record(req, result, nil)
				continue
			}
			// A retry waits until the Agent admits it. Only a wait that can never
			// make progress is time-boxed (Agent suspended / server not ready);
			// a retry waiting because the Agent is otherwise busy lasts without
			// limit like a Queued Job, stays visible in the ActionQueued
			// condition and remains cancellable (see job_scheduling.go).
			if blocked != nil {
				// An older retry waits: this one goes behind it.
				waiting = append(waiting, req)
				continue
			}
			adm, err := r.admitRetry(ctx, job)
			if err != nil {
				// The Agent cannot be read now: wait, do not fail the request.
				logging.Fail(logger, logging.LevelWarn, "job-admit-retry:"+job.Namespace+"/"+job.Name, "decide whether the retry may start", err,
					logging.Object("Job", job.Namespace, job.Name), logging.Action("retry"), logging.NextRetry(DefaultQueuedRequeueDelay))
				adm = admission{reason: kubeadpv1alpha1.ReasonActionWaitingForAgent, message: err.Error(), requeue: DefaultQueuedRequeueDelay}
			}
			if adm.denied {
				// Provider quota in Strict mode rejects the retry outright: it never waits.
				record(req, "", errors.New(adm.message))
				continue
			}
			if !adm.ok {
				if adm.waitIsPointless(job) {
					record(req, "", fmt.Errorf("timed out after %s waiting for the Agent", actionQueueTimeout))
					continue
				}
				blocked = &adm
				waiting = append(waiting, req)
				continue
			}
		}

		var retryCreds *kubeadp.RunCredsPayload
		var retryCredsHash string
		var retryAgent *kubeadpv1alpha1.Agent
		if asRetry {
			if req.Type == "retry" {
				// Carry the Job's CURRENT compaction.beforeRetry with the retry. The
				// value is read at retry time, not only at start: a change made to a
				// finished Job is honoured on the next retry. An explicit request or
				// the kubeadp.io/retry-compact annotation still wins over the spec.
				if req.Compact == nil && job.Spec.Compaction != nil && job.Spec.Compaction.BeforeRetry != nil {
					v := *job.Spec.Compaction.BeforeRetry
					req.Compact = &v
				}
			} else {
				// A message resuming an interrupted job continues the interrupted
				// conversation: never compact before it.
				off := false
				req.Compact = &off
			}
			if err := r.restoreJobAccess(ctx, job); err != nil {
				record(req, "", err)
				r.recordActionFailure(job, req, err)
				continue
			}
			agent := &kubeadpv1alpha1.Agent{}
			if err := r.Get(ctx, types.NamespacedName{Name: jobAgentName(job), Namespace: job.Namespace}, agent); err == nil {
				retryAgent = agent
				var credErr error
				retryCreds, retryCredsHash, credErr = r.resolveJobRetryCreds(ctx, job, agent)
				if credErr != nil {
					record(req, "", credErr)
					r.recordActionFailure(job, req, credErr)
					continue
				}
			}
		}

		resultMsg, actionErr := executeWorkerAction(ctx, wc, jobID, req, retryCreds, asRetry)
		if actionErr == nil && asRetry && retryCreds != nil {
			run := jobRunCredsRun(job)
			if len(retryCreds.Items) == 0 {
				job.Status.Credentials = nil
				run.setCondition(metav1.ConditionFalse, runCredsReasonRevoked, "All per-run credentials were removed")
				if err := run.record(ctx, r.Client, "", ""); err != nil {
					logging.Fail(logger, logging.LevelWarn, "job-run-creds-clear:"+job.Namespace+"/"+job.Name, "clear per-run credential annotations after retry", err,
						logging.Object("Job", job.Namespace, job.Name), logging.Action("degraded"), logging.Hint("annotations will be cleared on the next reconcile"))
				}
			} else {
				run.setCondition(metav1.ConditionTrue, runCredsReasonDelivered, "Per-run credentials were delivered")
				if err := run.record(ctx, r.Client, retryCredsHash, agentBootID(retryAgent)); err != nil {
					logging.Fail(logger, logging.LevelWarn, "job-run-creds-record:"+job.Namespace+"/"+job.Name, "record per-run credential annotations after retry", err,
						logging.Object("Job", job.Namespace, job.Name), logging.Action("degraded"), logging.Hint("the credentials were delivered; their fingerprint will be recorded on the next reconcile"))
				}
			}
		}
		if slot && actionErr != nil && isWorkerAtParallelLimit(actionErr) {
			// The worker's own max_parallel is reached: a wait, not a failure.
			blocked = &admission{reason: kubeadpv1alpha1.ReasonActionWaitingForWorker,
				message: "the agent runs its max_parallel jobs", requeue: DefaultQueuedRequeueDelay}
			waiting = append(waiting, req)
			continue
		}
		if slot && actionErr != nil && workerJobRuns(ctx, wc, jobID, actionErr) {
			// Only the answer got lost: the job was finished, now it runs.
			actionErr = nil
		}
		record(req, resultMsg, actionErr)

		if actionErr == nil && req.Type == "fork" {
			// A fork is a new worker job started from this Job's worktree. The
			// Job object is created first; its own reconcile submits it to the
			// worker with the object UID as the idempotency key (a normal
			// start), so there is exactly one worker job per start even if the
			// controller restarts mid-way. spec.fromWorktree carries the parent
			// worker job id so the worker branches from its worktree.
			if name, err := r.createForkedJob(ctx, job, req.ID, req.Model, req.Prompt); err != nil {
				logReconcileFailure(logger, err, "create the forked job", job, logging.Action("gave-up"), logging.Hint("the fork action keeps its error in the job status"))
				job.Status.Actions[len(job.Status.Actions)-1].Error = "fork could not be created: " + err.Error()
			} else {
				job.Status.Actions[len(job.Status.Actions)-1].Result = "forked: " + name
			}
		}

		if actionErr == nil && req.Type == "review" {
			// A review creates a Job object first, just like fork: its own
			// reconcile submits the worker job with the object UID as the
			// idempotency key.
			if name, err := r.createReviewJob(ctx, job, req.ID, req.Model, req.Prompt); err != nil {
				logReconcileFailure(logger, err, "create the review job", job, logging.Action("gave-up"), logging.Hint("the review action keeps its error in the job status"))
				job.Status.Actions[len(job.Status.Actions)-1].Error = "review could not be created: " + err.Error()
			} else {
				job.Status.Actions[len(job.Status.Actions)-1].Result = "review: " + name
			}
		}

		if actionErr == nil && asRetry {
			wasFinished := job.Status.Phase == kubeadpv1alpha1.JobPhaseCompleted || job.Status.Phase == kubeadpv1alpha1.JobPhaseFailed
			if req.Type == "retry" {
				// The retry is a new start: record the override (event and Agent
				// counter) if admission flagged it, once per start.
				r.recordQuotaOverrideStart(ctx, job)
			}
			if req.Type == "message" {
				// The message resumes the interrupted job in place: the timeout
				// clock keeps running from the original start (only a pause
				// pauses it), so reset the mirrored run without moving it.
				keep := job.Status.StartTime
				resetForRerun(job, true, false)
				job.Status.StartTime = keep
			} else {
				// A retry is a new start of a finished Job: the mirrored run and
				// the timeout clock both restart.
				resetForRerun(job, true, false)
			}
			if req.Type == "retry" && wasFinished && slot {
				// The retry is a new start: it counts against the Agent's start quota.
				r.recordRetryStart(ctx, job)
			}
		}
		if actionErr != nil {
			r.recordActionFailure(job, req, actionErr)
		}

		// A finished job is short-circuited before syncWorkerJob runs, so without this its
		// status.worker is never re-read after an action (commit/discard/review/revert/clean all
		// change what the worker reports). Re-mirror it in the same reconcile that persists the
		// action, so the new commit/finishedAt/elapsed are visible the moment the action lands.
		// Fork and review leave this worker job alone (and have no client here).
		if actionErr == nil && wc != nil && req.Type != "retry" && isJobFinished(job.Status.Phase) {
			r.refreshFinishedWorkerStatus(ctx, job, wc)
		}

		// Persist status.actions after EACH executed action, so a conflict or a restart cannot run it twice.
		if err := r.Status().Update(ctx, job); err != nil {
			return changed, err
		}
		if req.Type == "kill" && len(waiting) > 0 {
			cancelWaiting("cancelled: the Job was killed")
		}
	}

	if setActionQueued(job, blocked, len(waiting)) {
		changed = true
		if blocked != nil && r.Recorder != nil {
			r.Recorder.Eventf(job, nil, corev1.EventTypeNormal, "ActionQueued", "Queued", "%d retry request(s) wait: %s", len(waiting), blocked.message)
		}
	}

	if changed {
		if err := r.Status().Update(ctx, job); err != nil {
			return false, err
		}
	}
	if cancelRetries && changed && isJobFinished(job.Status.Phase) {
		return true, r.dropStopAnnotation(ctx, job)
	}
	return changed, nil
}

// stopCarriedOut reports whether the stop of the Job is done and no retry waited for a slot when it came.
func stopCarriedOut(job *kubeadpv1alpha1.Job) bool {
	stopped := meta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeStopped)
	return isJobFinished(job.Status.Phase) &&
		stopped != nil && stopped.Status == metav1.ConditionTrue && stopped.Reason == kubeadpv1alpha1.ReasonUserStopped &&
		!meta.IsStatusConditionTrue(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeActionQueued)
}

// dropStopAnnotation removes the stop mark of a Job and keeps the status the caller holds.
func (r *JobReconciler) dropStopAnnotation(ctx context.Context, job *kubeadpv1alpha1.Job) error {
	status, before := job.Status, job.DeepCopy()
	delete(job.Annotations, AnnotationStop)
	err := r.Patch(ctx, job, client.MergeFrom(before))
	job.Status = status
	return err
}

// refreshFinishedWorkerStatus re-reads the worker job after an action ran on a finished job and
// mirrors the changed facts (commit, finishedAt, elapsedSeconds, reason and friends) into
// status.worker. A finished job is short-circuited before syncWorkerJob, so this is the only path
// that refreshes status.worker once the job is terminal. The worker's timestamps/elapsed/reason are
// reflected as-is (empty values clear the previous run's), so a finished job never keeps stale
// FinishedAt or ElapsedSeconds from an earlier run. It forces ObservedAt forward and never touches
// the phase or the result fields -- the job stays where it is. A worker that is gone is not an
// error: the action still succeeds and the status is left as it was.
func (r *JobReconciler) refreshFinishedWorkerStatus(ctx context.Context, job *kubeadpv1alpha1.Job, wc *kubeadp.Client) {
	jobID := job.Status.JobID
	if jobID == "" {
		return
	}
	callCtx, cancel := context.WithTimeout(ctx, workerCallTimeout)
	defer cancel()
	wjob, err := wc.Get(callCtx, jobID)
	if err != nil {
		if kubeadp.IsNotFound(err) {
			log.FromContext(ctx).V(1).Info("refresh the finished job's worker status", "error", err, "action", "ignored")
		} else {
			logging.Fail(log.FromContext(ctx), logging.LevelWarn, "job-refresh-finished-status:"+job.Namespace+"/"+job.Name, "refresh the finished job's worker status", err,
				logging.Object("Job", job.Namespace, job.Name), logging.Action("ignored"), logging.Hint("the worker may be gone; the status keeps its last known values"))
		}
		return
	}
	w := ensureWorkerStatus(job)
	nowMeta := metav1.NewTime(r.now())
	if wjob.Status != "" {
		w.Status = wjob.Status
	}
	if wjob.Engine != "" {
		w.Engine = wjob.Engine
	}
	if wjob.Model != "" {
		w.Model = wjob.Model
	}
	if wjob.Branch != "" {
		w.Branch = wjob.Branch
	}
	if wjob.Worktree != "" {
		w.Worktree = wjob.Worktree
	}
	if wjob.ConversationID != "" {
		w.ConversationID = wjob.ConversationID
	}
	// A finished job's worker is the truth: reflect its timestamps/elapsed/reason, clearing
	// stale values from a previous run instead of keeping them.
	w.FinishedAt = parseWorkerTimestamp(wjob.FinishedAt)
	if completed := parseWorkerTimestamp(wjob.CompletedAt); completed != nil {
		w.FinishedAt = completed
	}
	if wjob.ElapsedSeconds > 0 {
		w.ElapsedSeconds = wjob.ElapsedSeconds
	} else {
		w.ElapsedSeconds = 0
	}
	if wjob.Commit != "" {
		w.Commit = wjob.Commit
	}
	if len(wjob.Commits) > 0 {
		w.Commits = append([]string(nil), wjob.Commits...)
	}
	w.StartedAt = parseWorkerTimestamp(wjob.StartedAt)
	w.Reason = wjob.Reason
	// An explicit refresh: ObservedAt always advances here, bypassing the 30s throttle that the
	// running sync uses, so a finished job's lastAction and worker facts are visibly fresh.
	w.ObservedAt = &nowMeta
}

// resetForRerun clears what describes the finished run (result, usage, diff, outcome
// conditions) when a new run of the same worker job starts, so the Job no longer shows the
// old result. renewStart also renews job.Status.StartTime (a retry restarts the timeout
// clock); resume marks the Ready condition True (a resume after an agent restart keeps the
// first start time and stall state and runs on where it left off, it is not a new run).
func resetForRerun(job *kubeadpv1alpha1.Job, renewStart bool, resume bool) {
	w := job.Status.Worker
	if w == nil {
		w = &kubeadpv1alpha1.WorkerJobStatus{}
		job.Status.Worker = w
	}
	w.Status = "running"
	w.Result = ""
	w.Usage = nil
	w.Cost = ""
	w.Diff = nil
	w.Todo = nil
	w.PendingPermissions = 0
	w.FinishedAt = nil
	w.ElapsedSeconds = 0
	w.Live = nil
	w.Reason = ""
	now := metav1.Now()
	w.StartedAt = &now
	if renewStart {
		job.Status.StartTime = &now
	}
	if resume {
		meta.SetStatusCondition(&job.Status.Conditions, sanitizeCondition(metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeReady,
			Status:  metav1.ConditionTrue,
			Reason:  kubeadpv1alpha1.ReasonJobResumed,
			Message: "the agent restarted and the worker resumed the job",
		}))
	}
	for _, t := range []string{kubeadpv1alpha1.ConditionTypeSucceeded, kubeadpv1alpha1.ConditionTypeStopped, kubeadpv1alpha1.ConditionTypeJobLost} {
		meta.RemoveStatusCondition(&job.Status.Conditions, t)
	}
	if job.Status.Phase == kubeadpv1alpha1.JobPhaseCompleted || job.Status.Phase == kubeadpv1alpha1.JobPhaseFailed {
		job.Status.Phase = kubeadpv1alpha1.JobPhaseRunning
		job.Status.CompletionTime = nil
	}
}

// recordActionFailure makes a refused action visible (a Warning event), besides status.actions.
func (r *JobReconciler) recordActionFailure(job *kubeadpv1alpha1.Job, req kubeadpv1alpha1.JobActionRequest, err error) {
	if r.Recorder != nil {
		r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "ActionFailed", "ActionFailed", "%s %s: %v", req.Type, req.ID, err)
	}
}

func (r *JobReconciler) workerClientForJob(ctx context.Context, job *kubeadpv1alpha1.Job) (*kubeadp.Client, error) {
	agentName := jobAgentName(job)
	if agentName == "" {
		return nil, fmt.Errorf("job has no agentRef")
	}
	agent := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: agentName, Namespace: job.Namespace}, agent); err != nil {
		return nil, err
	}
	return buildWorkerClientForAgent(ctx, r.Client, agent)
}

// executeWorkerAction sends one action to the worker job. asRetry marks a
// message that resumes an interrupted job: it goes through the retry path
// (per-run credentials, compaction off) instead of the plain message route.
func executeWorkerAction(ctx context.Context, wc *kubeadp.Client, jobID string, req kubeadpv1alpha1.JobActionRequest, retryCreds *kubeadp.RunCredsPayload, asRetry bool) (string, error) {
	switch req.Type {
	case "retry":
		return "retried", wc.RetryWithOptions(ctx, jobID, req.Prompt, kubeadp.RetryOptions{
			Model:             req.Model,
			Hindsight:         req.Hindsight,
			HindsightQuery:    req.HindsightQuery,
			HindsightTurnSync: req.HindsightTurnSync,
			Compact:           req.Compact,
			Credentials:       retryCreds,
		})
	case "kill":
		return "killed", wc.Kill(ctx, jobID)
	case "interrupt":
		return "interrupted", wc.Interrupt(ctx, jobID)
	case "pause":
		return "paused", wc.Pause(ctx, jobID, true)
	case "resume":
		return "resumed", wc.Resume(ctx, jobID, strings.TrimSpace(req.Prompt))
	case "message":
		if asRetry {
			// The job is interrupted: this message starts the new turn with
			// itself as the newest user message. The retry path carries the
			// per-run credentials; compaction is off (set by the caller).
			return "delivered", wc.RetryWithOptions(ctx, jobID, req.Prompt, kubeadp.RetryOptions{
				Compact:     req.Compact,
				Credentials: retryCreds,
			})
		}
		res, err := wc.Message(ctx, jobID, req.Prompt)
		if err != nil {
			return "", err
		}
		// Record what the worker actually did with the message, not a guess:
		// "live" (stored in the engine's conversation and visible in the turn
		// running now) and "turn" (an interrupted job resumed and the new turn
		// starts with the message) read as delivered; "stored" (saved, seen at
		// the next step or turn) and "queued" (delivered at the next resume or
		// retry) read as themselves. Older workers answer without the label;
		// fall back to the delivered/queued flags they do send.
		if res != nil && res.Delivery != "" {
			switch res.Delivery {
			case "live", "turn":
				return "delivered", nil
			case "stored":
				return "stored", nil
			default:
				return "queued", nil
			}
		}
		if res != nil && res.Queued && !res.Delivered {
			return "queued", nil
		}
		return "delivered", nil
	case "compact":
		return "compacted", wc.Compact(ctx, jobID)
	case "fork":
		// A fork is a new worker job started from this job's worktree. The Job
		// object is created first by the caller (createForkedJob) and its own
		// reconcile submits it with the object UID as the idempotency key, so
		// nothing is sent to the worker here.
		return "forked", nil
	case "revert":
		commit := req.Commit
		if commit == "" {
			// Prompt was historical for revert; keep it as a fallback for existing manifests.
			commit = req.Prompt
		}
		return "reverted", wc.Revert(ctx, jobID, commit)
	case "unrevert":
		// The worker unreverts through revert with an empty commit.
		return "unreverted", wc.Revert(ctx, jobID, "")
	case "commit":
		return "committed", wc.Commit(ctx, jobID, req.Prompt, req.Only, req.Exclude)
	case "discard":
		return "discarded", wc.Discard(ctx, jobID, req.Files)
	case "review":
		// A review creates a Job object first (createReviewJob); its own
		// reconcile submits the worker job with the object UID as idempotency
		// key, so nothing is sent to the worker here.
		return "review requested", nil
	case "clean":
		return "cleaned", wc.Clean(ctx, jobID, req.Force, req.PurgeLog)
	default:
		return "", fmt.Errorf("unsupported action type %q", req.Type)
	}
}

// createForkedJob creates the Job object for a fork of parent. The fork keeps
// the settings of the parent and, unless the request names its own, its prompt
// and model.
func (r *JobReconciler) createForkedJob(ctx context.Context, parent *kubeadpv1alpha1.Job, seed, model, prompt string) (string, error) {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" && parent.Spec.Description != nil {
		prompt = *parent.Spec.Description
	}
	if prompt == "" && len(parent.Spec.Contexts) == 0 {
		return "", fmt.Errorf("job %s has no prompt to repeat: name a prompt for the fork", parent.Name)
	}
	return r.createChildJob(ctx, parent, seed, "fork", kubeadpv1alpha1.LabelForkedFrom, model, prompt, false)
}

// createReviewJob creates the Job object for a review of parent. The Job runs
// read-only (plan mode); the controller passes review_of to the worker so it
// executes the native review flow (diff instruction, read-only over the parent
// worktree) with this Job's UID as the idempotency key.
func (r *JobReconciler) createReviewJob(ctx context.Context, parent *kubeadpv1alpha1.Job, seed, model, prompt string) (string, error) {
	desc := strings.TrimSpace(prompt)
	if desc == "" {
		desc = "Review changes from job " + parent.Name
	}
	return r.createChildJob(ctx, parent, seed, "review", kubeadpv1alpha1.LabelReviewedFrom, model, desc, true)
}

// createChildJob creates a Job object derived from parent's worktree. The Job
// is created FIRST, before any worker job: its own reconcile submits it to the
// worker as a normal start with its UID as the idempotency key, and
// spec.fromWorktree (<parent worker job id>) makes the worker branch from the
// parent job's worktree. seed makes the child Job name stable across retries so
// the create is idempotent.
func (r *JobReconciler) createChildJob(ctx context.Context, parent *kubeadpv1alpha1.Job, seed, suffix, labelKey, model, description string, plan bool) (string, error) {
	agentName := jobAgentName(parent)
	if agentName == "" {
		return "", fmt.Errorf("parent job has no agentRef")
	}
	sourceID := parent.Status.JobID
	if sourceID == "" {
		return "", fmt.Errorf("parent job has no worker job id to %s from", suffix)
	}
	project := parent.Spec.Project
	if project == "" {
		// A parent stored before spec.project was required.
		agent := &kubeadpv1alpha1.Agent{}
		if err := r.Get(ctx, types.NamespacedName{Name: agentName, Namespace: parent.Namespace}, agent); err != nil {
			return "", err
		}
		project = mainProject(agent)
	}
	if model == "" {
		model = parent.Spec.Model
	}
	if model == "" && parent.Status.Worker != nil {
		// A parent stored before spec.model was required.
		model = parent.Status.Worker.Model
	}
	name := parent.Name + "-" + suffix + "-" + strings.ToLower(seed)
	if len(name) > 63 {
		name = name[len(name)-63:]
		name = strings.TrimLeft(name, "-.")
	}
	child := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: parent.Namespace,
			Labels:    map[string]string{labelKey: parent.Name},
		},
		Spec: kubeadpv1alpha1.JobSpec{Repository: parent.Spec.Repository},
	}
	if suffix == "fork" {
		parent.Spec.DeepCopyInto(&child.Spec)
		// The start point is the worktree of the parent, and what was asked of
		// the parent after its start is not repeated.
		child.Spec.GitRef = ""
		child.Spec.FromPatch = nil
		child.Spec.ActionRequests = nil
		child.Spec.Description = nil
		child.Spec.DisplayName = forkDisplayName(parent.Spec.DisplayName)
	}
	child.Spec.AgentRef = &kubeadpv1alpha1.AgentReference{Name: agentName}
	child.Spec.Project = project
	child.Spec.FromWorktree = sourceID
	child.Spec.Model = model
	if plan {
		p := true
		child.Spec.Plan = &p
	}
	if description != "" {
		child.Spec.Description = &description
	}
	if err := r.Create(ctx, child); err != nil && !apierrors.IsAlreadyExists(err) {
		return "", err
	}
	return name, nil
}

// forkDisplayName marks the display name of a fork, so that the lists tell it
// from its parent. A parent without one keeps the fork without one.
func forkDisplayName(parent string) string {
	const mark, limit = " (Fork)", 128
	if parent == "" {
		return ""
	}
	name := []rune(strings.TrimSuffix(parent, mark))
	if len(name) > limit-len(mark) {
		name = name[:limit-len(mark)]
	}
	return string(name) + mark
}

// recordRetryStart counts the retry of a finished Job as a start of its Agent (quota).
func (r *JobReconciler) recordRetryStart(ctx context.Context, job *kubeadpv1alpha1.Job) {
	if job.Spec.AgentRef == nil {
		return
	}
	cfg, agentName, err := r.getAgentConfigWithName(ctx, job)
	if err != nil || cfg.quota == nil {
		return
	}
	agent, err := r.getAgentForQuota(ctx, agentName, job.Namespace)
	if err != nil {
		return
	}
	if err := r.recordJobStart(ctx, agent, job, cfg.quota); err != nil {
		logReconcileFailureFrom(ctx, err, "record the start of the retry for the quota", job, logging.Action("degraded"), logging.Hint("the retry runs without the quota start being recorded"))
	}
}
