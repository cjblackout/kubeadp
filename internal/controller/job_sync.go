package controller

import (
	"context"
	"encoding/json"
	stderrors "errors"
	"fmt"
	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/logging"
	"github.com/go-logr/logr"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log"
	"strconv"
	"strings"
	"time"
)

const (
	workerSyncRetryDelay = 10 * time.Second
	workerCallTimeout    = 10 * time.Second
)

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
func setCond(job *kubeadpv1alpha1.Job, typ string, status metav1.ConditionStatus, reason, msg string) {
	setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
		Type:               typ,
		Status:             status,
		Reason:             reason,
		Message:            msg,
		ObservedGeneration: job.Generation,
	})
}
func (r *JobReconciler) writeJobStatus(ctx context.Context, job *kubeadpv1alpha1.Job) (ctrl.Result, error) {
	res, err := r.writeStatus(ctx, job, "update job status")
	if errors.IsNotFound(err) {
		return ctrl.Result{}, nil
	}
	return res, err
}
func (r *JobReconciler) workerClient(ctx context.Context, agent *kubeadpv1alpha1.Agent, ns string) (*kubeadp.Client, error) {
	secret := &corev1.Secret{}
	secretKey := types.NamespacedName{Name: KubeadpSecretNameFor(agent), Namespace: ns}
	secretCtx, cancel := context.WithTimeout(ctx, workerCallTimeout)
	err := r.Get(secretCtx, secretKey, secret)
	cancel()
	if err != nil {
		return nil, err
	}
	token := strings.TrimSpace(string(secret.Data[KubeadpAPITokenKey]))
	return kubeadp.New(agent.Status.URL, token)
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
		availCond := meta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeAgentAvailable)
		var missingSince time.Time
		if availCond != nil && availCond.Status == metav1.ConditionFalse {
			missingSince = availCond.LastTransitionTime.Time
		} else {
			missingSince = r.now()
			setCond(job, kubeadpv1alpha1.ConditionTypeAgentAvailable, metav1.ConditionFalse, kubeadpv1alpha1.ReasonAgentNotFound, "Referenced Agent not found")
		}
		missing := r.now().Sub(missingSince)
		if missing < 0 {
			missing = 0
		}
		if missing > JobUnreachableGrace {
			job.Status.Phase = kubeadpv1alpha1.JobPhaseFailed
			if job.Status.CompletionTime == nil {
				nowMeta := metav1.NewTime(r.now())
				job.Status.CompletionTime = &nowMeta
			}
			ensureWorkerStatus(job).Status = "lost"
			setCond(job, kubeadpv1alpha1.ConditionTypeReady, metav1.ConditionFalse, kubeadpv1alpha1.ReasonAgentNotFound, "Referenced Agent was not found; refusing to retry")
			normalizeWorkerStatus(job)
			if _, err := r.writeStatus(ctx, job, "fail the Job for a missing Agent"); err != nil {
				return ctrl.Result{}, err
			}
			r.clearRunningMetaFetch(job.UID)
			return ctrl.Result{}, nil
		}
		setCond(job, kubeadpv1alpha1.ConditionTypeReady, metav1.ConditionFalse, kubeadpv1alpha1.ReasonAgentNotFound, "Referenced Agent not found; the Job will fail if it stays missing")
		r.writeStatus(ctx, job, "persist the missing-agent condition")
		logging.Log(logger, logging.LevelInfo, "sync the job", nil, logging.Object("Job", job.Namespace, job.Name),
			logging.Str("reason", "agent not found"), logging.Action("retry"), logging.NextRetry(workerSyncRetryDelay))
		return ctrl.Result{RequeueAfter: workerSyncRetryDelay}, nil
	}
	if c := meta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeAgentAvailable); c == nil || c.Status != metav1.ConditionTrue {
		setCond(job, kubeadpv1alpha1.ConditionTypeAgentAvailable, metav1.ConditionTrue, "AgentAvailable", "Referenced Agent is present")
	}
	if agent.Status.URL == "" {
		logging.Log(logger, logging.LevelInfo, "sync the job", nil, logging.Object("Job", job.Namespace, job.Name),
			logging.Str("reason", "the agent has no worker URL"), logging.Action("retry"), logging.NextRetry(workerSyncRetryDelay))
		return ctrl.Result{RequeueAfter: workerSyncRetryDelay}, nil
	}
	wclient, err := r.workerClient(ctx, agent, job.Namespace)
	if err != nil {
		if errors.IsNotFound(err) {
			logging.Log(logger, logging.LevelInfo, "read the worker token secret", err, logging.Object("Job", job.Namespace, job.Name),
				logging.Str("secret", KubeadpSecretNameFor(agent)), logging.Action("retry"), logging.NextRetry(workerSyncRetryDelay))
			return ctrl.Result{RequeueAfter: workerSyncRetryDelay}, nil
		}
		return ctrl.Result{}, fmt.Errorf("reading worker token secret %s: %w", KubeadpSecretNameFor(agent), err)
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
		unreachableSince = &cond.LastTransitionTime.Time
	}
	if cond := meta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerSyncStale); cond != nil && cond.Status == metav1.ConditionTrue {
		unverifiedSince = &cond.LastTransitionTime.Time
	}
	var wjob *kubeadp.Job
	agentWorkerReachable := true
	if cond := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable); cond != nil {
		agentWorkerReachable = cond.Status == metav1.ConditionTrue
		if !agentWorkerReachable {
			unreachableSince = &cond.LastTransitionTime.Time
			logger.V(1).Info("agent reports worker unreachable; deferring to worker_sync")
		}
	}
	if agentWorkerReachable {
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
			setCond(job, kubeadpv1alpha1.ConditionTypeWorkerReachable, metav1.ConditionTrue, "WorkerReachable", "The agent API responded successfully")
		} else {
			errMsg := "worker unreachable"
			if err != nil {
				errMsg = err.Error()
			} else if !agentWorkerReachable {
				errMsg = "agent reports worker unreachable (WorkerReachable condition)"
			}
			setCond(job, kubeadpv1alpha1.ConditionTypeWorkerReachable, metav1.ConditionFalse, kubeadpv1alpha1.ReasonWorkerUnreachable, errMsg)
		}
	}
	if dec.SyncStale || dec.Kind == JobDecisionStalled {
		reason := kubeadpv1alpha1.ReasonWorkerSyncStale
		if dec.Kind == JobDecisionStalled {
			reason = "JobStalled"
		} else if dec.Unverified {
			reason = kubeadpv1alpha1.ReasonLivenessUnverified
		}
		setCond(job, kubeadpv1alpha1.ConditionTypeWorkerSyncStale, metav1.ConditionTrue, reason, dec.Message)
	} else {
		setCond(job, kubeadpv1alpha1.ConditionTypeWorkerSyncStale, metav1.ConditionFalse, kubeadpv1alpha1.ReasonWorkerSyncFresh, "The agent state is fresh")
	}
	r.syncStallStatus(ctx, job, in, dec, wclient, logger)
	if in.WorkerReachable && !in.WorkerNotFound && wjob != nil {
		w := ensureWorkerStatus(job)
		if w.ObservedAt == nil || now.Sub(w.ObservedAt.Time) >= 30*time.Second {
			w.ObservedAt = &nowMeta
		}
		if agentBootID != "" && (w.BootID == "" || dec.Kind == JobDecisionRunningVerified || dec.Kind == JobDecisionPaused || dec.Kind == JobDecisionInterrupted || dec.Kind == JobDecisionWaitingCreds || dec.IsTerminal()) {
			w.BootID = agentBootID
		}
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
		w.Reason = wjob.Reason
		w.QueuedMessages = mirrorWorkerQueuedMessages(wjob.QueuedMessages)
		w.DeliveredMessages = mirrorWorkerDeliveredMessages(wjob.DeliveredMessages)
		job.Status.HindsightMemory = hindsightMemoryStatus(wjob.HindsightMemory)
		if bank := stringValue(wjob.HindsightMemory["bank"]); bank != "" {
			job.Status.HindsightBank = bank
		}
		workerStarted := parseWorkerTimestamp(wjob.StartedAt)
		newRun := workerStarted != nil && (w.StartedAt == nil || !workerStarted.Time.Equal(w.StartedAt.Time))
		if isTerminalJobStatus(wjob.Status) || newRun {
			w.FinishedAt = parseWorkerTimestamp(wjob.FinishedAt)
			if wjob.ElapsedSeconds > 0 {
				w.ElapsedSeconds = wjob.ElapsedSeconds
			} else {
				w.ElapsedSeconds = 0
			}
		} else if wjob.FinishedAt != "" {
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
		if completed := parseWorkerTimestamp(wjob.CompletedAt); completed != nil {
			w.FinishedAt = completed
		}
		switch {
		case wjob.Status == workerStatusInterrupted:
			setCond(job, kubeadpv1alpha1.ConditionTypeReady, metav1.ConditionFalse, kubeadpv1alpha1.ReasonJobInterrupted, "The job's running turn was interrupted; it waits for a message or a retry")
		case wjob.Status == workerStatusPaused:
			setCond(job, kubeadpv1alpha1.ConditionTypeReady, metav1.ConditionFalse, kubeadpv1alpha1.ReasonJobPaused, "The job is paused; resume it to continue (held messages are kept)")
		case wjob.Status == "running":
			setCond(job, kubeadpv1alpha1.ConditionTypeReady, metav1.ConditionTrue, reasonWorkerJobStarted, "The job runs on the worker")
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
		setCond(job, kubeadpv1alpha1.ConditionTypeJobLost, metav1.ConditionTrue, kubeadpv1alpha1.ReasonJobLost, dec.Message)
		if !wasLost && r.Recorder != nil {
			r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "JobLost", "JobLost", "%s", dec.Message)
		}
		normalizeWorkerStatus(job)
		res, err := r.writeJobStatus(ctx, job)
		if err != nil {
			return ctrl.Result{}, fmt.Errorf("updating lost job status: %w", err)
		}
		r.clearRunningMetaFetch(job.UID)
		return res, nil
	}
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
	if dec.IsTerminal() && wjob != nil {
		r.clearRunningMetaFetch(job.UID)
		termCtx, cancelTerm := context.WithTimeout(ctx, workerCallTimeout)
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
		if diffStr, err := wclient.Diff(termCtx, jobID, true); err == nil && diffStr != "" {
			if parsed := parseDiffStat(diffStr); parsed != nil {
				ensureWorkerStatus(job).Diff = parsed
			}
		}
		cancelTerm()
		mapWorkerStatusToJobOutcome(job, dec.WorkerStatus)
		normalizeWorkerStatus(job)
		if res, err := r.writeJobStatus(ctx, job); err != nil {
			return ctrl.Result{}, fmt.Errorf("updating terminal job status: %w", err)
		} else {
			return res, nil
		}
	}
	if dec.Kind == JobDecisionStalled && dec.StallPhase == "" && r.Recorder != nil {
		prev := meta.FindStatusCondition(orig.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerSyncStale)
		if prev == nil || prev.Reason != "JobStalled" {
			r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "JobStalled", "JobStalled", "%s", dec.Message)
		}
	}
	normalizeWorkerStatus(job)
	if !equality.Semantic.DeepEqual(&orig.Status, &job.Status) {
		if _, err := r.writeStatus(ctx, job, "update job status"); err != nil {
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
func (r *JobReconciler) syncStallStatus(
	ctx context.Context,
	job *kubeadpv1alpha1.Job,
	in JobStateInput,
	dec JobStateDecision,
	wclient *kubeadp.Client,
	logger logr.Logger,
) {
	if dec.StallRecovered {
		stall := ensureJobStall(job)
		now := metav1.NewTime(r.now())
		stall.Phase = StallPhaseRecovered
		stall.NextActionAt = nil
		stall.LastRecoveredAt = &now
		stall.Message = dec.StallMessage
		setCond(job, kubeadpv1alpha1.ConditionTypeJobStalled, metav1.ConditionFalse, "StallRecovered", dec.StallMessage)
		if r.Recorder != nil {
			r.Recorder.Eventf(job, nil, corev1.EventTypeNormal, "JobStallRecovered", "JobStallRecovered", "%s", dec.StallMessage)
		}
		return
	}
	if dec.Kind != JobDecisionStalled || dec.StallPhase == "" {
		return
	}
	now := r.now()
	nowMeta := metav1.NewTime(now)
	stall := ensureJobStall(job)
	prevPhase := stall.Phase
	if dec.StallPhase == StallPhaseWaiting && (prevPhase == "" || prevPhase == StallPhaseRecovered || stall.LastStalledAt == nil) {
		stall.LastStalledAt = &nowMeta
	}
	stall.Phase = dec.StallPhase
	stall.Attempt = dec.StallAttempt
	stall.Message = dec.StallMessage
	if dec.StallNextActionAt != nil {
		next := metav1.NewTime(*dec.StallNextActionAt)
		stall.NextActionAt = &next
	} else {
		stall.NextActionAt = nil
	}
	if dec.StallPhase == StallPhaseWaiting || dec.StallPhase == StallPhaseRestarting {
		setCond(job, kubeadpv1alpha1.ConditionTypeJobStalled, metav1.ConditionTrue, kubeadpv1alpha1.ReasonJobStalled, dec.StallMessage)
	}
	if !dec.StallAct {
		if dec.StallPhase == StallPhaseWaiting && r.Recorder != nil && prevPhase != StallPhaseWaiting {
			r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "JobStalled", "JobStalled", "%s", dec.StallMessage)
		}
		return
	}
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
	if dec.StallPhase == StallPhaseRestarting {
		actionCtx, cancel := context.WithTimeout(ctx, workerCallTimeout)
		killErr := wclient.Kill(actionCtx, in.JobID)
		cancel()
		if killErr != nil {
			logging.Fail(logger, logging.LevelWarn, "job-stall-restart-kill:"+job.Namespace+"/"+job.Name, "stop the stalled job to retry it", killErr,
				logging.Object("Job", job.Namespace, job.Name), logging.Action("retry"), logging.NextRetry(workerSyncRetryDelay))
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
func (r *JobReconciler) abortStalledJob(job *kubeadpv1alpha1.Job, stall *kubeadpv1alpha1.JobStallStatus, nowMeta metav1.Time, msg string) {
	job.Status.Phase = kubeadpv1alpha1.JobPhaseFailed
	job.Status.ObservedGeneration = job.Generation
	if job.Status.CompletionTime == nil {
		job.Status.CompletionTime = &nowMeta
	}
	stall.AbortedAt = &nowMeta
	setCond(job, kubeadpv1alpha1.ConditionTypeJobStalled, metav1.ConditionTrue, kubeadpv1alpha1.ReasonJobStalled, msg)
	setCond(job, kubeadpv1alpha1.ConditionTypeSucceeded, metav1.ConditionFalse, kubeadpv1alpha1.ReasonJobStalled, msg)
	if r.Recorder != nil {
		r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "JobStalledAborted", "JobStalledAborted", "%s", msg)
	}
}
func isPermanentStallRetryError(err error) bool {
	var apiErr *kubeadp.APIError
	return stderrors.As(err, &apiErr) && apiErr.Status >= 400 && apiErr.Status < 500
}
func ensureJobStall(job *kubeadpv1alpha1.Job) *kubeadpv1alpha1.JobStallStatus {
	if job.Status.Stall == nil {
		job.Status.Stall = &kubeadpv1alpha1.JobStallStatus{}
	}
	return job.Status.Stall
}

const finishedJobMemoryPollMaxAge = 2 * time.Hour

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
func (r *JobReconciler) syncFinishedJobMemory(ctx context.Context, job *kubeadpv1alpha1.Job) ctrl.Result {
	if job == nil || job.Status.JobID == "" || (job.Status.Worker != nil && job.Status.Worker.Status == "killed") {
		return ctrl.Result{}
	}
	if (job.Spec.Hindsight != nil && job.Spec.Hindsight.Enabled != nil && !*job.Spec.Hindsight.Enabled) || job.Status.HindsightMemory == nil || isMemorySettled(job.Status.HindsightMemory) {
		return ctrl.Result{}
	}
	now := r.now()
	age := now.Sub(job.CreationTimestamp.Time)
	if job.Status.CompletionTime != nil {
		age = now.Sub(job.Status.CompletionTime.Time)
	}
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
	wclient, err := r.workerClient(ctx, agent, job.Namespace)
	if err != nil {
		return requeue
	}
	callCtx, cancelCall := context.WithTimeout(ctx, workerCallTimeout)
	wjob, err := wclient.Get(callCtx, job.Status.JobID)
	cancelCall()
	if err != nil || wjob == nil {
		return requeue
	}
	if wjob.HindsightMemory != nil && stringValue(wjob.HindsightMemory["state"]) == "skipped" {
		if job.Status.HindsightMemory != nil {
			job.Status.HindsightMemory = nil
			_, _ = r.writeJobStatus(ctx, job)
		}
		return ctrl.Result{}
	}
	next := hindsightMemoryStatus(wjob.HindsightMemory)
	if next == nil {
		return ctrl.Result{}
	}
	if !equality.Semantic.DeepEqual(job.Status.HindsightMemory, next) {
		job.Status.HindsightMemory = next
		_, _ = r.writeJobStatus(ctx, job)
	}
	if isMemorySettled(next) {
		return ctrl.Result{}
	}
	return requeue
}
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
func normalizeWorkerStatus(job *kubeadpv1alpha1.Job) {
	if job.Status.Worker == nil {
		return
	}
	if equality.Semantic.DeepEqual(job.Status.Worker, &kubeadpv1alpha1.WorkerJobStatus{}) {
		job.Status.Worker = nil
	}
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
		setCond(job, kubeadpv1alpha1.ConditionTypeReady, metav1.ConditionTrue, "Completed", "Job completed successfully")
	case "failed", "incomplete", "quota-exhausted":
		reason := workerStatusReason(status)
		msg := workerOutcomeMessage("Job finished with status "+status, workerReason(job))
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeSucceeded,
			Status:  metav1.ConditionFalse,
			Reason:  reason,
			Message: msg,
		})
		setCond(job, kubeadpv1alpha1.ConditionTypeReady, metav1.ConditionFalse, reason, msg)
	case "self-terminated", "killed":
		reason := workerStatusReason(status)
		msg := workerOutcomeMessage("Job stopped with status "+status, workerReason(job))
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeStopped,
			Status:  metav1.ConditionTrue,
			Reason:  reason,
			Message: msg,
		})
		setCond(job, kubeadpv1alpha1.ConditionTypeReady, metav1.ConditionFalse, reason, msg)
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
		setCond(job, kubeadpv1alpha1.ConditionTypeReady, metav1.ConditionFalse, reason, msg)
	}
}
func workerStatusReason(status string) string {
	if r, ok := map[string]string{
		"failed":          kubeadpv1alpha1.ReasonJobFailed,
		"incomplete":      kubeadpv1alpha1.ReasonJobIncomplete,
		"quota-exhausted": kubeadpv1alpha1.ReasonJobQuotaExhausted,
		"killed":          kubeadpv1alpha1.ReasonJobKilled,
		"self-terminated": kubeadpv1alpha1.ReasonJobSelfTerminated,
		"lost":            kubeadpv1alpha1.ReasonJobLost,
	}[status]; ok {
		return r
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
func workerReason(job *kubeadpv1alpha1.Job) string {
	if job.Status.Worker == nil {
		return ""
	}
	return strings.TrimSpace(job.Status.Worker.Reason)
}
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
func isTerminalJobStatus(s string) bool {
	switch s {
	case "done", "failed", "self-terminated", "incomplete", "quota-exhausted", "killed", "lost":
		return true
	}
	return false
}
func parseDiffStat(diff string) *kubeadpv1alpha1.DiffStat {
	trimmed := strings.TrimSpace(diff)
	if trimmed == "" {
		return nil
	}
	var wrapper struct {
		Files []struct {
			Status string `json:"status"`
			Size   int64  `json:"size"`
			Path   string `json:"path"`
		} `json:"files"`
	}
	if err := json.Unmarshal([]byte(trimmed), &wrapper); err == nil && len(wrapper.Files) > 0 {
		return &kubeadpv1alpha1.DiffStat{Files: int32(len(wrapper.Files))}
	}
	lines := strings.Split(trimmed, "\n")
	if len(lines) == 0 {
		return nil
	}
	lastLine := strings.TrimSpace(lines[len(lines)-1])
	if strings.Contains(lastLine, "changed") {
		var files, adds, dels int32
		for _, p := range strings.Split(lastLine, ",") {
			p = strings.TrimSpace(p)
			fields := strings.Fields(p)
			if len(fields) > 0 {
				if v, err := strconv.ParseInt(fields[0], 10, 32); err == nil {
					switch {
					case strings.Contains(p, "file"):
						files = int32(v)
					case strings.Contains(p, "insertion"):
						adds = int32(v)
					case strings.Contains(p, "deletion"):
						dels = int32(v)
					}
				}
			}
		}
		if files > 0 || adds > 0 || dels > 0 {
			return &kubeadpv1alpha1.DiffStat{Files: files, Additions: adds, Deletions: dels}
		}
	}
	var fileCount int32
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		fields := strings.Fields(l)
		if len(fields) >= 3 {
			if _, err := strconv.ParseInt(fields[1], 10, 64); err == nil {
				fileCount++
			}
		}
	}
	if fileCount > 0 {
		return &kubeadpv1alpha1.DiffStat{Files: fileCount}
	}
	return &kubeadpv1alpha1.DiffStat{}
}
