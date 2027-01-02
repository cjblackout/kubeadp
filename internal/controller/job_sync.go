// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/go-logr/logr"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/logging"
)

// syncWorkerJob polls the worker for job status while status.jobId is known,
// and updates job.Status.Worker accordingly.
// workerSyncRetryDelay is how long a Job waits before the worker sync is retried after a transient problem.
const (
	workerSyncRetryDelay = 10 * time.Second
	workerCallTimeout    = 10 * time.Second
)

// logJobTransitionFields names the actor and identity of a job on its
// life-cycle line: the agent that runs it, its project, its controller and
// worker ids and the model, plus the duration an ended run took.
func logJobTransitionFields(job *kubeadpv1alpha1.Job) []logging.Field {
	fields := []logging.Field{
		logging.Object("Job", job.Namespace, job.Name),
	}
	if job.Status.AgentRef != nil && job.Status.AgentRef.Name != "" {
		fields = append(fields, logging.Str("agent", job.Status.AgentRef.Name))
	}
	if job.Spec.Project != "" {
		fields = append(fields, logging.Str("project", job.Spec.Project))
	}
	if job.Status.JobID != "" {
		fields = append(fields, logging.Str("jobId", job.Status.JobID))
	}
	if job.Spec.Model != "" {
		fields = append(fields, logging.Str("model", job.Spec.Model))
	}
	if job.Status.StartTime != nil {
		fields = append(fields, logging.Duration("duration", time.Since(job.Status.StartTime.Time)))
	}
	return fields
}

