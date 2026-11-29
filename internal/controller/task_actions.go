// Copyright Contributors to the KubeOpenCode project

package controller

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
	"github.com/kubeopencode/kubeopencode/internal/kubeadp"
)

// reconcileTaskActions executes any pending declarative actionRequests (and the
// kubeopencode.io/retry=<nonce> shortcut annotation) that have not yet been
// recorded in task.Status.Actions. Each action ID is executed at most once.
func (r *TaskReconciler) reconcileTaskActions(ctx context.Context, task *kubeopenv1alpha1.Task) (bool, error) {
	logger := log.FromContext(ctx)

	if task.Status.Job == nil || task.Status.Job.ID == "" {
		return false, nil
	}

	executed := make(map[string]struct{}, len(task.Status.Actions))
	for _, a := range task.Status.Actions {
		if a.ID != "" {
			executed[a.ID] = struct{}{}
		}
	}

	var pending []kubeopenv1alpha1.TaskActionRequest
	if nonce := strings.TrimSpace(task.Annotations[kubeopenv1alpha1.AnnotationRetryNonce]); nonce != "" {
		id := "annotation-retry-" + nonce
		if _, ok := executed[id]; !ok {
			pending = append(pending, kubeopenv1alpha1.TaskActionRequest{
				ID:     id,
				Type:   "retry",
				Prompt: task.Annotations[kubeopenv1alpha1.AnnotationRetryPrompt],
				By:     "annotation",
			})
		}
	}
	for _, req := range task.Spec.ActionRequests {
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

	client, err := r.workerClientForTask(ctx, task)
	if err != nil {
		logger.V(1).Info("cannot execute task actions: worker client unavailable", "error", err)
		return false, nil
	}

	jobID := task.Status.Job.ID
	changed := false
	for _, req := range pending {
		resultMsg, actionErr := executeWorkerAction(ctx, client, jobID, req)
		rec := kubeopenv1alpha1.TaskAction{
			ID:     req.ID,
			Type:   req.Type,
			By:     req.By,
			Time:   metav1.Now(),
			Result: resultMsg,
		}
		if actionErr != nil {
			rec.Error = actionErr.Error()
		}
		task.Status.Actions = append(task.Status.Actions, rec)
		task.Status.Job.LastAction = &rec
		executed[req.ID] = struct{}{}
		changed = true

		if actionErr == nil && req.Type == "retry" {
			task.Status.Job.Status = "running"
			if task.Status.Phase == kubeopenv1alpha1.TaskPhaseCompleted || task.Status.Phase == kubeopenv1alpha1.TaskPhaseFailed {
				task.Status.Phase = kubeopenv1alpha1.TaskPhaseRunning
				task.Status.CompletionTime = nil
			}
		}
	}

	if changed {
		if err := r.Status().Update(ctx, task); err != nil {
			return false, err
		}
	}
	return changed, nil
}

func (r *TaskReconciler) workerClientForTask(ctx context.Context, task *kubeopenv1alpha1.Task) (*kubeadp.Client, error) {
	agentName := taskAgentName(task)
	if agentName == "" {
		return nil, fmt.Errorf("task has no agentRef")
	}
	agent := &kubeopenv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: agentName, Namespace: task.Namespace}, agent); err != nil {
		return nil, err
	}
	if agent.Status.URL == "" {
		return nil, fmt.Errorf("agent %s has no URL", agentName)
	}
	secret := &corev1.Secret{}
	secretKey := types.NamespacedName{Name: KubeadpSecretName(agentName), Namespace: task.Namespace}
	token := ""
	if err := r.Get(ctx, secretKey, secret); err == nil {
		token = strings.TrimSpace(string(secret.Data[KubeadpAPITokenKey]))
	}
	return kubeadp.New(agent.Status.URL, token)
}

func executeWorkerAction(ctx context.Context, client *kubeadp.Client, jobID string, req kubeopenv1alpha1.TaskActionRequest) (string, error) {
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
