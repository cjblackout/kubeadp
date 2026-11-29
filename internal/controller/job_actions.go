// Copyright Contributors to the KubeOpenCode project

package controller

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
	"github.com/kubeopencode/kubeopencode/internal/kubeadp"
)

// reconcileJobActions executes any pending declarative actionRequests (and the
// kubeopencode.io/retry=<nonce> shortcut annotation) that have not yet been
// recorded in job.Status.Actions. Each action ID is executed at most once.
func (r *JobReconciler) reconcileJobActions(ctx context.Context, job *kubeopenv1alpha1.Job) (bool, error) {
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

	var pending []kubeopenv1alpha1.JobActionRequest
	if nonce := strings.TrimSpace(job.Annotations[kubeopenv1alpha1.AnnotationRetryNonce]); nonce != "" {
		id := "annotation-retry-" + nonce
		if _, ok := executed[id]; !ok {
			pending = append(pending, kubeopenv1alpha1.JobActionRequest{
				ID:     id,
				Type:   "retry",
				Prompt: job.Annotations[kubeopenv1alpha1.AnnotationRetryPrompt],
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
	for _, req := range pending {
		resultMsg, actionErr := executeWorkerAction(ctx, client, jobID, req)
		rec := kubeopenv1alpha1.JobAction{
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
			job.Status.Worker = &kubeopenv1alpha1.WorkerJobStatus{}
		}
		job.Status.Worker.LastAction = &rec
		executed[req.ID] = struct{}{}
		changed = true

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
			if job.Status.Phase == kubeopenv1alpha1.JobPhaseCompleted || job.Status.Phase == kubeopenv1alpha1.JobPhaseFailed {
				job.Status.Phase = kubeopenv1alpha1.JobPhaseRunning
				job.Status.CompletionTime = nil
			}
		}
	}

	if changed {
		if err := r.Status().Update(ctx, job); err != nil {
			return false, err
		}
	}
	return changed, nil
}

func (r *JobReconciler) workerClientForJob(ctx context.Context, job *kubeopenv1alpha1.Job) (*kubeadp.Client, error) {
	agentName := jobAgentName(job)
	if agentName == "" {
		return nil, fmt.Errorf("job has no agentRef")
	}
	agent := &kubeopenv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: agentName, Namespace: job.Namespace}, agent); err != nil {
		return nil, err
	}
	if agent.Status.URL == "" {
		return nil, fmt.Errorf("agent %s has no URL", agentName)
	}
	secret := &corev1.Secret{}
	secretKey := types.NamespacedName{Name: KubeadpSecretName(agentName), Namespace: job.Namespace}
	token := ""
	if err := r.Get(ctx, secretKey, secret); err == nil {
		token = strings.TrimSpace(string(secret.Data[KubeadpAPITokenKey]))
	}
	return kubeadp.New(agent.Status.URL, token)
}

func executeWorkerAction(ctx context.Context, client *kubeadp.Client, jobID string, req kubeopenv1alpha1.JobActionRequest) (string, error) {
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
func (r *JobReconciler) createForkedJob(ctx context.Context, parent *kubeopenv1alpha1.Job, forkID string) error {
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
	fork := &kubeopenv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: parent.Namespace,
			Labels:    map[string]string{kubeopenv1alpha1.LabelForkedFrom: parent.Name},
		},
		Spec: kubeopenv1alpha1.JobSpec{
			AgentRef: &kubeopenv1alpha1.AgentReference{Name: agentName},
			Attach:   &kubeopenv1alpha1.JobAttach{JobID: forkID},
		},
	}
	if err := r.Create(ctx, fork); err != nil && !apierrors.IsAlreadyExists(err) {
		return err
	}
	return nil
}