func (r *JobReconciler) syncWorkerJob(ctx context.Context, job *kubeadpv1alpha1.Job) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	if job.Status.JobID == "" {
		return ctrl.Result{}, nil
	}

	jobID := job.Status.JobID
	agentName := jobAgentName(job)
	if agentName == "" {
		return ctrl.Result{}, nil
	}
	logger = logger.WithValues("namespace", job.Namespace, "name", job.Name, "agent", agentName, "jobId", jobID)

	agent := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: agentName, Namespace: job.Namespace}, agent); err != nil {
		if !errors.IsNotFound(err) {
			return ctrl.Result{RequeueAfter: workerSyncRetryDelay}, nil
		}
		// The referenced Agent no longer exists. Surface a clear condition and
		// refuse to keep the Job running forever: once the missing window exceeds
		// the grace period, fail the Job with reason AgentNotFound.
		//
		// The window starts at the first observation, kept in the transition time of
		// AgentAvailable: Ready may have been False earlier for another reason.
		availCond := meta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeAgentAvailable)
		var missingSince time.Time
		if availCond != nil && availCond.Status == metav1.ConditionFalse {
			missingSince = availCond.LastTransitionTime.Time
		} else {
			// First observation this reconcile, or the condition is still True from a
			// previous run when the Agent existed: start the window at now.
			missingSince = r.now()
			setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
				Type:               kubeadpv1alpha1.ConditionTypeAgentAvailable,
				Status:             metav1.ConditionFalse,
				Reason:             kubeadpv1alpha1.ReasonAgentNotFound,
				Message:            "Referenced Agent not found",
				ObservedGeneration: job.Generation,
			})
		}
		missing := r.now().Sub(missingSince)
		if missing < 0 {
			missing = 0
		}
		orig := job.DeepCopy()
		if missing > JobUnreachableGrace {
			job.Status.Phase = kubeadpv1alpha1.JobPhaseFailed
			if job.Status.CompletionTime == nil {
				nowMeta := metav1.NewTime(r.now())
				job.Status.CompletionTime = &nowMeta
			}
			ensureWorkerStatus(job).Status = "lost"
			setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
				Type:               kubeadpv1alpha1.ConditionTypeReady,
				Status:             metav1.ConditionFalse,
				Reason:             kubeadpv1alpha1.ReasonAgentNotFound,
				Message:            "Referenced Agent was not found; refusing to retry",
				ObservedGeneration: job.Generation,
			})
			normalizeWorkerStatus(job)
			if err := updateStatusWithFallback(ctx, r.Client, orig, job, r.Recorder, func(fresh client.Object) {
				fj := fresh.(*kubeadpv1alpha1.Job)
				fj.Status.Phase = kubeadpv1alpha1.JobPhaseFailed
				fj.Status.ObservedGeneration = fj.Generation
				setStatusConditionSanitized(&fj.Status.Conditions, metav1.Condition{
					Type:               kubeadpv1alpha1.ConditionTypeReady,
					Status:             metav1.ConditionFalse,
					Reason:             "StatusFallback",
					Message:            "Referenced Agent was not found; refusing to retry",
					ObservedGeneration: fj.Generation,
				})
			}); err != nil {
				return ctrl.Result{}, err
			}
			r.clearRunningMetaFetch(job.UID)
			return ctrl.Result{}, nil
		}
		// Within the grace window: keep the Job Running but surface the missing
		// Agent so the user sees why it is stuck. Persist the AgentAvailable
		// condition (and its LastTransitionTime) so the missing window survives
		// reconsciles; the Ready condition is also set to reflect the failure.
		setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
			Type:               kubeadpv1alpha1.ConditionTypeReady,
			Status:             metav1.ConditionFalse,
			Reason:             kubeadpv1alpha1.ReasonAgentNotFound,
			Message:            "Referenced Agent not found; the Job will fail if it stays missing",
			ObservedGeneration: job.Generation,
		})
		if err := r.Status().Update(ctx, job); err != nil {
			if errors.IsConflict(err) {
				logger.V(1).Info("update the Job to persist the missing-agent condition", "error", err, "action", "ignored")
			} else {
				logging.Fail(logger, logging.LevelWarn, "job-missing-agent-condition:"+job.Namespace+"/"+job.Name, "update the Job to persist the missing-agent condition", err,
					logging.Object("Job", job.Namespace, job.Name), logging.Action("retry"), logging.NextRetry(workerSyncRetryDelay))
			}
			return ctrl.Result{RequeueAfter: workerSyncRetryDelay}, nil
		}
		logging.Log(logger, logging.LevelInfo, "sync the job", err, logging.Object("Job", job.Namespace, job.Name),
			logging.Str("reason", "agent not found"), logging.Action("retry"), logging.NextRetry(workerSyncRetryDelay))
		return ctrl.Result{RequeueAfter: workerSyncRetryDelay}, nil
	}
	// The Agent resolves: clear the AgentAvailable condition so a later absence is
	// anchored at a fresh first-observation time.
	if c := meta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeAgentAvailable); c == nil || c.Status != metav1.ConditionTrue {
		setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
			Type:               kubeadpv1alpha1.ConditionTypeAgentAvailable,
			Status:             metav1.ConditionTrue,
			Reason:             "AgentAvailable",
			Message:            "Referenced Agent is present",
			ObservedGeneration: job.Generation,
		})
	}
	if agent.Status.URL == "" {
		logging.Log(logger, logging.LevelInfo, "sync the job", nil, logging.Object("Job", job.Namespace, job.Name),
			logging.Str("reason", "the agent has no worker URL"), logging.Action("retry"), logging.NextRetry(workerSyncRetryDelay))
		return ctrl.Result{RequeueAfter: workerSyncRetryDelay}, nil
	}

	// Fetch token with a bounded context deadline.
	secret := &corev1.Secret{}
	secretKey := types.NamespacedName{Name: KubeadpSecretNameFor(agent), Namespace: job.Namespace}
	secretCtx, cancelSecret := context.WithTimeout(ctx, workerCallTimeout)
	err := r.Get(secretCtx, secretKey, secret)
	cancelSecret()
	if err != nil {
		if errors.IsNotFound(err) {
			logging.Log(logger, logging.LevelInfo, "read the worker token secret", err, logging.Object("Job", job.Namespace, job.Name),
				logging.Str("secret", secretKey.Name), logging.Action("retry"), logging.NextRetry(workerSyncRetryDelay))
			return ctrl.Result{RequeueAfter: workerSyncRetryDelay}, nil
		}
		return ctrl.Result{}, fmt.Errorf("reading worker token secret %s: %w", secretKey.Name, err)
	}
	token := strings.TrimSpace(string(secret.Data[KubeadpAPITokenKey]))

	wclient, err := kubeadp.New(agent.Status.URL, token)
	if err != nil {
		logging.Fail(logger, logging.LevelError, "job-worker-client:"+job.Namespace+"/"+job.Name, "build the worker client", err,
			logging.Object("Job", job.Namespace, job.Name), logging.Str("url", agent.Status.URL), logging.Action("retry"), logging.NextRetry(workerSyncRetryDelay),
			logging.Hint("check the worker URL the agent reports in status"))
		return ctrl.Result{RequeueAfter: workerSyncRetryDelay}, nil
	}

	now := r.now()
	nowMeta := metav1.NewTime(now)
	orig := job.DeepCopy()

	var agentBootID string
	if agent.Status.Worker != nil {
		agentBootID = agent.Status.Worker.BootID
	}
	agentReady := agent.Status.Ready && (agent.Status.Worker == nil || agent.Status.Worker.Ready)

	var observedAt, startTime, unreachableSince, unverifiedSince *time.Time
	var observedBootID string
	if job.Status.StartTime != nil {
		t := job.Status.StartTime.Time
		startTime = &t
	}
	if job.Status.Worker != nil {
		observedBootID = job.Status.Worker.BootID
		if job.Status.Worker.ObservedAt != nil {
			t := job.Status.Worker.ObservedAt.Time
			observedAt = &t
		}
	}
	if cond := meta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable); cond != nil && cond.Status == metav1.ConditionFalse {
		t := cond.LastTransitionTime.Time
		unreachableSince = &t
	}
	if cond := meta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerSyncStale); cond != nil && cond.Status == metav1.ConditionTrue {
		t := cond.LastTransitionTime.Time
		unverifiedSince = &t
	}

	// The Agent's WorkerReachable condition (owned by worker_sync) is the single
	// reachability source for the Job controller. When the Agent reports the
	// worker unreachable, skip the per-job probe entirely and let
	// decideUnreachableJobState drive the state with the Agent's transition time
	// as the unreachable anchor; an absent condition is treated as unknown and we
	// probe as before so agent startup never regresses.
	var wjob *kubeadp.Job
	agentWorkerReachable := true
	if cond := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable); cond != nil {
		agentWorkerReachable = cond.Status == metav1.ConditionTrue
		if !agentWorkerReachable {
			t := cond.LastTransitionTime.Time
			unreachableSince = &t
			// The worker_sync loop owns the reachability signal and re-probes on a
			// fast interval, so back off reading the job until it flips again.
			logger.V(1).Info("agent reports worker unreachable; deferring to worker_sync")
		}
	}

	if agentWorkerReachable {
		// Fetch job with a bounded context deadline. The probe only runs while the
		// Agent's WorkerReachable condition reports the worker reachable.
		callCtx, cancelCall := context.WithTimeout(ctx, workerCallTimeout)
		wjob, err = wclient.Get(callCtx, jobID)
		cancelCall()
	}

	supportsLiveness := (wjob != nil && wjob.Live != nil) || agentBootID != "" || AgentHasFeature(agent, "job.liveness")
	in := JobStateInput{
		Now:                    now,
		CurrentPhase:           job.Status.Phase,
		JobID:                  jobID,
		CreatedAt:              job.CreationTimestamp.Time,
		StartTime:              startTime,
		ObservedAt:             observedAt,
		ObservedBootID:         observedBootID,
		UnreachableSince:       unreachableSince,
		UnverifiedSince:        unverifiedSince,
		AgentReady:             agentReady,
		AgentSuspended:         agent.Spec.Suspend,
		AgentBootID:            agentBootID,
		WorkerSupportsLiveness: supportsLiveness,
	}

	if err != nil {
		var apiErr *kubeadp.APIError
		if kubeadp.IsNotFound(err) || (stderrors.As(err, &apiErr) && apiErr.Status == 404) {
			in.WorkerReachable = true
			in.WorkerNotFound = true
		} else {
			logging.Fail(logger, logging.LevelWarn, "job-worker-unreachable:"+job.Namespace+"/"+job.Name, "poll the worker job", err,
				logging.Object("Job", job.Namespace, job.Name), logging.Action("retry"), logging.NextRetry(workerSyncRetryDelay))
			in.WorkerReachable = false
		}
	} else if wjob != nil {
		in.WorkerReachable = true
		in.WorkerStatus = wjob.Status
		in.Liveness = parseWorkerLiveness(wjob.Live)
	}

	// Resolve the effective stall policy for this Job (Job > Agent/template
	// worker config > cluster workerDefaults > defaults) and feed the stall
	// state machine with the persisted status.stall.
	in.StallPolicy = r.resolveJobStallPolicy(ctx, job, agent)
	in.Stall = job.Status.Stall

	dec := decideJobState(in)
	JobStateDecisionsTotal.WithLabelValues(string(dec.Kind)).Inc()
	logging.DebugChanged(logger, "job-state:"+job.Namespace+"/"+job.Name, "evaluated job state",
		string(dec.Kind)+"/"+string(dec.Phase),
		logging.Str("decision", string(dec.Kind)), logging.Str("phase", string(dec.Phase)))
	job.Status.ObservedGeneration = job.Generation

	if dec.WorkerReachable != nil {
		if *dec.WorkerReachable {
			setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
				Type:               kubeadpv1alpha1.ConditionTypeWorkerReachable,
				Status:             metav1.ConditionTrue,
				Reason:             "WorkerReachable",
				Message:            "The agent API responded successfully",
				ObservedGeneration: job.Generation,
			})
		} else {
			errMsg := "worker unreachable"
			if err != nil {
				errMsg = err.Error()
			} else if !agentWorkerReachable {
				errMsg = "agent reports worker unreachable (WorkerReachable condition)"
			}
			setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
				Type:               kubeadpv1alpha1.ConditionTypeWorkerReachable,
				Status:             metav1.ConditionFalse,
				Reason:             kubeadpv1alpha1.ReasonWorkerUnreachable,
				Message:            errMsg,
				ObservedGeneration: job.Generation,
			})
		}
	}

	if dec.SyncStale || dec.Kind == JobDecisionStalled {
		reason := kubeadpv1alpha1.ReasonWorkerSyncStale
		if dec.Kind == JobDecisionStalled {
			reason = "JobStalled"
		} else if dec.Unverified {
			reason = kubeadpv1alpha1.ReasonLivenessUnverified
		}
		setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
			Type:               kubeadpv1alpha1.ConditionTypeWorkerSyncStale,
			Status:             metav1.ConditionTrue,
			Reason:             reason,
			Message:            dec.Message,
			ObservedGeneration: job.Generation,
		})
	} else {
		setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
			Type:               kubeadpv1alpha1.ConditionTypeWorkerSyncStale,
			Status:             metav1.ConditionFalse,
			Reason:             kubeadpv1alpha1.ReasonWorkerSyncFresh,
			Message:            "The agent state is fresh",
			ObservedGeneration: job.Generation,
		})
	}

	// Drive the stall-recovery state machine: persist the phase/attempt/timers
	// chosen by decideJobState and, when a stall action is due, stop the
	// worker run and retry it (or abort once maxRetries is exhausted).
	r.syncStallStatus(ctx, job, in, dec, wclient, logger)

	if in.WorkerReachable && !in.WorkerNotFound && wjob != nil {
		w := ensureWorkerStatus(job)
		if w.ObservedAt == nil || now.Sub(w.ObservedAt.Time) >= 30*time.Second {
			w.ObservedAt = &nowMeta
		}
		if agentBootID != "" && (w.BootID == "" || dec.Kind == JobDecisionRunningVerified || dec.Kind == JobDecisionPaused || dec.Kind == JobDecisionInterrupted || dec.Kind == JobDecisionWaitingCreds || dec.IsTerminal()) {
			w.BootID = agentBootID
		}
		// The worker's live view is the single source of truth: mirror it always so a
		// terminal job (which reports live: null) clears a stale pidAlive from a previous
		// run instead of keeping "true" on an ended job.
		w.Live = mirrorJobLiveness(wjob.Live)
		if wjob.Status != "" {
			w.Status = wjob.Status
			trackPausedTime(job, w, nowMeta)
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
		// Mirror the worker's reported termination reason (empty clears it), so a
		// terminal job carries a concrete reason instead of only the generic status.
		w.Reason = wjob.Reason
		// Mirror the message-queue bookkeeping (empty clears): which messages wait
		// for the next turn, and which recent ones were injected into a turn.
		w.QueuedMessages = mirrorWorkerQueuedMessages(wjob.QueuedMessages)
		w.DeliveredMessages = mirrorWorkerDeliveredMessages(wjob.DeliveredMessages)
		// Mirror per-job Hindsight memory save status directly from the worker job API.
		job.Status.HindsightMemory = hindsightMemoryStatus(wjob.HindsightMemory)
		// A retry uses the current bank of the Project: report the one really used.
		if bank := stringValue(wjob.HindsightMemory["bank"]); bank != "" {
			job.Status.HindsightBank = bank
		}
		// A new run (a retry or a restart) resets the worker's started_at. When the worker
		// reports a started_at that differs from the one we already recorded, the previous
		// run's FinishedAt/ElapsedSeconds are stale and must be cleared rather than kept.
		// A terminal job likewise reflects the worker's final truth.
		workerStarted := parseWorkerTimestamp(wjob.StartedAt)
		newRun := workerStarted != nil && (w.StartedAt == nil || !workerStarted.Time.Equal(w.StartedAt.Time))
		if isTerminalJobStatus(wjob.Status) || newRun {
			// Reflect the worker's finished/elapsed truth, clearing stale values from a
			// previous run. ElapsedSeconds is the current run's elapsed time (started_at
			// based); only old rows without a started_at fall back to the total.
			w.FinishedAt = parseWorkerTimestamp(wjob.FinishedAt)
			if wjob.ElapsedSeconds > 0 {
				w.ElapsedSeconds = wjob.ElapsedSeconds
			} else {
				w.ElapsedSeconds = 0
			}
		} else if wjob.FinishedAt != "" {
			// Same run still in progress: keep the last known finished time/elapsed when the
			// worker reports none (for example a cleaned worktree), only overwriting on a value.
			w.FinishedAt = parseWorkerTimestamp(wjob.FinishedAt)
			if wjob.ElapsedSeconds > 0 {
				w.ElapsedSeconds = wjob.ElapsedSeconds
			}
		}
		if wjob.Commit != "" {
			w.Commit = wjob.Commit
		}
		if len(wjob.Commits) > 0 {
			w.Commits = append([]string(nil), wjob.Commits...)
		}
		w.StartedAt = workerStarted
		// CompletedAt historically also fed FinishedAt; keep it as a fallback when the
		// worker has no finished_at yet, otherwise the field reflects the current run.
		if completed := parseWorkerTimestamp(wjob.CompletedAt); completed != nil {
			w.FinishedAt = completed
		}
		// Surface the worker's turn-level state on the Ready condition: a paused or
		// an interrupted job waits for user input and is not ready to continue on
		// its own; a running job is. The Ready condition is set once at submit and
		// only flipped here, so the flip back to True happens exactly when the
		// worker reports the job running again (its own PID check, so it is
		// trusted without waiting for liveness verification).
		switch {
		case wjob.Status == workerStatusInterrupted:
			setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
				Type:               kubeadpv1alpha1.ConditionTypeReady,
				Status:             metav1.ConditionFalse,
				Reason:             kubeadpv1alpha1.ReasonJobInterrupted,
				Message:            "The job's running turn was interrupted; it waits for a message or a retry",
				ObservedGeneration: job.Generation,
			})
		case wjob.Status == workerStatusPaused:
			setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
				Type:               kubeadpv1alpha1.ConditionTypeReady,
				Status:             metav1.ConditionFalse,
				Reason:             kubeadpv1alpha1.ReasonJobPaused,
				Message:            "The job is paused; resume it to continue (held messages are kept)",
				ObservedGeneration: job.Generation,
			})
		case wjob.Status == "running":
			setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
				Type:               kubeadpv1alpha1.ConditionTypeReady,
				Status:             metav1.ConditionTrue,
				Reason:             reasonWorkerJobStarted,
				Message:            "The job runs on the worker",
				ObservedGeneration: job.Generation,
			})
		}
	}

	if dec.Kind == JobDecisionLost {
		wasLost := orig.Status.Phase == kubeadpv1alpha1.JobPhaseFailed && meta.IsStatusConditionTrue(orig.Status.Conditions, kubeadpv1alpha1.ConditionTypeJobLost)
		job.Status.ObservedGeneration = job.Generation
		ensureWorkerStatus(job).Status = "lost"
		job.Status.Phase = kubeadpv1alpha1.JobPhaseFailed
		if job.Status.CompletionTime == nil {
			job.Status.CompletionTime = &nowMeta
		}
		setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
			Type:               kubeadpv1alpha1.ConditionTypeJobLost,
			Status:             metav1.ConditionTrue,
			Reason:             kubeadpv1alpha1.ReasonJobLost,
			Message:            dec.Message,
			ObservedGeneration: job.Generation,
		})
		if !wasLost && r.Recorder != nil {
			r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "JobLost", "JobLost", "%s", dec.Message)
		}
		normalizeWorkerStatus(job)
		if err := updateStatusWithFallback(ctx, r.Client, orig, job, r.Recorder, func(fresh client.Object) {
			fj := fresh.(*kubeadpv1alpha1.Job)
			fj.Status.Phase = kubeadpv1alpha1.JobPhaseFailed
			fj.Status.ObservedGeneration = fj.Generation
			setStatusConditionSanitized(&fj.Status.Conditions, metav1.Condition{
				Type:               kubeadpv1alpha1.ConditionTypeJobLost,
				Status:             metav1.ConditionTrue,
				Reason:             "StatusFallback",
				Message:            workerOutcomeMessage("Job lost", dec.Message),
				ObservedGeneration: fj.Generation,
			})
		}); err != nil {
			if errors.IsNotFound(err) {
				return ctrl.Result{}, nil
			}
			return ctrl.Result{}, fmt.Errorf("updating lost job status: %w", err)
		}
		r.clearRunningMetaFetch(job.UID)
		return ctrl.Result{}, nil
	}

	// Query todo, permissions, and diff stat while running (throttled to once per 15s per job).
	if in.WorkerReachable && wjob != nil && wjob.Status == "running" && !dec.IsTerminal() && r.shouldFetchRunningMeta(job.UID, now) {
		metaCtx, cancelMeta := context.WithTimeout(ctx, workerCallTimeout)
		if todoList, err := wclient.Todo(metaCtx, jobID); err == nil {
			var items []kubeadpv1alpha1.TodoItemStatus
			for _, item := range todoList {
				items = append(items, kubeadpv1alpha1.TodoItemStatus{
					Content: item.Content,
					Status:  item.Status,
				})
			}
			if len(items) > 0 || job.Status.Worker != nil {
				ensureWorkerStatus(job).Todo = items
			}
		}
		if perms, err := wclient.Permissions(metaCtx, jobID); err == nil {
			if len(perms) > 0 || job.Status.Worker != nil {
				ensureWorkerStatus(job).PendingPermissions = int32(len(perms))
			}
		}
		if diffStr, err := wclient.Diff(metaCtx, jobID, true); err == nil && diffStr != "" {
			if parsed := parseDiffStat(diffStr); parsed != nil {
				ensureWorkerStatus(job).Diff = parsed
			}
		}
		cancelMeta()
	}

	// Terminal states handling
	if dec.IsTerminal() && wjob != nil {
		r.clearRunningMetaFetch(job.UID)
		termCtx, cancelTerm := context.WithTimeout(ctx, workerCallTimeout)
		// Read result
		if res, err := wclient.Result(termCtx, jobID); err == nil {
			if res.Response != "" {
				const maxResultLen = 4096
				if len(res.Response) > maxResultLen {
					ensureWorkerStatus(job).Result = truncateUTF8(res.Response, maxResultLen) + "... (truncated)"
				} else {
					ensureWorkerStatus(job).Result = res.Response
				}
			}
			if res.Usage != nil {
				usage := &kubeadpv1alpha1.TokenUsage{
					Input:     res.Usage.InputTokens,
					Output:    res.Usage.OutputTokens,
					Reasoning: res.Usage.ReasoningTokens,
					Cache:     res.Usage.CacheTokens,
				}
				costStr := fmt.Sprintf("%.6f", res.Usage.Cost)
				w := ensureWorkerStatus(job)
				w.Usage = usage
				w.Cost = costStr
				if job.Status.Session == nil {
					job.Status.Session = &kubeadpv1alpha1.SessionInfo{}
				}
				job.Status.Session.Summary = &kubeadpv1alpha1.SessionSummary{
					Cost:       costStr,
					TokenUsage: usage,
				}
			}
		}

		// Read diff stat
		if diffStr, err := wclient.Diff(termCtx, jobID, true); err == nil && diffStr != "" {
			if parsed := parseDiffStat(diffStr); parsed != nil {
				ensureWorkerStatus(job).Diff = parsed
			}
		}
		cancelTerm()

		// Map to Phase and Conditions per M1 specification
		mapWorkerStatusToJobOutcome(job, dec.WorkerStatus)
		normalizeWorkerStatus(job)

		desired := job.Status.DeepCopy()
		if err := updateStatusWithFallback(ctx, r.Client, orig, job, r.Recorder, func(fresh client.Object) {
			fj := fresh.(*kubeadpv1alpha1.Job)
			fj.Status.Phase = desired.Phase
			fj.Status.ObservedGeneration = fj.Generation
			setStatusConditionSanitized(&fj.Status.Conditions, metav1.Condition{
				Type:               kubeadpv1alpha1.ConditionTypeSucceeded,
				Status:             metav1.ConditionFalse,
				Reason:             "StatusFallback",
				Message:            "The job reached terminal status",
				ObservedGeneration: fj.Generation,
			})
		}); err != nil {
			// If not found in cluster, don't fail reconcile
			if errors.IsNotFound(err) {
				return ctrl.Result{}, nil
			}
			return ctrl.Result{}, fmt.Errorf("updating terminal job status: %w", err)
		}
		return ctrl.Result{}, nil
	}

	// Warning-only stall report for jobs whose stall recovery is disabled
	// (status.stall never created by syncStallStatus). When the stall machine
	// is active it emits its own events per phase; guard against double warns.
	if dec.Kind == JobDecisionStalled && dec.StallPhase == "" && r.Recorder != nil {
		prev := meta.FindStatusCondition(orig.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerSyncStale)
		if prev == nil || prev.Reason != "JobStalled" {
			r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "JobStalled", "JobStalled", "%s", dec.Message)
		}
	}

	normalizeWorkerStatus(job)

	// Idempotent no-op check: skip status write when nothing changed.
	if !equality.Semantic.DeepEqual(&orig.Status, &job.Status) {
		desired := job.Status.DeepCopy()
		if err := updateStatusWithFallback(ctx, r.Client, orig, job, r.Recorder, func(fresh client.Object) {
			fj := fresh.(*kubeadpv1alpha1.Job)
			fj.Status.Phase = desired.Phase
			fj.Status.ObservedGeneration = fj.Generation
		}); err != nil {
			return ctrl.Result{}, fmt.Errorf("updating job status: %w", err)
		}
	}

	if isJobFinished(job.Status.Phase) {
		r.clearRunningMetaFetch(job.UID)
		return ctrl.Result{}, nil
	}

	requeue := dec.RequeueAfter
	if dec.StallRequeueAfter > 0 && (requeue == 0 || dec.StallRequeueAfter < requeue) {
		requeue = dec.StallRequeueAfter
	}
	return ctrl.Result{RequeueAfter: capNonTerminalRequeue(requeue)}, nil
}

