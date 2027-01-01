// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	stderrors "errors"
	"time"

	corev1 "k8s.io/api/core/v1"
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
		resetForRerun(job, false, true)
	} else {
		resetForRerun(job, true, false)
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
