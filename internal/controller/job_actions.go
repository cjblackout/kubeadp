// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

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
			pending = append(pending, kubeadpv1alpha1.JobActionRequest{
				ID:     id,
				Type:   "retry",
				Prompt: job.Annotations[kubeadpv1alpha1.AnnotationRetryPrompt],
				By:     "annotation",
			})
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
		return false, nil
	}

	client, err := r.workerClientForJob(ctx, job)
	if err != nil {
		logger.V(1).Info("cannot execute job actions: worker client unavailable", "error", err)
		return false, nil
	}

	jobID := job.Status.JobID
	changed := false

	// record stores the outcome of an action in status.actions (each action ID runs at most once).
	record := func(req kubeadpv1alpha1.JobActionRequest, resultMsg string, actionErr error) kubeadpv1alpha1.JobAction {
		rec := kubeadpv1alpha1.JobAction{
			ID:     req.ID,
			Type:   req.Type,
			By:     req.By,
			Time:   metav1.Now(),
			Result: resultMsg,
		}
		if actionErr != nil {
			rec.Error = actionErr.Error()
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
	for _, req := range pending {
		slot := consumesSlot(job, req)
		if slot {
			if isJobStoppedByUser(job) {
				record(req, "", errors.New("cancelled: the Job is stopped"))
				continue
			}
			if since, ok := waiterSince(job); ok && actionQueued(job) && time.Since(since) > actionQueueTimeout {
				record(req, "", fmt.Errorf("timed out after %s waiting for the Agent", actionQueueTimeout))
				continue
			}
			if blocked != nil {
				// An older retry waits: this one goes behind it.
				waiting = append(waiting, req)
				continue
			}
			adm, err := r.admitRetry(ctx, job)
			if err != nil {
				// The Agent cannot be read now: wait, do not fail the request.
				logger.V(1).Info("cannot decide whether a retry may start, it waits", "job", job.Name, "error", err)
				adm = admission{reason: kubeadpv1alpha1.ReasonActionWaitingForAgent, message: err.Error(), requeue: DefaultQueuedRequeueDelay}
			}
			if !adm.ok {
				blocked = &adm
				waiting = append(waiting, req)
				continue
			}
		}

		resultMsg, actionErr := executeWorkerAction(ctx, client, jobID, req)
		if slot && actionErr != nil && isWorkerAtParallelLimit(actionErr) {
			// The worker's own max_parallel is reached: a wait, not a failure.
			blocked = &admission{reason: kubeadpv1alpha1.ReasonActionWaitingForWorker,
				message: "the worker runs its max_parallel jobs", requeue: DefaultQueuedRequeueDelay}
			waiting = append(waiting, req)
			continue
		}
		record(req, resultMsg, actionErr)

		if actionErr == nil && req.Type == "fork" {
			// A fork is a new worker job: give it its own Job CR bound to it.
			if forkID := strings.TrimPrefix(resultMsg, "forked: "); forkID != "" {
				// Only a fork that is a real worker job gets a Job (some engines fork
				// into a worktree copy that has no job record).
				if _, getErr := client.Get(ctx, forkID); getErr != nil {
					job.Status.Actions[len(job.Status.Actions)-1].Result = "forked: " + forkID + " (the worker has no job record for it, no Job created)"
				} else if err := r.createForkedJob(ctx, job, forkID); err != nil {
					logger.Error(err, "forked worker job has no Job CR", "forkedJobId", forkID)
					job.Status.Actions[len(job.Status.Actions)-1].Error = "fork created worker job " + forkID + " but its Job could not be created: " + err.Error()
				}
			}
		}

		if actionErr == nil && req.Type == "retry" {
			job.Status.Worker.Status = "running"
			if job.Status.Phase == kubeadpv1alpha1.JobPhaseCompleted || job.Status.Phase == kubeadpv1alpha1.JobPhaseFailed {
				job.Status.Phase = kubeadpv1alpha1.JobPhaseRunning
				job.Status.CompletionTime = nil
				// The retry is a new start: it counts against the Agent's start quota.
				if slot {
					r.recordRetryStart(ctx, job)
				}
			}
		}
		if req.Type == "kill" && len(waiting) > 0 {
			cancelWaiting("cancelled: the Job was killed")
		}
	}

	if setActionQueued(job, blocked, len(waiting)) {
		changed = true
		if blocked != nil {
			r.Recorder.Eventf(job, nil, corev1.EventTypeNormal, "ActionQueued", "Queued", "%d retry request(s) wait: %s", len(waiting), blocked.message)
		}
	}

	if changed {
		if err := r.Status().Update(ctx, job); err != nil {
			return false, err
		}
	}
	return changed, nil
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
	if agent.Status.URL == "" {
		return nil, fmt.Errorf("agent %s has no URL", agentName)
	}
	secret := &corev1.Secret{}
	secretKey := types.NamespacedName{Name: KubeadpSecretNameFor(agent), Namespace: job.Namespace}
	token := ""
	if err := r.Get(ctx, secretKey, secret); err == nil {
		token = strings.TrimSpace(string(secret.Data[KubeadpAPITokenKey]))
	}
	return kubeadp.New(agent.Status.URL, token)
}

func executeWorkerAction(ctx context.Context, client *kubeadp.Client, jobID string, req kubeadpv1alpha1.JobActionRequest) (string, error) {
	switch req.Type {
	case "retry":
		return "retried", client.Retry(ctx, jobID, req.Prompt)
	case "kill":
		return "killed", client.Kill(ctx, jobID)
	case "interrupt":
		return "interrupted", client.Interrupt(ctx, jobID)
	case "pause":
		return "paused", client.Pause(ctx, jobID, true)
	case "resume":
		return "resumed", client.Pause(ctx, jobID, false)
	case "message":
		return "sent", client.Message(ctx, jobID, req.Prompt)
	case "compact":
		return "compacted", client.Compact(ctx, jobID)
	case "fork":
		forkedID, err := client.Fork(ctx, jobID)
		if err != nil {
			return "", err
		}
		return "forked: " + forkedID, nil
	case "revert":
		return "reverted", client.Revert(ctx, jobID, req.Prompt)
	case "unrevert":
		// The worker unreverts through revert with an empty commit.
		return "unreverted", client.Revert(ctx, jobID, "")
	case "commit":
		return "committed", client.Commit(ctx, jobID, req.Prompt, req.Only, req.Exclude)
	case "discard":
		return "discarded", client.Discard(ctx, jobID, req.Files)
	case "review":
		return "review requested", client.Review(ctx, jobID, req.Model)
	case "clean":
		return "cleaned", client.Clean(ctx, jobID, false, false)
	default:
		return "", fmt.Errorf("unsupported action type %q", req.Type)
	}
}

// createForkedJob creates the Job bound to a worker job produced by a fork.
func (r *JobReconciler) createForkedJob(ctx context.Context, parent *kubeadpv1alpha1.Job, forkID string) error {
	agentName := jobAgentName(parent)
	if agentName == "" {
		return fmt.Errorf("parent job has no agentRef")
	}
	short := forkID
	if len(short) > 12 {
		short = short[:12]
	}
	name := parent.Name + "-fork-" + strings.ToLower(short)
	if len(name) > 63 {
		name = name[len(name)-63:]
		name = strings.TrimLeft(name, "-.")
	}
	fork := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: parent.Namespace,
			Labels:    map[string]string{kubeadpv1alpha1.LabelForkedFrom: parent.Name},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: agentName},
			Attach:   &kubeadpv1alpha1.JobAttach{JobID: forkID},
		},
	}
	if err := r.Create(ctx, fork); err != nil && !apierrors.IsAlreadyExists(err) {
		return err
	}
	return nil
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
	if err := r.recordJobStart(ctx, agent, job); err != nil {
		log.FromContext(ctx).Error(err, "unable to record the start of a retry for the quota", "job", job.Name)
	}
}