func ensureWorkerStatus(job *kubeadpv1alpha1.Job) *kubeadpv1alpha1.WorkerJobStatus {
	if job.Status.Worker == nil {
		job.Status.Worker = &kubeadpv1alpha1.WorkerJobStatus{}
	}
	return job.Status.Worker
}

// resolveJobStallPolicy resolves the effective stall policy for a Job,
// combining (first non-nil wins per field):
//   - job.Spec.StallPolicy
//   - the Agent's merged worker config (agent.Spec.Worker merged with its
//     AgentTemplate, mirroring how the worker config is rendered)
//   - the cluster KubeadpConfig.Spec.WorkerDefaults.StallPolicy
//   - built-in defaults
func (r *JobReconciler) resolveJobStallPolicy(ctx context.Context, job *kubeadpv1alpha1.Job, agent *kubeadpv1alpha1.Agent) *ResolvedStallPolicy {
	jobLevel := job.Spec.StallPolicy

	var workerLevel *kubeadpv1alpha1.StallPolicy
	if agent != nil {
		cfg, err := ResolveAgentConfigFromTemplate(ctx, r.Client, agent)
		if err == nil && cfg.worker != nil {
			workerLevel = cfg.worker.StallPolicy
		}
	}

	var clusterLevel *kubeadpv1alpha1.StallPolicy
	sysCfg := r.getSystemConfig(ctx)
	if sysCfg.clusterConfig != nil && sysCfg.clusterConfig.Spec.WorkerDefaults != nil {
		clusterLevel = sysCfg.clusterConfig.Spec.WorkerDefaults.StallPolicy
	}

	resolved := resolveStallPolicy(jobLevel, workerLevel, clusterLevel)
	return &resolved
}

