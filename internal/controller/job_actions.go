// Copyright Contributors to the KubeOpenCode project

package controller

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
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
	nonce := strings.TrimSpace(job.Annotations[kubeopenv1alpha1.AnnotationRetryNonce])
	prompt := job.Annotations[kubeopenv1alpha1.AnnotationRetryPrompt]
	hasRetryAnnotation := nonce != "" || strings.TrimSpace(prompt) != ""
	if hasRetryAnnotation {
		// The annotations are one-shot: they are removed when the action is accepted, so the same
		// value (retry=true) can be used again for the next retry, and a retry-prompt alone is a
		// follow-up. The id counts earlier uses of the nonce, so every use is executed once.
		if nonce == "" {
			nonce = "prompt"
		}
		prefix := "annotation-retry-" + nonce + "-"
		n := 1
		for id := range executed {
			if strings.HasPrefix(id, prefix) {
				n++
			}
		}
		pending = append(pending, kubeopenv1alpha1.JobActionRequest{
			ID:     fmt.Sprintf("%s%d", prefix, n),
			Type:   "retry",
			Prompt: prompt,
			By:     "annotation",
		})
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

	wc, err := r.workerClientForJob(ctx, job)
	if err != nil {
		logger.V(1).Info("cannot execute job actions: worker client unavailable", "error", err)
		return false, err
	}

	// Worker client is known available, remove retry annotations now
	if hasRetryAnnotation {
		base := job.DeepCopy()
		delete(job.Annotations, kubeopenv1alpha1.AnnotationRetryNonce)
		delete(job.Annotations, kubeopenv1alpha1.AnnotationRetryPrompt)
		if err := r.Patch(ctx, job, client.MergeFrom(base)); err != nil {
			return false, err
		}
	}

	jobID := job.Status.JobID
	changed := false
	for _, req := range pending {
		resultMsg, actionErr := executeWorkerAction(ctx, wc, jobID, req)
		rec := kubeopenv1alpha1.JobAction{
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
			job.Status.Worker = &kubeopenv1alpha1.WorkerJobStatus{}
		}
		job.Status.Worker.LastAction = &rec
		executed[req.ID] = struct{}{}
		changed = true

		if actionErr == nil && req.Type == "fork" {
			// A fork is a new worker job: give it its own Job CR bound to it.
			if forkID := strings.TrimPrefix(resultMsg, "forked: "); forkID != "" {
				// Only a fork that is a real worker job gets a Job. The worker's fork of an engine
				// session (opencode) returns a run id that has no job record: attaching a Job to it
				// would only end lost, so the result says what was created instead.
				if _, getErr := wc.Get(ctx, forkID); getErr != nil {
					job.Status.Actions[len(job.Status.Actions)-1].Result = "forked: " + forkID + " (an engine session fork, not a worker job: no Job created)"
				} else if err := r.createForkedJob(ctx, job, forkID); err != nil {
					logger.Error(err, "forked worker job has no Job CR", "forkedJobId", forkID)
					job.Status.Actions[len(job.Status.Actions)-1].Error = "fork created worker job " + forkID + " but its Job could not be created: " + err.Error()
				}
			}
		}

		if actionErr == nil && req.Type == "retry" {
			resetForRetry(job)
		}
		if actionErr != nil {
			r.recordActionFailure(job, req, actionErr)
		}

		// Persist status.actions after EACH executed action
		if err := r.Status().Update(ctx, job); err != nil {
			return changed, err
		}
	}

	return changed, nil
}

// resetForRetry clears what describes the finished run (result, usage, diff, outcome conditions) when a
// retry starts a new run of the same worker job, so the Job no longer shows the old result.
func resetForRetry(job *kubeopenv1alpha1.Job) {
	w := job.Status.Worker
	if w == nil {
		w = &kubeopenv1alpha1.WorkerJobStatus{}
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
	now := metav1.Now()
	w.StartedAt = &now
	job.Status.StartTime = &now
	for _, t := range []string{kubeopenv1alpha1.ConditionTypeSucceeded, kubeopenv1alpha1.ConditionTypeStopped, kubeopenv1alpha1.ReasonJobLost} {
		meta.RemoveStatusCondition(&job.Status.Conditions, t)
	}
	if job.Status.Phase == kubeopenv1alpha1.JobPhaseCompleted || job.Status.Phase == kubeopenv1alpha1.JobPhaseFailed {
		job.Status.Phase = kubeopenv1alpha1.JobPhaseRunning
		job.Status.CompletionTime = nil
	}
}

// recordActionFailure makes a refused action visible (a Warning event), besides status.actions.
func (r *JobReconciler) recordActionFailure(job *kubeopenv1alpha1.Job, req kubeopenv1alpha1.JobActionRequest, err error) {
	if r.Recorder != nil {
		r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "ActionFailed", "ActionFailed", "%s %s: %v", req.Type, req.ID, err)
	}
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
	secretKey := types.NamespacedName{Name: KubeadpSecretNameFor(agent), Namespace: job.Namespace}
	token := ""
	if err := r.Get(ctx, secretKey, secret); err == nil {
		token = strings.TrimSpace(string(secret.Data[KubeadpAPITokenKey]))
	}
	return kubeadp.New(agent.Status.URL, token)
}

func executeWorkerAction(ctx context.Context, wc *kubeadp.Client, jobID string, req kubeopenv1alpha1.JobActionRequest) (string, error) {
	switch req.Type {
	case "retry":
		return "retried", wc.Retry(ctx, jobID, req.Prompt)
	case "kill":
		return "killed", wc.Kill(ctx, jobID)
	case "interrupt":
		return "interrupted", wc.Interrupt(ctx, jobID)
	case "pause":
		return "paused", wc.Pause(ctx, jobID, true)
	case "resume":
		return "resumed", wc.Pause(ctx, jobID, false)
	case "message":
		return "sent", wc.Message(ctx, jobID, req.Prompt)
	case "compact":
		return "compacted", wc.Compact(ctx, jobID)
	case "fork":
		forkedID, err := wc.Fork(ctx, jobID)
		if err != nil {
			return "", err
		}
		return "forked: " + forkedID, nil
	case "revert":
		return "reverted", wc.Revert(ctx, jobID, req.Prompt)
	case "unrevert":
		// The worker unreverts through revert with an empty commit.
		return "unreverted", wc.Revert(ctx, jobID, "")
	case "commit":
		return "committed", wc.Commit(ctx, jobID, req.Prompt, req.Only, req.Exclude)
	case "discard":
		return "discarded", wc.Discard(ctx, jobID, req.Files)
	case "review":
		return "review requested", wc.Review(ctx, jobID, req.Model)
	case "clean":
		return "cleaned", wc.Clean(ctx, jobID, false, false)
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
