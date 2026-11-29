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
func (r *JobReconciler) syncWorkerJob(ctx context.Context, job *kubeopenv1alpha1.Job) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	if job.Status.JobID == "" {
		return ctrl.Result{}, nil
	}

	if job.Status.Worker == nil {
		job.Status.Worker = &kubeopenv1alpha1.WorkerJobStatus{}
	}
	jobID := job.Status.JobID
	agentName := jobAgentName(job)
	if agentName == "" {
		return ctrl.Result{}, nil
	}

	agent := &kubeopenv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: agentName, Namespace: job.Namespace}, agent); err != nil {
		logger.V(1).Info("cannot sync job: agent not found", "agent", agentName, "error", err)
		return ctrl.Result{}, nil
	}
	if agent.Status.URL == "" {
		logger.V(1).Info("cannot sync job: agent has no URL", "agent", agentName)
		return ctrl.Result{}, nil
	}

	// Fetch token
	secret := &corev1.Secret{}
	secretKey := types.NamespacedName{Name: KubeadpSecretName(agentName), Namespace: job.Namespace}
	token := ""
	if err := r.Get(ctx, secretKey, secret); err == nil {
		token = strings.TrimSpace(string(secret.Data[KubeadpAPITokenKey]))
	}

	client, err := kubeadp.New(agent.Status.URL, token)
	if err != nil {
		logger.Error(err, "invalid worker client URL", "url", agent.Status.URL)
		return ctrl.Result{}, nil
	}

	// Fetch job
	wjob, err := client.Get(ctx, jobID)
	if err != nil {
		// Check if unreachable
		if apiErr, ok := err.(*kubeadp.APIError); ok && apiErr.Status == 404 {
			// Job not found on worker -> lost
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

	// Update job status fields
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
// failed|incomplete|quota-exhausted -> Completed with condition Succeeded=False and reason = status
// self-terminated|killed -> Completed with condition Stopped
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
			Reason:  status,
			Message: fmt.Sprintf("Job finished with status %s", status),
		})
	case "self-terminated", "killed":
		meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type:    kubeopenv1alpha1.ConditionTypeStopped,
			Status:  metav1.ConditionTrue,
			Reason:  status,
			Message: fmt.Sprintf("Job stopped with status %s", status),
		})
	}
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
