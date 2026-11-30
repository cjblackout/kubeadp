// Copyright Contributors to the KubeOpenCode project

package controller

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
	"github.com/kubeopencode/kubeopencode/internal/kubeadp"
)

// syncWorkerJob polls the worker for job status while status.jobId is known,
// and updates job.Status.Worker accordingly.
// workerSyncRetryDelay is how long a Job waits before the worker sync is retried after a transient problem.
const workerSyncRetryDelay = 10 * time.Second

func (r *JobReconciler) syncWorkerJob(ctx context.Context, job *kubeopenv1alpha1.Job) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	if job.Status.JobID == "" {
		return ctrl.Result{}, nil
	}

	jobID := job.Status.JobID
	agentName := jobAgentName(job)
	if agentName == "" {
		return ctrl.Result{}, nil
	}

	agent := &kubeopenv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: agentName, Namespace: job.Namespace}, agent); err != nil {
		// Transient (informer lag, Agent being recreated): keep polling, or a finished worker job
		// would leave the Job Running (holding its slot) until something touches it.
		logger.V(1).Info("cannot sync job: agent not found, retrying", "agent", agentName, "error", err)
		return ctrl.Result{RequeueAfter: workerSyncRetryDelay}, nil
	}
	if agent.Status.URL == "" {
		logger.V(1).Info("cannot sync job: agent has no URL, retrying", "agent", agentName)
		return ctrl.Result{RequeueAfter: workerSyncRetryDelay}, nil
	}

	// Fetch token
	secret := &corev1.Secret{}
	secretKey := types.NamespacedName{Name: KubeadpSecretNameFor(agent), Namespace: job.Namespace}
	token := ""
	if err := r.Get(ctx, secretKey, secret); err == nil {
		token = strings.TrimSpace(string(secret.Data[KubeadpAPITokenKey]))
	}

	client, err := kubeadp.New(agent.Status.URL, token)
	if err != nil {
		logger.Error(err, "invalid worker client URL", "url", agent.Status.URL)
		return ctrl.Result{RequeueAfter: workerSyncRetryDelay}, nil
	}

	// Fetch job
	wjob, err := client.Get(ctx, jobID)
	if err != nil {
		// Check if unreachable
		if apiErr, ok := err.(*kubeadp.APIError); ok && apiErr.Status == 404 {
			// Job not found on worker -> lost
			if job.Status.Worker == nil {
				job.Status.Worker = &kubeopenv1alpha1.WorkerJobStatus{}
			}
			job.Status.Worker.Status = "lost"
			job.Status.Phase = kubeopenv1alpha1.JobPhaseFailed
			now := metav1.Now()
			if job.Status.CompletionTime == nil {
				job.Status.CompletionTime = &now
			}
			meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
				Type:    kubeopenv1alpha1.ReasonJobLost,
				Status:  metav1.ConditionTrue,
				Reason:  kubeopenv1alpha1.ReasonJobLost,
				Message: fmt.Sprintf("job %s was lost on worker", jobID),
			})
			_ = r.Status().Update(ctx, job)
			return ctrl.Result{}, nil
		}

		// Failure to reach worker sets WorkerReachable=False, never fails the Job
		logger.V(1).Info("worker unreachable during job sync", "error", err)
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type:    kubeopenv1alpha1.ConditionTypeWorkerReachable,
			Status:  metav1.ConditionFalse,
			Reason:  "WorkerUnreachable",
			Message: err.Error(),
		})
		_ = r.Status().Update(ctx, job)
		return ctrl.Result{RequeueAfter: 10 * time.Second}, nil
	}

	// Worker is reachable
	meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
		Type:    kubeopenv1alpha1.ConditionTypeWorkerReachable,
		Status:  metav1.ConditionTrue,
		Reason:  "WorkerReachable",
		Message: "Worker API responded successfully",
	})

	// Update job status fields (the worker is known from here on: only now is a status written)
	if job.Status.Worker == nil {
		job.Status.Worker = &kubeopenv1alpha1.WorkerJobStatus{}
	}
	job.Status.Worker.Status = wjob.Status
	if wjob.Engine != "" {
		job.Status.Worker.Engine = wjob.Engine
	}
	if wjob.StartedAt != "" {
		if t, err := time.Parse(time.RFC3339, wjob.StartedAt); err == nil {
			mt := metav1.NewTime(t)
			job.Status.Worker.StartedAt = &mt
		}
	}
	if wjob.CompletedAt != "" {
		if t, err := time.Parse(time.RFC3339, wjob.CompletedAt); err == nil {
			mt := metav1.NewTime(t)
			job.Status.Worker.FinishedAt = &mt
		}
	}

	// Query todo and permissions while running if supported
	if wjob.Status == "running" {
		if todoList, err := client.Todo(ctx, jobID); err == nil {
			var items []kubeopenv1alpha1.TodoItemStatus
			for _, item := range todoList {
				items = append(items, kubeopenv1alpha1.TodoItemStatus{
					Content: item.Content,
					Status:  item.Status,
				})
			}
			job.Status.Worker.Todo = items
		}
		if perms, err := client.Permissions(ctx, jobID); err == nil {
			job.Status.Worker.PendingPermissions = int32(len(perms))
		}
	}

	// Terminal states handling
	if isTerminalJobStatus(wjob.Status) {
		// Read result
		if res, err := client.Result(ctx, jobID); err == nil {
			if res.Response != "" {
				const maxResultLen = 4096
				if len(res.Response) > maxResultLen {
					job.Status.Worker.Result = res.Response[:maxResultLen] + "... (truncated)"
				} else {
					job.Status.Worker.Result = res.Response
				}
			}
			if res.Usage != nil {
				usage := &kubeopenv1alpha1.TokenUsage{
					Input:     res.Usage.InputTokens,
					Output:    res.Usage.OutputTokens,
					Reasoning: res.Usage.ReasoningTokens,
					Cache:     res.Usage.CacheTokens,
				}
				costStr := fmt.Sprintf("%.6f", res.Usage.Cost)
				job.Status.Worker.Usage = usage
				job.Status.Worker.Cost = costStr
				if job.Status.Session == nil {
					job.Status.Session = &kubeopenv1alpha1.SessionInfo{}
				}
				job.Status.Session.Summary = &kubeopenv1alpha1.SessionSummary{
					Cost:       costStr,
					TokenUsage: usage,
				}
			}
		}

		// Read diff stat
		if diffStr, err := client.Diff(ctx, jobID, true); err == nil && diffStr != "" {
			job.Status.Worker.Diff = parseDiffStat(diffStr)
		}

		// Map to Phase and Conditions per M1 specification
		mapWorkerStatusToJobOutcome(job, wjob.Status)

		if err := r.Status().Update(ctx, job); err != nil {
			// If not found in cluster, don't fail reconcile
			if errors.IsNotFound(err) {
				return ctrl.Result{}, nil
			}
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	if err := r.Status().Update(ctx, job); err != nil {
		return ctrl.Result{}, err
	}

	// Poll every 5s while running
	return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
}

// mapWorkerStatusToJobOutcome maps terminal worker job status to Job Phase and Conditions:
// done -> Completed
// failed|incomplete|quota-exhausted -> Completed with condition Succeeded=False and a CamelCase reason (Failed, Incomplete, QuotaExhausted)
// self-terminated|killed -> Completed with condition Stopped (reason SelfTerminated, Killed)
func mapWorkerStatusToJobOutcome(job *kubeopenv1alpha1.Job, status string) {
	job.Status.ObservedGeneration = job.Generation
	job.Status.Phase = kubeopenv1alpha1.JobPhaseCompleted
	if job.Status.CompletionTime == nil {
		now := metav1.Now()
		job.Status.CompletionTime = &now
	}

	switch status {
	case "done":
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type:    kubeopenv1alpha1.ConditionTypeSucceeded,
			Status:  metav1.ConditionTrue,
			Reason:  "Completed",
			Message: "Job completed successfully",
		})
	case "failed", "incomplete", "quota-exhausted":
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type:    kubeopenv1alpha1.ConditionTypeSucceeded,
			Status:  metav1.ConditionFalse,
			Reason:  workerStatusReason(status),
			Message: fmt.Sprintf("Job finished with status %s", status),
		})
	case "self-terminated", "killed":
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type:    kubeopenv1alpha1.ConditionTypeStopped,
			Status:  metav1.ConditionTrue,
			Reason:  workerStatusReason(status),
			Message: fmt.Sprintf("Job stopped with status %s", status),
		})
	}
}

