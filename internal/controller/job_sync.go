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

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// syncWorkerJob polls the worker for job status while status.jobId is known,
// and updates job.Status.Worker accordingly.
// workerSyncRetryDelay is how long a Job waits before the worker sync is retried after a transient problem.
const (
	workerSyncRetryDelay = 10 * time.Second
	workerCallTimeout    = 10 * time.Second
)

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
		// Transient (informer lag, Agent being recreated): keep polling, or a finished worker job
		// would leave the Job Running (holding its slot) until something touches it.
		logger.V(1).Info("cannot sync job: agent not found, retrying", "error", err)
		return ctrl.Result{RequeueAfter: workerSyncRetryDelay}, nil
	}
	if agent.Status.URL == "" {
		logger.V(1).Info("cannot sync job: agent has no URL, retrying")
		return ctrl.Result{RequeueAfter: workerSyncRetryDelay}, nil
	}

	// Fetch token with a bounded context deadline.
	secret := &corev1.Secret{}
	secretKey := types.NamespacedName{Name: KubeadpSecretNameFor(agent), Namespace: job.Namespace}
	token := ""
	secretCtx, cancelSecret := context.WithTimeout(ctx, workerCallTimeout)
	if err := r.Get(secretCtx, secretKey, secret); err == nil {
		token = strings.TrimSpace(string(secret.Data[KubeadpAPITokenKey]))
	}
	cancelSecret()

	wclient, err := kubeadp.New(agent.Status.URL, token)
	if err != nil {
		logger.Error(err, "invalid worker client URL", "url", agent.Status.URL)
		return ctrl.Result{RequeueAfter: workerSyncRetryDelay}, nil
	}

	// Fetch job with a bounded context deadline.
	callCtx, cancelCall := context.WithTimeout(ctx, workerCallTimeout)
	wjob, err := wclient.Get(callCtx, jobID)
	cancelCall()

	now := r.now()
	nowMeta := metav1.NewTime(now)
	orig := job.DeepCopy()
	job = job.DeepCopy()

	var agentBootID string
	if agent.Status.Worker != nil {
		agentBootID = agent.Status.Worker.BootID
	}
	agentPersistence := agent.Spec.Persistence != nil && (agent.Spec.Persistence.Sessions != nil || agent.Spec.Persistence.Workspace != nil)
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

	supportsLiveness := (wjob != nil && wjob.Live != nil) || agentBootID != "" || AgentHasFeature(agent, "job.liveness")
	in := JobStateInput{
		Now:                    now,
		CurrentPhase:           job.Status.Phase,
		JobID:                  jobID,
		HasAttach:              job.Spec.Attach != nil,
		CreatedAt:              job.CreationTimestamp.Time,
		StartTime:              startTime,
		ObservedAt:             observedAt,
		ObservedBootID:         observedBootID,
		UnreachableSince:       unreachableSince,
		UnverifiedSince:        unverifiedSince,
		AgentReady:             agentReady,
		AgentSuspended:         agent.Spec.Suspend,
		AgentBootID:            agentBootID,
		AgentPersistence:       agentPersistence,
		WorkerSupportsLiveness: supportsLiveness,
	}

	if err != nil {
		var apiErr *kubeadp.APIError
		if kubeadp.IsNotFound(err) || (stderrors.As(err, &apiErr) && apiErr.Status == 404) {
			in.WorkerReachable = true
			in.WorkerNotFound = true
		} else {
			logger.V(1).Info("worker unreachable during job sync", "error", err)
			in.WorkerReachable = false
		}
	} else if wjob != nil {
		in.WorkerReachable = true
		in.WorkerStatus = wjob.Status
		in.Liveness = parseWorkerLiveness(wjob.Live)
	}

	dec := decideJobState(in)
	JobStateDecisionsTotal.WithLabelValues(string(dec.Kind)).Inc()
	logger.V(1).Info("evaluated job state", "decision", dec.Kind, "phase", dec.Phase)
	job.Status.ObservedGeneration = job.Generation

	if dec.WorkerReachable != nil {
		if *dec.WorkerReachable {
			setStatusConditionSanitized(&job.Status.Conditions, metav1.Condition{
				Type:               kubeadpv1alpha1.ConditionTypeWorkerReachable,
				Status:             metav1.ConditionTrue,
				Reason:             "WorkerReachable",
				Message:            "Worker API responded successfully",
				ObservedGeneration: job.Generation,
			})
		} else {
			errMsg := "worker unreachable"
			if err != nil {
				errMsg = err.Error()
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
			Message:            "Worker state is fresh",
			ObservedGeneration: job.Generation,
		})
	}

	if in.WorkerReachable && !in.WorkerNotFound && wjob != nil {
		w := ensureWorkerStatus(job)
		if w.ObservedAt == nil || now.Sub(w.ObservedAt.Time) >= 30*time.Second {
			w.ObservedAt = &nowMeta
		}
		if agentBootID != "" && (w.BootID == "" || dec.Kind == JobDecisionRunningVerified || dec.IsTerminal()) {
			w.BootID = agentBootID
		}
		if wjob.Live != nil {
			w.Live = mirrorJobLiveness(wjob.Live)
		}
		if wjob.Status != "" {
			w.Status = wjob.Status
		}
		if wjob.Engine != "" {
			w.Engine = wjob.Engine
		}
		if wjob.StartedAt != "" {
			if t, parseErr := time.Parse(time.RFC3339, wjob.StartedAt); parseErr == nil {
				mt := metav1.NewTime(t)
				w.StartedAt = &mt
			}
		}
		if wjob.CompletedAt != "" {
			if t, parseErr := time.Parse(time.RFC3339, wjob.CompletedAt); parseErr == nil {
				mt := metav1.NewTime(t)
				w.FinishedAt = &mt
			}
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
				Message:            "Job lost on worker",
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
					ensureWorkerStatus(job).Result = res.Response[:maxResultLen] + "... (truncated)"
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
				Message:            "Worker job reached terminal status",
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

	if dec.Kind == JobDecisionStalled && r.Recorder != nil {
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

	return ctrl.Result{RequeueAfter: capNonTerminalRequeue(dec.RequeueAfter)}, nil
}

func ensureWorkerStatus(job *kubeadpv1alpha1.Job) *kubeadpv1alpha1.WorkerJobStatus {
	if job.Status.Worker == nil {
		job.Status.Worker = &kubeadpv1alpha1.WorkerJobStatus{}
	}
	return job.Status.Worker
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
	}
	if live.LastActivityAt != "" {
		if t, err := time.Parse(time.RFC3339, live.LastActivityAt); err == nil {
			out.LastActivityAt = &t
		}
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
	case "failed", "incomplete", "quota-exhausted":
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeSucceeded,
			Status:  metav1.ConditionFalse,
			Reason:  workerStatusReason(status),
			Message: fmt.Sprintf("Job finished with status %s", status),
		})
	case "self-terminated", "killed":
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeStopped,
			Status:  metav1.ConditionTrue,
			Reason:  workerStatusReason(status),
			Message: fmt.Sprintf("Job stopped with status %s", status),
		})
	case "lost":
		job.Status.Phase = kubeadpv1alpha1.JobPhaseFailed
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type:    kubeadpv1alpha1.ConditionTypeJobLost,
			Status:  metav1.ConditionTrue,
			Reason:  workerStatusReason(status),
			Message: fmt.Sprintf("Job lost on worker with status %s", status),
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