// syncStallStatus persists the stall-recovery state machine chosen by
// decideJobState and executes stall actions (kill + retry, or abort). It is a
// no-op unless the decision carries stall state (StallPhase set, StallAct, or
// StallRecovered). The persisted status.stall is what makes the machine
// survive controller restarts: attempt/phase/timers are re-read every poll,
// so a restart neither re-retries nor double-retries.
func (r *JobReconciler) syncStallStatus(
	ctx context.Context,
	job *kubeadpv1alpha1.Job,
	in JobStateInput,
	dec JobStateDecision,
	wclient *kubeadp.Client,
	logger logr.Logger,
) {
	// Recovery: worker activity cancelled the pending backoff wait.
	if dec.StallRecovered {
		stall := ensureJobStall(job)
		now := metav1.NewTime(r.now())
		stall.Phase = StallPhaseRecovered
		stall.NextActionAt = nil
		stall.LastRecoveredAt = &now
		stall.Message = dec.StallMessage
		setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
			Type:               kubeadpv1alpha1.ConditionTypeJobStalled,
			Status:             metav1.ConditionFalse,
			Reason:             "StallRecovered",
			Message:            dec.StallMessage,
			ObservedGeneration: job.Generation,
		})
		if r.Recorder != nil {
			r.Recorder.Eventf(job, nil, corev1.EventTypeNormal, "JobStallRecovered", "JobStallRecovered", "%s", dec.StallMessage)
		}
		return
	}

	// Only the stalled decision drives the machine; policy-disabled stalls
	// (dec.StallPhase == "") keep today's warning-only behaviour and never
	// create status.stall.
	if dec.Kind != JobDecisionStalled || dec.StallPhase == "" {
		return
	}

	now := r.now()
	nowMeta := metav1.NewTime(now)
	stall := ensureJobStall(job)
	prevPhase := stall.Phase

	// First entry into the wait (or a fresh stall after recovery): anchor
	// LastStalledAt so the backoff is stable across polls.
	if dec.StallPhase == StallPhaseWaiting && (prevPhase == "" || prevPhase == StallPhaseRecovered || stall.LastStalledAt == nil) {
		stall.LastStalledAt = &nowMeta
	}

	// Transition to the decision's phase/attempt/next-action.
	stall.Phase = dec.StallPhase
	stall.Attempt = dec.StallAttempt
	stall.Message = dec.StallMessage
	if dec.StallNextActionAt != nil {
		next := metav1.NewTime(*dec.StallNextActionAt)
		stall.NextActionAt = &next
	} else {
		stall.NextActionAt = nil
	}

	// Surface the stall in a dedicated condition.
	if dec.StallPhase == StallPhaseWaiting || dec.StallPhase == StallPhaseRestarting {
		setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
			Type:               kubeadpv1alpha1.ConditionTypeJobStalled,
			Status:             metav1.ConditionTrue,
			Reason:             kubeadpv1alpha1.ReasonJobStalled,
			Message:            dec.StallMessage,
			ObservedGeneration: job.Generation,
		})
	}

	if !dec.StallAct {
		// Warn once per new stall episode (the existing WorkerSyncStale event
		// is also emitted below for the stalled decision; keep both cheap by
		// only warning when the phase changed).
		if dec.StallPhase == StallPhaseWaiting && r.Recorder != nil && prevPhase != StallPhaseWaiting {
			r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "JobStalled", "JobStalled", "%s", dec.StallMessage)
		}
		return
	}

	// Abort: maxRetries exhausted. Stop the worker run (best-effort) and end
	// the Job Failed with reason JobStalled.
	if dec.StallPhase == StallPhaseAborted {
		actionCtx, cancel := context.WithTimeout(ctx, workerCallTimeout)
		if killErr := wclient.Kill(actionCtx, in.JobID); killErr != nil {
			logging.Fail(logger, logging.LevelWarn, "job-stall-abort-kill:"+job.Namespace+"/"+job.Name, "stop the worker job while aborting the stalled job", killErr,
				logging.Object("Job", job.Namespace, job.Name), logging.Action("ignored"), logging.Hint("the worker may still run the stalled process; clean it up on the agent"))
		}
		cancel()
		r.abortStalledJob(job, stall, nowMeta, dec.StallMessage)
		logger.Info("job aborted after exhausting stall retries", "attempt", dec.StallAttempt, "message", dec.StallMessage)
		return
	}

	// Stop-the-run-and-retry: kill the worker job, then retry the same job
	// with a short follow-up prompt (keeping the worktree and conversation).
	if dec.StallPhase == StallPhaseRestarting {
		actionCtx, cancel := context.WithTimeout(ctx, workerCallTimeout)
		killErr := wclient.Kill(actionCtx, in.JobID)
		cancel()
		if killErr != nil {
			logging.Fail(logger, logging.LevelWarn, "job-stall-restart-kill:"+job.Namespace+"/"+job.Name, "stop the stalled job to retry it", killErr,
				logging.Object("Job", job.Namespace, job.Name), logging.Action("retry"), logging.NextRetry(workerSyncRetryDelay))
			// Do not advance the attempt: fall back to Waiting with a short
			// re-queue so the action is retried without burning a retry.
			stall.Phase = StallPhaseWaiting
			stall.Attempt = dec.StallAttempt - 1
			stall.Message = fmt.Sprintf("Job %s stalled; failed to stop the run, will retry", in.JobID)
			next := metav1.NewTime(now.Add(workerSyncRetryDelay))
			stall.NextActionAt = &next
			if r.Recorder != nil {
				r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "ActionFailed", "JobStallRetry", "failed to stop stalled job %s: %v", in.JobID, killErr)
			}
			return
		}
		retryCtx, cancelRetry := context.WithTimeout(ctx, workerCallTimeout)
		retryErr := wclient.RetryWithOptions(retryCtx, in.JobID, StallFollowUpPrompt, kubeadp.RetryOptions{})
		cancelRetry()
		if retryErr != nil {
			if isPermanentStallRetryError(retryErr) {
				msg := fmt.Sprintf("Job %s stalled; retry failed permanently: %v", in.JobID, retryErr)
				stall.Phase = StallPhaseAborted
				stall.Message = msg
				stall.NextActionAt = nil
				r.abortStalledJob(job, stall, nowMeta, msg)
				logging.Fail(logger, logging.LevelError, "job-stall-retry-permanent:"+job.Namespace+"/"+job.Name, "retry the stalled job", retryErr,
					logging.Object("Job", job.Namespace, job.Name), logging.Int("attempt", int(dec.StallAttempt)), logging.Action("gave-up"), logging.Hint("the worker rejected the retry permanently; inspect the agent job log"))
				return
			}
			logging.Fail(logger, logging.LevelWarn, "job-stall-retry:"+job.Namespace+"/"+job.Name, "retry the stalled job", retryErr,
				logging.Object("Job", job.Namespace, job.Name), logging.Action("retry"), logging.NextRetry(workerSyncRetryDelay))
			stall.Phase = StallPhaseWaiting
			stall.Attempt = dec.StallAttempt - 1
			stall.Message = fmt.Sprintf("Job %s stalled; retry failed, will retry", in.JobID)
			next := metav1.NewTime(now.Add(workerSyncRetryDelay))
			stall.NextActionAt = &next
			if r.Recorder != nil {
				r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "ActionFailed", "JobStallRetry", "failed to retry stalled job %s: %v", in.JobID, retryErr)
			}
			return
		}
		if r.Recorder != nil {
			r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "JobStallRetry", "JobStallRetry", "%s", dec.StallMessage)
		}
		logger.Info("restarted stalled job", "jobId", in.JobID, "attempt", dec.StallAttempt)
		return
	}
}