// workerStatusReason maps a terminal worker status to a condition reason the API server accepts
// (see the Reason constants of the API). An unknown status becomes a sanitized CamelCase token rather
// than being written verbatim: a rejected status write leaves the Job Running and holding its slot.
func workerStatusReason(status string) string {
	switch status {
	case "failed":
		return kubeopenv1alpha1.ReasonJobFailed
	case "incomplete":
		return kubeopenv1alpha1.ReasonJobIncomplete
	case "quota-exhausted":
		return kubeopenv1alpha1.ReasonJobQuotaExhausted
	case "killed":
		return kubeopenv1alpha1.ReasonJobKilled
	case "self-terminated":
		return kubeopenv1alpha1.ReasonJobSelfTerminated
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

// parseDiffStat parses summary line of git diff --stat (e.g., "3 files changed, 25 insertions(+), 5 deletions(-)")
func parseDiffStat(diff string) *kubeopenv1alpha1.DiffStat {
	lines := strings.Split(strings.TrimSpace(diff), "\n")
	if len(lines) == 0 {
		return nil
	}
	lastLine := strings.TrimSpace(lines[len(lines)-1])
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

	return &kubeopenv1alpha1.DiffStat{
		Files:     files,
		Additions: adds,
		Deletions: dels,
	}
}
