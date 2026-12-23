// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// Scheduling of the work an Agent runs: new Jobs and the retry of a finished Job compete for the same
// slots (maxConcurrentJobs) and the same start quota, in the order they started to wait.
//
//   - A waiter is a Job in phase Queued, a Job that is being admitted (phase just reset to empty by
//     the dequeue, still holding its QueuedAt) or a Job whose ActionQueued condition is True. A waiter
//     may start only when the running Jobs plus the waiters ahead of it are fewer than maxConcurrentJobs,
//     so a younger Job never overtakes an older one and a free slot is never left unused behind a
//     blocked waiter.
//   - The wait start of a new Job is status.queuedAt: the moment the Job first started to wait, kept
//     stable while it waits (the Queued condition's lastTransitionTime would move whenever the reason
//     or status of the condition changes, which would silently reshuffle the queue). Retries keep the
//     ActionQueued condition's lastTransitionTime as their wait start. Ties (same wait start, down to
//     the second) are broken by the Job's creation time, then by its name.
//   - A retry of a finished Job is admitted like a new Job: slot, quota, a suspended or not ready
//     server. Until it is admitted it stays in spec.actionRequests without a status.actions entry.
//   - A worker that refuses the start because its own max_parallel is reached is a wait, not a failure.
//   - A retry waiting because the Agent is only busy (slot, worker parallel limit or start quota) waits
//     without limit, like a Queued Job: it stays visible in the ActionQueued condition and remains
//     cancellable. Only a wait that can never make progress — the Agent suspended or its server not
//     ready — is time-boxed by actionQueueTimeout, after which the retry is recorded as failed.
//     Killing or stopping the Job cancels its waiting retries.

// actionQueueTimeout is how long a retry waits before it is recorded as failed when the wait is
// pointless (the Agent is suspended or its server is not ready). Watches due to a merely busy Agent
// are not limited by this timeout and may last indefinitely.
var actionQueueTimeout = 30 * time.Minute

// waiterSince reports whether the Job waits for its Agent and since when.
func waiterSince(job *kubeadpv1alpha1.Job) (time.Time, bool) {
	if !job.DeletionTimestamp.IsZero() {
		return time.Time{}, false
	}
	if job.Status.Phase == kubeadpv1alpha1.JobPhaseQueued || job.Status.Phase == "" {
		// A Job being admitted (phase just reset to empty by the dequeue) still
		// holds its slot reservation, so it counts as a waiter until it is
		// pre-occupied (which clears QueuedAt).
		if job.Status.QueuedAt != nil {
			return job.Status.QueuedAt.Time, true
		}
		if job.Status.Phase == kubeadpv1alpha1.JobPhaseQueued {
			if c := meta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeQueued); c != nil && c.Status == metav1.ConditionTrue {
				return c.LastTransitionTime.Time, true
			}
			return job.CreationTimestamp.Time, true
		}
		return time.Time{}, false
	}
	if c := meta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeActionQueued); c != nil && c.Status == metav1.ConditionTrue {
		return c.LastTransitionTime.Time, true
	}
	return time.Time{}, false
}

// actionQueued reports whether a retry of the finished Job waits for the Agent.
func actionQueued(job *kubeadpv1alpha1.Job) bool {
	c := meta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeActionQueued)
	return c != nil && c.Status == metav1.ConditionTrue
}

// actionQueuedReason returns the reason of the ActionQueued condition ("" when
// the Job does not wait), used to tell a pointless wait from a busy Agent.
func actionQueuedReason(job *kubeadpv1alpha1.Job) string {
	c := meta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeActionQueued)
	if c == nil || c.Status != metav1.ConditionTrue {
		return ""
	}
	return c.Reason
}

// actionWaitIsPointless reports whether a queued retry's wait is not worth
// keeping forever, so the actionQueueTimeout should drop it. Waiting because the
// Agent is only busy (its max_concurrent_jobs slots, the worker's own
// max_parallel, or the start quota) is a real wait like a Queued Job's: it must
// last without limit and stay cancellable. Waiting because the Agent is
// suspended (or its server is persistently not ready) cannot make progress, so
// there the timeout still applies.
func actionWaitIsPointless(job *kubeadpv1alpha1.Job) bool {
	return actionQueuedReason(job) == kubeadpv1alpha1.ReasonActionWaitingForAgent
}