// abortStalledJob marks a stalled Job as Failed with reason JobStalled.
func (r *JobReconciler) abortStalledJob(job *kubeadpv1alpha1.Job, stall *kubeadpv1alpha1.JobStallStatus, nowMeta metav1.Time, msg string) {
	job.Status.Phase = kubeadpv1alpha1.JobPhaseFailed
	job.Status.ObservedGeneration = job.Generation
	if job.Status.CompletionTime == nil {
		job.Status.CompletionTime = &nowMeta
	}
	stall.AbortedAt = &nowMeta
	setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
		Type:               kubeadpv1alpha1.ConditionTypeJobStalled,
		Status:             metav1.ConditionTrue,
		Reason:             kubeadpv1alpha1.ReasonJobStalled,
		Message:            msg,
		ObservedGeneration: job.Generation,
	})
	setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
		Type:               kubeadpv1alpha1.ConditionTypeSucceeded,
		Status:             metav1.ConditionFalse,
		Reason:             kubeadpv1alpha1.ReasonJobStalled,
		Message:            msg,
		ObservedGeneration: job.Generation,
	})
	if r.Recorder != nil {
		r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "JobStalledAborted", "JobStalledAborted", "%s", msg)
	}
}

// isPermanentStallRetryError reports whether a worker retry error is a 4xx
// client error (such as retry_no_conversation) that will not succeed on retry.
func isPermanentStallRetryError(err error) bool {
	var apiErr *kubeadp.APIError
	return stderrors.As(err, &apiErr) && apiErr.Status >= 400 && apiErr.Status < 500
}

