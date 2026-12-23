// Copyright Contributors to the kubeadp project

package controller

import (
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

const (
	// DefaultStallEnabled is the default for stallPolicy.enabled.
	DefaultStallEnabled = true

	// DefaultStallThreshold is how long a Running Job must be idle (with no
	// busy child process) before it is considered stalled. Mirrors the
	// worker's default stall_minutes (the controller's JobStallThreshold).
	DefaultStallThreshold = 20 * time.Minute

	// DefaultStallMaxRetries is how many times a stalled job is retried
	// (stop-run-and-retry) before it is aborted.
	DefaultStallMaxRetries = int32(2)

	// MaxStallMaxRetries is the upper bound of the documented [0,10] range
	// for MaxRetries (mirrors the CRD validation).
	MaxStallMaxRetries = int32(10)

	// DefaultStallBackoff is the initial delay between detecting a stall and
	// acting on it.
	DefaultStallBackoff = 1 * time.Minute

	// DefaultStallBackoffMax caps the backoff delay between stall actions.
	DefaultStallBackoffMax = 10 * time.Minute

	// StallFollowUpPrompt is the short follow-up prompt sent via `retry` after
	// a stalled run is stopped. It continues the existing conversation in the
	// same worktree, telling the agent it was stalled and to resume working.
	StallFollowUpPrompt = "You were stalled (no activity for a while). Please continue working on the task and resume making progress."
)

// StallPolicyPhase enumerates the JobStallStatus.Phase state machine.
type StallPolicyPhase string

const (
	// StallPhaseWaiting means a stall was detected and the controller is
	// waiting for the backoff delay (or for worker activity to cancel it).
	StallPhaseWaiting = "Waiting"

	// StallPhaseRecovered means worker activity cancelled a pending backoff
	// wait; the stall resolved on its own. Fields are left intact so a later
	// stall continues at the correct attempt count.
	StallPhaseRecovered = "Recovered"

	// StallPhaseRestarting means the controller is stopping the run and
	// retrying the same worker job with a short follow-up prompt.
	StallPhaseRestarting = "Restarting"

	// StallPhaseAborted means the Job exceeded maxRetries and was ended
	// Failed with reason JobStalled.
	StallPhaseAborted = "Aborted"
)

// ResolvedStallPolicy is the fully defaulted stall policy for a Job.
type ResolvedStallPolicy struct {
	Enabled    bool
	Threshold  time.Duration
	MaxRetries int32
	Backoff    time.Duration
	BackoffMax time.Duration
}

// resolveStallPolicy resolves the effective stall policy for a Job combining,
// in order of precedence (first non-nil wins per field):
//   - job.Spec.StallPolicy
//   - the agent/template WorkerConfig.StallPolicy
//   - the cluster KubeadpConfig.Spec.WorkerDefaults.StallPolicy
//   - built-in defaults
func resolveStallPolicy(jobLevel, workerLevel, clusterLevel *kubeadpv1alpha1.StallPolicy) ResolvedStallPolicy {
	res := ResolvedStallPolicy{
		Enabled:    DefaultStallEnabled,
		Threshold:  DefaultStallThreshold,
		MaxRetries: DefaultStallMaxRetries,
		Backoff:    DefaultStallBackoff,
		BackoffMax: DefaultStallBackoffMax,
	}
	resolved := func(levels ...*kubeadpv1alpha1.StallPolicy) *kubeadpv1alpha1.StallPolicy {
		// Per-field precedence: walk the levels in order (job first) and let
		// each field's first non-nil value win, so a Job may override only the
		// fields it cares about and inherit the rest from the lower levels.
		var (
			enabled    *bool
			threshold  *metav1.Duration
			maxRetries *int32
			backoff    *metav1.Duration
			backoffMax *metav1.Duration
		)
		for _, l := range levels {
			if l == nil {
				continue
			}
			if enabled == nil && l.Enabled != nil {
				enabled = l.Enabled
			}
			if threshold == nil && l.Threshold != nil {
				threshold = l.Threshold
			}
			if maxRetries == nil && l.MaxRetries != nil {
				maxRetries = l.MaxRetries
			}
			if backoff == nil && l.Backoff != nil {
				backoff = l.Backoff
			}
			if backoffMax == nil && l.BackoffMax != nil {
				backoffMax = l.BackoffMax
			}
		}
		return &kubeadpv1alpha1.StallPolicy{
			Enabled:    enabled,
			Threshold:  threshold,
			MaxRetries: maxRetries,
			Backoff:    backoff,
			BackoffMax: backoffMax,
		}
	}

	if sp := resolved(jobLevel, workerLevel, clusterLevel); sp != nil {
		if sp.Enabled != nil {
			res.Enabled = *sp.Enabled
		}
		if sp.Threshold != nil {
			res.Threshold = sp.Threshold.Duration
		}
		if sp.MaxRetries != nil {
			res.MaxRetries = *sp.MaxRetries
		}
		if sp.Backoff != nil {
			res.Backoff = sp.Backoff.Duration
		}
		if sp.BackoffMax != nil {
			res.BackoffMax = sp.BackoffMax.Duration
		}
	}

	// A zero/negative MaxRetries means the Job is immediately aborted on the
	// first stall (no retry). Clamp to the documented [0,10] range defensively
	// (the worker config moves untrusted int32s around).
	if res.MaxRetries < 0 {
		res.MaxRetries = 0
	}
	if res.MaxRetries > MaxStallMaxRetries {
		res.MaxRetries = MaxStallMaxRetries
	}
	if res.Backoff <= 0 {
		res.Backoff = DefaultStallBackoff
	}
	if res.BackoffMax < res.Backoff {
		res.BackoffMax = res.Backoff
	}
	if res.Threshold <= 0 {
		res.Threshold = DefaultStallThreshold
	}
	return res
}

// stallBackoffDelay returns the delay before the nth stall action. Attempt is
// 0-based: the first stall waits Backoff, each further stall doubles the delay
// (min(backoff * 2^attempt, backoffMax)).
func stallBackoffDelay(attempt int32, policy ResolvedStallPolicy) time.Duration {
	d := policy.Backoff
	for i := int32(0); i < attempt; i++ {
		if d >= policy.BackoffMax/2 {
			return policy.BackoffMax
		}
		d *= 2
	}
	if d > policy.BackoffMax {
		return policy.BackoffMax
	}
	return d
}