// waitsBehind reports whether a waiter that started waiting at (t, created, name) goes before
// (since, selfCreated, self). The order is the wait start, then the Job's creation time, then the
// Job's name — the last two break the ties that a second-resolution wait start cannot.
func waitsBehind(t, created time.Time, name string, since, selfCreated time.Time, self string) bool {
	if !t.Equal(since) {
		return t.Before(since)
	}
	if !created.Equal(selfCreated) {
		return created.Before(selfCreated)
	}
	return name < self
}

// agentLoad counts the Jobs of an Agent that run and the waiters that started to wait before
// (since, selfCreated, self). The count is read from the API server (not the cache): the Job that
// took the last slot has just been written and a cache that lags would admit one Job too many.
func (r *JobReconciler) agentLoad(ctx context.Context, namespace, agentName, self string, since, selfCreated time.Time) (running, ahead int, err error) {
	reader := client.Reader(r.Client)
	if r.APIReader != nil {
		reader = r.APIReader
	}
	var list kubeadpv1alpha1.JobList
	if err := reader.List(ctx, &list, client.InNamespace(namespace), client.MatchingLabels{AgentLabelKey: agentName}); err != nil {
		return 0, 0, err
	}
	for i := range list.Items {
		j := &list.Items[i]
		if j.Name == self {
			continue
		}
		if j.Status.Phase == kubeadpv1alpha1.JobPhaseRunning ||
			(j.Status.Phase == kubeadpv1alpha1.JobPhasePending && j.Status.AgentRef != nil && j.Status.JobID == "" && !r.isJobHeldForQuota(j)) {
			running++
			continue
		}
		if t, ok := waiterSince(j); ok && waitsBehind(t, j.CreationTimestamp.Time, j.Name, since, selfCreated, self) {
			ahead++
		}
	}
	return running, ahead, nil
}

// admission is the answer of the scheduler for a Job that wants to start work.
type admission struct {
	ok      bool
	reason  string
	message string
	requeue time.Duration
	// denied marks a hard refusal (provider quota Strict mode) as opposed to a
	// wait: the calling code records an action failure instead of queueing.
	denied bool
}

// admitRetry decides whether the retry of a finished Job may start now.
func (r *JobReconciler) admitRetry(ctx context.Context, job *kubeadpv1alpha1.Job) (admission, error) {
	if job.Spec.AgentRef == nil {
		return admission{ok: true}, nil
	}
	cfg, agentName, err := r.getAgentConfigWithName(ctx, job)
	if err != nil {
		return admission{}, err
	}
	if cfg.suspend || !cfg.serverReady {
		return admission{reason: kubeadpv1alpha1.ReasonActionWaitingForAgent,
			message: fmt.Sprintf("Agent %q is suspended or its server is not ready", agentName), requeue: DefaultQueuedRequeueDelay}, nil
	}
	since := time.Now()
	if t, ok := waiterSince(job); ok {
		since = t
	}
	if cfg.maxConcurrentJobs != nil && *cfg.maxConcurrentJobs > 0 {
		running, ahead, err := r.agentLoad(ctx, job.Namespace, agentName, job.Name, since, job.CreationTimestamp.Time)
		if err != nil {
			return admission{}, err
		}
		if int32(running+ahead) >= *cfg.maxConcurrentJobs { //nolint:gosec // small counts
			return admission{reason: kubeadpv1alpha1.ReasonActionWaitingForCapacity,
				message: fmt.Sprintf("Agent %q runs %d of %d Jobs, %d waiting ahead", agentName, running, *cfg.maxConcurrentJobs, ahead),
				requeue: DefaultQueuedRequeueDelay}, nil
		}
	}
	if cfg.quota != nil {
		agent, err := r.getAgentForQuota(ctx, agentName, job.Namespace)
		if err != nil {
			return admission{}, err
		}
		hasQuota, delay, err := r.checkAgentQuota(ctx, agent, cfg.quota)
		if err != nil {
			return admission{}, err
		}
		if !hasQuota {
			return admission{reason: kubeadpv1alpha1.ReasonActionWaitingForQuota,
				message: fmt.Sprintf("Agent %q quota is used up (max: %d per %ds)", agentName, *cfg.quota.MaxJobStarts, *cfg.quota.WindowSeconds),
				requeue: delay}, nil
		}

		// Provider-backed quota: Strict refuses the retry at once; Warn and Audit
		// allow it (a warning is recorded by the caller).
		if cfg.quota.Provider != nil && r.Gate != nil {
			worker, err := buildWorkerClientForAgent(ctx, r.Client, agent)
			if err != nil {
				return admission{}, err
			}
			dec, err := r.Gate.Check(ctx, worker, agent, cfg.quota.Provider, QuotaKindRetry, r.Recorder)
			if err != nil {
				return admission{}, err
			}
			if !dec.Allowed {
				if r.Recorder != nil {
					r.Recorder.Eventf(job, nil, corev1.EventTypeWarning, "QuotaDenied", "Retry",
						"Provider quota denied retry (can use %d%%): %s", dec.CanUsePercent, strings.Join(dec.Reasons, "; "))
				}
				return admission{ok: false, denied: true, reason: kubeadpv1alpha1.ReasonProviderQuotaDenied,
					message: fmt.Sprintf("Provider quota denied retry (can use %d%%): %s", dec.CanUsePercent, strings.Join(dec.Reasons, "; "))}, nil
			}
		}
	}
	return admission{ok: true}, nil
}