// ensureJobStall returns (creating if needed) the stalled-job status stub.
func ensureJobStall(job *kubeadpv1alpha1.Job) *kubeadpv1alpha1.JobStallStatus {
	if job.Status.Stall == nil {
		job.Status.Stall = &kubeadpv1alpha1.JobStallStatus{}
	}
	return job.Status.Stall
}

// finishedJobMemoryPollMaxAge bounds how long the operator keeps polling a
// finished Job whose Hindsight memory save has not yet settled.
const finishedJobMemoryPollMaxAge = 2 * time.Hour

// isMemorySettled reports whether a job's Hindsight memory status has reached
// a terminal outcome (saved successfully with nothing waiting, or failed
// permanently with nothing waiting).
func isMemorySettled(st *kubeadpv1alpha1.HindsightMemoryStatus) bool {
	if st == nil || st.WaitingItems > 0 {
		return false
	}
	if st.LastSuccessfulSave != "" && st.LastError == "" {
		return true
	}
	if st.LastError != "" {
		return true
	}
	return false
}

// finishedJobMemoryBackoff returns a growing retry interval based on how long
// the Job has been finished: 5s (<30s), 30s (<5m), then 5m.
func finishedJobMemoryBackoff(age time.Duration) time.Duration {
	switch {
	case age < 30*time.Second:
		return 5 * time.Second
	case age < 5*time.Minute:
		return 30 * time.Second
	default:
		return 5 * time.Minute
	}
}

// earlierRequeue combines two controller results by keeping the earlier
// (smaller positive) RequeueAfter so memory polling never hides TTL cleanup.
func earlierRequeue(a, b ctrl.Result) ctrl.Result {
	switch {
	case a.RequeueAfter > 0 && b.RequeueAfter > 0:
		if b.RequeueAfter < a.RequeueAfter {
			return b
		}
		return a
	case b.RequeueAfter > 0:
		return b
	default:
		return a
	}
}

