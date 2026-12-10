// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

const directSubmitTimeout = 15 * time.Second

// buildStartRequest constructs the worker StartRequest for an agentRef Job,
// using the Job UID as the idempotency key so timed-out submits can be retried
// safely without starting duplicate worker jobs.
func buildStartRequest(job *kubeadpv1alpha1.Job, cfg agentConfig) kubeadp.StartRequest {
	engine := "opencode"
	if cfg.engine != nil && *cfg.engine != "" {
		engine = string(*cfg.engine)
	} else if cfg.worker != nil && cfg.worker.DefaultEngine != nil && *cfg.worker.DefaultEngine != "" {
		engine = string(*cfg.worker.DefaultEngine)
	}

	model := job.Spec.Model
	if model == "" {
		model = strings.TrimSpace(job.Annotations[JobModelAnnotation])
	}

	var prompt string
	if job.Spec.Description != nil {
		prompt = *job.Spec.Description
	}

	req := kubeadp.StartRequest{
		Project:        jobProject(job, cfg.workspaceDir, nil),
		Prompt:         prompt,
		IdempotencyKey: string(job.UID),
		GitRef:         job.Spec.GitRef,
		Model:          model,
		Effort:         job.Spec.Effort,
		AddDirs:        job.Spec.AddDirs,
		Proxy:          job.Spec.Proxy,
		JobsetID:       job.Spec.Jobset,
		FromWorktree:   job.Spec.FromWorktree,
		Engine:         engine,
	}
	if job.Spec.FromPatch != nil && job.Spec.FromPatch.Text != "" {
		req.FromPatchContent = job.Spec.FromPatch.Text
	}

	if job.Spec.Sandbox != nil {
		req.Sandbox = *job.Spec.Sandbox
	}
	if job.Spec.Plan != nil {
		req.Plan = *job.Spec.Plan
	}
	if job.Spec.PrintTimeout != nil && job.Spec.PrintTimeout.Duration > 0 {
		req.PrintTimeout = job.Spec.PrintTimeout.Duration.String()
	}
	if job.Spec.MaxRuntime != nil && job.Spec.MaxRuntime.Duration > 0 {
		req.MaxRuntime = job.Spec.MaxRuntime.Duration.String()
	}
	if job.Spec.Hindsight != nil {
		if job.Spec.Hindsight.Enabled != nil {
			if *job.Spec.Hindsight.Enabled {
				req.Hindsight = "on"
			} else {
				req.Hindsight = "off"
			}
		}
		if job.Spec.Hindsight.Bank != "" {
			req.HindsightBank = job.Spec.Hindsight.Bank
		} else if job.Status.HindsightBank != "" {
			req.HindsightBank = job.Status.HindsightBank
		}
		req.HindsightQuery = job.Spec.Hindsight.Query
	} else if job.Status.HindsightBank != "" {
		req.HindsightBank = job.Status.HindsightBank
	}

	return req
}

// submitJobToWorker submits an agentRef Job directly to the Agent's worker API
// without creating a submit Pod. Uses a bounded timeout and Job UID idempotency.
func (r *JobReconciler) submitJobToWorker(
	ctx context.Context,
	job *kubeadpv1alpha1.Job,
	cfg agentConfig,
) (ctrl.Result, error) {
	logger := log.FromContext(ctx)

	if job.Status.JobID != "" {
		return ctrl.Result{}, nil
	}

	wclient, err := r.workerClientForJob(ctx, job)
	if err != nil {
		logger.V(1).Info("worker client not ready for direct submit, requeuing", "error", err)
		return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
	}

	req := buildStartRequest(job, cfg)
	submitCtx, cancel := context.WithTimeout(ctx, directSubmitTimeout)
	defer cancel()

	started, err := wclient.Start(submitCtx, req)
	if err != nil {
		logger.Info("direct worker submit failed or timed out, will retry idempotently", "error", err)
		return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
	}

	job.Status.JobID = started.JobID
	job.Status.Phase = kubeadpv1alpha1.JobPhaseRunning
	job.Status.ObservedGeneration = job.Generation
	if job.Status.StartTime == nil {
		now := metav1.Now()
		job.Status.StartTime = &now
	}
	if err := r.Status().Update(ctx, job); err != nil {
		if apierrors.IsConflict(err) {
			return ctrl.Result{Requeue: true}, nil
		}
		return ctrl.Result{}, err
	}

	r.Recorder.Eventf(job, nil, "Normal", "WorkerJobStarted", "StartJob", "Started worker job %s", started.JobID)
	return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
}