// consumesSlot reports whether the action starts execution on a finished Job (and so needs a slot).
func consumesSlot(job *kubeadpv1alpha1.Job, req kubeadpv1alpha1.JobActionRequest) bool {
	return req.Type == "retry" && isJobFinished(job.Status.Phase)
}

// isWorkerAtParallelLimit reports whether the worker refused a start because it already runs
// max_parallel jobs (its own limit, independent of maxConcurrentJobs).
func isWorkerAtParallelLimit(err error) bool {
	var api *kubeadp.APIError
	if errors.As(err, &api) && api.Code == "parallel_limit" {
		return true
	}
	return err != nil && strings.Contains(err.Error(), "max-parallel limit")
}

// setActionQueued sets or clears the ActionQueued condition and reports whether the status changed.
//
// The LastTransitionTime tracks the start of the current WaitingForAgent stretch
// (the Agent continuously suspended or its server not ready), so the pointless-wait
// timeout in reconcileJobActions measures only that, never how long the retry spent
// in the queue for another reason (busy capacity, worker parallel limit, quota).
// meta.SetStatusCondition only refreshes LastTransitionTime on a Status change, so
// it is managed here explicitly: kept while the Agent stays continuously not ready,
// reset to now whenever the wait reason changes.
func setActionQueued(job *kubeadpv1alpha1.Job, adm *admission, count int) bool {
	before := meta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeActionQueued)
	var prev *metav1.Condition
	if before != nil {
		cp := *before
		prev = &cp
	}
	if adm == nil || count == 0 {
		if before == nil || before.Status != metav1.ConditionTrue {
			return false
		}
		return meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
			Type: kubeadpv1alpha1.ConditionTypeActionQueued, Status: metav1.ConditionFalse,
			Reason: "NoQueuedActions", Message: "No retry waits for the Agent"})
	}

	now := metav1.NewTime(time.Now())
	lt := now
	if before != nil && before.Status == metav1.ConditionTrue &&
		before.Reason == adm.reason && adm.reason == kubeadpv1alpha1.ReasonActionWaitingForAgent &&
		!before.LastTransitionTime.IsZero() {
		// The Agent has been continuously not ready: keep the start of this
		// pointless wait so the timeout accumulates across reconciles instead
		// of restarting each time.
		lt = before.LastTransitionTime
	}

	msg := fmt.Sprintf("%d retry request(s) wait: %s", count, adm.message)
	changed := prev == nil || prev.Status != metav1.ConditionTrue || prev.Reason != adm.reason || prev.Message != msg
	meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
		Type: kubeadpv1alpha1.ConditionTypeActionQueued, Status: metav1.ConditionTrue,
		Reason: adm.reason, Message: msg, LastTransitionTime: lt})
	return changed
}

// actionRequeueDelay is how soon a Job with a waiting retry needs to be looked at again (0: none waits).
func actionRequeueDelay(job *kubeadpv1alpha1.Job) time.Duration {
	if !actionQueued(job) {
		return 0
	}
	if c := meta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeActionQueued); c != nil && c.Reason == kubeadpv1alpha1.ReasonActionWaitingForQuota {
		return DefaultQuotaRequeueDelay
	}
	return DefaultQueuedRequeueDelay
}