// syncFinishedJobMemory polls the worker for an already-finished Job whose
// Hindsight memory save has not yet settled. Only status.hindsightMemory is
// updated, no write occurs unless it changes, memory-off/killed jobs make no
// worker call, and polling stops once settled or past finishedJobMemoryPollMaxAge.
func (r *JobReconciler) syncFinishedJobMemory(ctx context.Context, job *kubeadpv1alpha1.Job) ctrl.Result {
	if job == nil || job.Status.JobID == "" {
		return ctrl.Result{}
	}
	if job.Status.Worker != nil && job.Status.Worker.Status == "killed" {
		return ctrl.Result{}
	}
	if job.Spec.Hindsight != nil && job.Spec.Hindsight.Enabled != nil && !*job.Spec.Hindsight.Enabled {
		return ctrl.Result{}
	}
	// If the worker never reported hindsight_memory (memory off / skipped / old
	// worker), do not poll.
	if job.Status.HindsightMemory == nil {
		return ctrl.Result{}
	}
	if isMemorySettled(job.Status.HindsightMemory) {
		return ctrl.Result{}
	}

	now := r.now()
	anchor := job.CreationTimestamp.Time
	if job.Status.CompletionTime != nil {
		anchor = job.Status.CompletionTime.Time
	}
	age := now.Sub(anchor)
	if age < 0 {
		age = 0
	}
	if age >= finishedJobMemoryPollMaxAge {
		return ctrl.Result{}
	}
	requeue := ctrl.Result{RequeueAfter: finishedJobMemoryBackoff(age)}

	agentName := jobAgentName(job)
	if agentName == "" {
		return ctrl.Result{}
	}
	agent := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: agentName, Namespace: job.Namespace}, agent); err != nil {
		return requeue
	}
	if agent.Status.URL == "" {
		return requeue
	}
	if cond := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable); cond != nil && cond.Status == metav1.ConditionFalse {
		return requeue
	}

	secret := &corev1.Secret{}
	secretKey := types.NamespacedName{Name: KubeadpSecretNameFor(agent), Namespace: job.Namespace}
	secretCtx, cancelSecret := context.WithTimeout(ctx, workerCallTimeout)
	err := r.Get(secretCtx, secretKey, secret)
	cancelSecret()
	if err != nil {
		return requeue
	}
	token := strings.TrimSpace(string(secret.Data[KubeadpAPITokenKey]))
	wclient, err := kubeadp.New(agent.Status.URL, token)
	if err != nil {
		return requeue
	}

	callCtx, cancelCall := context.WithTimeout(ctx, workerCallTimeout)
	wjob, err := wclient.Get(callCtx, job.Status.JobID)
	cancelCall()
	if err != nil || wjob == nil {
		return requeue
	}

	// Worker says nothing to save (memory off / killed).
	if wjob.HindsightMemory != nil && stringValue(wjob.HindsightMemory["state"]) == "skipped" {
		if job.Status.HindsightMemory != nil {
			orig := job.DeepCopy()
			job.Status.HindsightMemory = nil
			_ = r.Status().Patch(ctx, job, client.MergeFrom(orig))
		}
		return ctrl.Result{}
	}

	next := hindsightMemoryStatus(wjob.HindsightMemory)
	if next == nil {
		return ctrl.Result{}
	}
	if !equality.Semantic.DeepEqual(job.Status.HindsightMemory, next) {
		orig := job.DeepCopy()
		job.Status.HindsightMemory = next
		_ = r.Status().Patch(ctx, job, client.MergeFrom(orig))
	}
	if isMemorySettled(next) {
		return ctrl.Result{}
	}
	return requeue
}

func parseWorkerTimestamp(s string) *metav1.Time {
	if s == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil
	}
	mt := metav1.NewTime(t)
	return &mt
}

func normalizeWorkerStatus(job *kubeadpv1alpha1.Job) {
	if job.Status.Worker == nil {
		return
	}
	if equality.Semantic.DeepEqual(job.Status.Worker, &kubeadpv1alpha1.WorkerJobStatus{}) {
		job.Status.Worker = nil
	}
}

func parseWorkerLiveness(live *kubeadp.JobLiveness) *WorkerLiveness {
	if live == nil {
		return nil
	}
	out := &WorkerLiveness{
		PIDAlive:          live.PIDAlive,
		PIDStartTimeMatch: live.PIDStartTimeMatch,
		HasBusyChild:      live.HasBusyChild,
		ChildCount:        live.ChildCount,
	}
	if live.LastActivityAt != "" {
		if t, err := time.Parse(time.RFC3339, live.LastActivityAt); err == nil {
			out.LastActivityAt = &t
		}
	}
	return out
}

// mirrorWorkerQueuedMessages converts the worker's queue bookkeeping into the
// mirrored form; nil when empty, so the field drops out of the Job status.
func mirrorWorkerQueuedMessages(in []kubeadp.QueuedMessage) []kubeadpv1alpha1.WorkerQueuedMessage {
	if len(in) == 0 {
		return nil
	}
	out := make([]kubeadpv1alpha1.WorkerQueuedMessage, 0, len(in))
	for _, m := range in {
		out = append(out, kubeadpv1alpha1.WorkerQueuedMessage{MessageID: m.MessageID, QueuedAt: m.QueuedAt})
	}
	return out
}

// mirrorWorkerDeliveredMessages converts the worker's delivery bookkeeping
// into the mirrored form; nil when empty.
func mirrorWorkerDeliveredMessages(in []kubeadp.DeliveredMessage) []kubeadpv1alpha1.WorkerDeliveredMessage {
	if len(in) == 0 {
		return nil
	}
	out := make([]kubeadpv1alpha1.WorkerDeliveredMessage, 0, len(in))
	for _, m := range in {
		out = append(out, kubeadpv1alpha1.WorkerDeliveredMessage{Channel: m.Channel, At: m.At})
	}
	return out
}

func mirrorJobLiveness(live *kubeadp.JobLiveness) *kubeadpv1alpha1.WorkerJobLiveness {
	if live == nil {
		return nil
	}
	out := &kubeadpv1alpha1.WorkerJobLiveness{
		PIDAlive:          live.PIDAlive,
		PIDStartTimeMatch: live.PIDStartTimeMatch,
		HasBusyChild:      live.HasBusyChild,
		ChildCount:        live.ChildCount,
		Compacting:        live.Compacting,
	}
	if live.LastActivityAt != "" {
		if t, err := time.Parse(time.RFC3339, live.LastActivityAt); err == nil {
			mt := metav1.NewTime(t)
			out.LastActivityAt = &mt
		}
	}
	return out
}

func capNonTerminalRequeue(d time.Duration) time.Duration {
	if d <= 0 {
		return JobDefaultPollInterval
	}
	if d > JobMaxRequeueInterval {
		return JobMaxRequeueInterval
	}
	return d
}

