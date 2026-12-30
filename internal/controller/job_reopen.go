// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	stderrors "errors"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// reopenWindow is how long after its end a Job is still compared with its worker job.
const reopenWindow = 24 * time.Hour

// mayRunAgain reports whether the worker job of a finished Job may run although the Job
// says otherwise: the Job was given up as lost, ended self-terminated because its agent
// restarted (the worker resumes its jobs on startup), or its last retry failed without a
// certain answer from the worker. A Job that ended done or failed, or was stopped or
// killed, never runs again, and a Job with no worker record never matches.
func mayRunAgain(job *kubeadpv1alpha1.Job, now time.Time) bool {
	w := job.Status.Worker
	if job.Status.JobID == "" || w == nil || !job.DeletionTimestamp.IsZero() || isJobStoppedByUser(job) {
		return false
	}
	if w.Status == "lost" || w.Status == "self-terminated" {
		return job.Status.CompletionTime != nil && now.Sub(job.Status.CompletionTime.Time) < reopenWindow
	}
	last := w.LastAction
	return last != nil && last.Type == "retry" && last.Error != "" && now.Sub(last.Time.Time) < reopenWindow
}

// reopenFinishedJob sets a finished Job back to Running when its worker job runs, or when
// a Job given up as lost is known to the worker after all; the next sync then takes over
// what the worker reports. It returns whether the Job was reopened.
func (r *JobReconciler) reopenFinishedJob(ctx context.Context, job *kubeadpv1alpha1.Job) (bool, error) {
	if !isJobFinished(job.Status.Phase) || !mayRunAgain(job, time.Now()) {
		return false, nil
	}
	wc, err := r.workerClientForJob(ctx, job)
	if err != nil {
		return false, nil //nolint:nilerr // no worker to ask now: the Job stays as it is
	}
	callCtx, cancel := context.WithTimeout(ctx, workerCallTimeout)
	defer cancel()
	wjob, err := wc.Get(callCtx, job.Status.JobID)
	if err != nil || wjob == nil {
		return false, nil //nolint:nilerr // unknown to the worker or unreachable: nothing to follow
	}
	live := parseWorkerLiveness(wjob.Live)
	switch {
	case wjob.Status == "" || wjob.Status == "lost":
		return false, nil
	case isTerminalJobStatus(wjob.Status) && job.Status.Worker.Status != "lost":
		return false, nil
	case !isTerminalJobStatus(wjob.Status) && live != nil && live.PIDAlive != nil && !*live.PIDAlive:
		// It would be given up as lost again.
		return false, nil
	}
	log.FromContext(ctx).Info("worker reports the job again, following it", "job", job.Name, "status", wjob.Status)
	resumed := job.Status.Worker.Status == "lost" || job.Status.Worker.Status == "self-terminated"
	if resumed {
		// The agent restarted and the worker resumed its job: the Job goes on where it
		// left off (first start time and stall state kept), it is not a new run.
		resetForResume(job)
	} else {
		resetForRetry(job)
	}
	if err := r.Status().Update(ctx, job); err != nil {
		return false, err
	}
	if r.Recorder != nil {
		if resumed {
			r.Recorder.Eventf(job, nil, corev1.EventTypeNormal, "JobResumed", "Sync", "The agent restarted and the worker resumed the job")
		} else {
			r.Recorder.Eventf(job, nil, corev1.EventTypeNormal, "JobFound", "Sync", "The Agent reports the job again (%s)", wjob.Status)
		}
	}
	return true, nil
}

// resetForResume sets a Job back to Running after the worker ran its job again following
// a restart of the agent. Unlike resetForRetry it keeps the first startTime, so the
// timeout clock runs on from the original start, and it leaves the stall state untouched,
// so the stall clocks go on from the resume; only the worker-side start is renewed.
func resetForResume(job *kubeadpv1alpha1.Job) {
	w := job.Status.Worker
	if w == nil {
		w = &kubeadpv1alpha1.WorkerJobStatus{}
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
	w.ElapsedSeconds = 0
	w.Live = nil
	w.Reason = ""
	now := metav1.Now()
	w.StartedAt = &now
	meta.SetStatusCondition(&job.Status.Conditions, sanitizeCondition(metav1.Condition{
		Type:    kubeadpv1alpha1.ConditionTypeReady,
		Status:  metav1.ConditionTrue,
		Reason:  kubeadpv1alpha1.ReasonJobResumed,
		Message: "the agent restarted and the worker resumed the job",
	}))
	for _, t := range []string{kubeadpv1alpha1.ConditionTypeSucceeded, kubeadpv1alpha1.ConditionTypeStopped, kubeadpv1alpha1.ConditionTypeJobLost} {
		meta.RemoveStatusCondition(&job.Status.Conditions, t)
	}
	if job.Status.Phase == kubeadpv1alpha1.JobPhaseCompleted || job.Status.Phase == kubeadpv1alpha1.JobPhaseFailed {
		job.Status.Phase = kubeadpv1alpha1.JobPhaseRunning
		job.Status.CompletionTime = nil
	}
}

// workerJobRuns reports whether a finished worker job runs after a retry whose call ended
// with callErr. A refusal by the worker is an answer; only a lost answer is checked.
func workerJobRuns(ctx context.Context, wc *kubeadp.Client, jobID string, callErr error) bool {
	var apiErr *kubeadp.APIError
	if stderrors.As(callErr, &apiErr) {
		return false
	}
	callCtx, cancel := context.WithTimeout(ctx, workerCallTimeout)
	defer cancel()
	wjob, err := wc.Get(callCtx, jobID)
	return err == nil && wjob != nil && wjob.Status == "running"
}