// mapWorkerStatusToJobOutcome maps terminal worker job status to Job Phase and Conditions:
// done -> Completed
// failed|incomplete|quota-exhausted -> Completed with condition Succeeded=False and a CamelCase reason (Failed, Incomplete, QuotaExhausted)
// self-terminated|killed -> Completed with condition Stopped (reason SelfTerminated, Killed)
func mapWorkerStatusToJobOutcome(job *kubeadpv1alpha1.Job, status string) {
	job.Status.ObservedGeneration = job.Generation
	job.Status.Phase = kubeadpv1alpha1.JobPhaseCompleted
	if job.Status.CompletionTime == nil {
		now := metav1.Now()
		job.Status.CompletionTime = &now
	}

	switch status {
	case "done":
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeSucceeded,
			Status:  metav1.ConditionTrue,
			Reason:  "Completed",
			Message: "Job completed successfully",
		})
		setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
			Type:               kubeadpv1alpha1.ConditionTypeReady,
			Status:             metav1.ConditionTrue,
			Reason:             "Completed",
			Message:            "Job completed successfully",
			ObservedGeneration: job.Generation,
		})
	case "failed", "incomplete", "quota-exhausted":
		reason := workerStatusReason(status)
		msg := workerOutcomeMessage("Job finished with status "+status, workerReason(job))
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeSucceeded,
			Status:  metav1.ConditionFalse,
			Reason:  reason,
			Message: msg,
		})
		setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
			Type:               kubeadpv1alpha1.ConditionTypeReady,
			Status:             metav1.ConditionFalse,
			Reason:             reason,
			Message:            msg,
			ObservedGeneration: job.Generation,
		})
	case "self-terminated", "killed":
		reason := workerStatusReason(status)
		msg := workerOutcomeMessage("Job stopped with status "+status, workerReason(job))
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeStopped,
			Status:  metav1.ConditionTrue,
			Reason:  reason,
			Message: msg,
		})
		setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
			Type:               kubeadpv1alpha1.ConditionTypeReady,
			Status:             metav1.ConditionFalse,
			Reason:             reason,
			Message:            msg,
			ObservedGeneration: job.Generation,
		})
	case "lost":
		job.Status.Phase = kubeadpv1alpha1.JobPhaseFailed
		reason := workerStatusReason(status)
		msg := fmt.Sprintf("Job lost with status %s", status)
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeJobLost,
			Status:  metav1.ConditionTrue,
			Reason:  reason,
			Message: msg,
		})
		setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
			Type:               kubeadpv1alpha1.ConditionTypeReady,
			Status:             metav1.ConditionFalse,
			Reason:             reason,
			Message:            msg,
			ObservedGeneration: job.Generation,
		})
	}
}

// workerStatusReason maps a terminal worker status to a condition reason the API server accepts
// (see the Reason constants of the API). An unknown status becomes a sanitized CamelCase token rather
// than being written verbatim: a rejected status write leaves the Job Running and holding its slot.
func workerStatusReason(status string) string {
	switch status {
	case "failed":
		return kubeadpv1alpha1.ReasonJobFailed
	case "incomplete":
		return kubeadpv1alpha1.ReasonJobIncomplete
	case "quota-exhausted":
		return kubeadpv1alpha1.ReasonJobQuotaExhausted
	case "killed":
		return kubeadpv1alpha1.ReasonJobKilled
	case "self-terminated":
		return kubeadpv1alpha1.ReasonJobSelfTerminated
	case "lost":
		return kubeadpv1alpha1.ReasonJobLost
	}
	var b strings.Builder
	upper := true
	for _, r := range status {
		switch {
		case r >= 'a' && r <= 'z':
			if upper {
				r -= 'a' - 'A'
			}
			b.WriteRune(r)
			upper = false
		case (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9' && b.Len() > 0):
			b.WriteRune(r)
			upper = false
		default:
			upper = true
		}
	}
	if b.Len() == 0 {
		return "Unknown"
	}
	return b.String()
}

// workerReason returns the worker-reported termination reason for a terminal job. It stays empty
// when the worker gave no concrete reason, so the generic message is used.
func workerReason(job *kubeadpv1alpha1.Job) string {
	if job.Status.Worker == nil {
		return ""
	}
	return strings.TrimSpace(job.Status.Worker.Reason)
}

// workerOutcomeMessage builds a terminal-condition message. When a concrete worker reason is
// available it is appended (shortened) so the Job no longer only says "Job finished with status
// failed" without saying why.
func workerOutcomeMessage(base, reason string) string {
	if reason == "" {
		return base
	}
	short := reason
	if len(short) > maxConditionMessageLen {
		short = truncateUTF8(short, maxConditionMessageLen)
	}
	return base + ": " + short
}

// isTerminalJobStatus reports whether the job status is terminal.
func isTerminalJobStatus(s string) bool {
	switch s {
	case "done", "failed", "self-terminated", "incomplete", "quota-exhausted", "killed", "lost":
		return true
	}
	return false
}

// parseDiffStat parses diff stat output. It supports:
// 1. JSON payload: {"files":[{"status":"M","size":10,"path":"foo.go"},...]}
// 2. Worker text stat columns: "STATUS  SIZE  PATH" (e.g., "M  10  foo.go")
// 3. Git diff --stat summary: "3 files changed, 25 insertions(+), 5 deletions(-)"
func parseDiffStat(diff string) *kubeadpv1alpha1.DiffStat {
	trimmed := strings.TrimSpace(diff)
	if trimmed == "" {
		return nil
	}

	// 1. Try parsing JSON format
	var wrapper struct {
		Files []struct {
			Status string `json:"status"`
			Size   int64  `json:"size"`
			Path   string `json:"path"`
		} `json:"files"`
	}
	if err := json.Unmarshal([]byte(trimmed), &wrapper); err == nil && len(wrapper.Files) > 0 {
		return &kubeadpv1alpha1.DiffStat{
			Files: int32(len(wrapper.Files)),
		}
	}

	lines := strings.Split(trimmed, "\n")
	if len(lines) == 0 {
		return nil
	}

	// 2. Try git summary line on the last line (e.g. "3 files changed, 25 insertions(+), 5 deletions(-)")
	lastLine := strings.TrimSpace(lines[len(lines)-1])
	if strings.Contains(lastLine, "changed") {
		parts := strings.Split(lastLine, ",")
		var files, adds, dels int32
		for _, p := range parts {
			p = strings.TrimSpace(p)
			fields := strings.Fields(p)
			if len(fields) > 0 {
				if v, err := strconv.ParseInt(fields[0], 10, 32); err == nil {
					if strings.Contains(p, "file") {
						files = int32(v)
					} else if strings.Contains(p, "insertion") {
						adds = int32(v)
					} else if strings.Contains(p, "deletion") {
						dels = int32(v)
					}
				}
			}
		}
		if files > 0 || adds > 0 || dels > 0 {
			return &kubeadpv1alpha1.DiffStat{
				Files:     files,
				Additions: adds,
				Deletions: dels,
			}
		}
	}

	// 3. Try STATUS  SIZE  PATH format line by line
	// e.g. "M  10  path/to/file.go" or "A   5  new.txt"
	var fileCount int32
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		fields := strings.Fields(l)
		if len(fields) >= 3 {
			// fields[0] is status like "M", "A", "D", "R"
			// fields[1] is numeric size
			if _, err := strconv.ParseInt(fields[1], 10, 64); err == nil {
				fileCount++
			}
		}
	}
	if fileCount > 0 {
		return &kubeadpv1alpha1.DiffStat{
			Files: fileCount,
		}
	}

	return &kubeadpv1alpha1.DiffStat{}
}
