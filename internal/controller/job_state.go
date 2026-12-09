// Copyright Contributors to the kubeadp project

package controller

import (
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

const (
	// JobLivenessGrace is how long a Running Job without positive liveness
	// evidence (or after a worker boot_id change) is given to report liveness
	// before being flagged unverified or marked lost.
	JobLivenessGrace = 30 * time.Second

	// JobUnreachableGrace is how long a Job tolerates an unreachable worker
	// before being marked lost (when persistence is off or the Agent is not ready).
	JobUnreachableGrace = 5 * time.Minute

	// JobMaxStaleness is the maximum time a non-terminal Job on a
	// liveness-capable worker may remain Running without fresh positive liveness
	// evidence or worker reachability.
	JobMaxStaleness = 10 * time.Minute

	// JobStallThreshold is the duration of no worker activity after which a
	// Running Job on a liveness-capable worker is considered stalled.
	JobStallThreshold = 20 * time.Minute

	// JobDefaultPollInterval is the normal poll interval for a healthy Running Job.
	JobDefaultPollInterval = 5 * time.Second

	// JobFastPollInterval is used when verifying liveness or awaiting JobID.
	JobFastPollInterval = 3 * time.Second

	// JobMaxRequeueInterval caps every non-terminal requeue delay.
	JobMaxRequeueInterval = 30 * time.Second
)

// WorkerLiveness carries optional liveness evidence reported by the worker.
// Nil pointer fields represent "unknown", never "false".
type WorkerLiveness struct {
	PIDAlive          *bool
	PIDStartTimeMatch *bool
	LastActivityAt    *time.Time
	// HasBusyChild is Some(true) when the worker observed at least one live
	// (non-zombie) descendant process of the job, Some(false) when it observed
	// none, and nil when /proc was unavailable (no evidence).
	HasBusyChild *bool
	// ChildCount is the number of live descendant processes when known.
	ChildCount *int32
}

// JobStateInput is the complete, self-contained input to decideJobState.
// All timestamps are compared against Now so the function is completely pure.
type JobStateInput struct {
	Now time.Time

	CurrentPhase     kubeadpv1alpha1.JobPhase
	JobID            string
	HasAttach        bool
	CreatedAt        time.Time
	StartTime        *time.Time
	ObservedAt       *time.Time
	ObservedBootID   string
	UnreachableSince *time.Time
	UnverifiedSince  *time.Time

	SubmitPodExists bool
	SubmitPodPhase  corev1.PodPhase
	SubmitPodAge    time.Duration

	AgentReady           bool
	AgentSuspended       bool
	AgentNotFound        bool
	AgentMissingDuration time.Duration
	AgentBootID          string
	AgentPersistence     bool

	// WorkerSupportsLiveness is true when the worker reports `live`, a non-empty
	// boot_id, or the "job.liveness" feature. Legacy workers (false) trust the
	// worker's reported status without stale/evidence termination.
	WorkerSupportsLiveness bool
	WorkerReachable        bool
	WorkerNotFound         bool
	WorkerStatus           string
	Liveness               *WorkerLiveness

	// StallPolicy is the fully resolved stall policy (nil means disabled, and
	// the behaviour degrades to today's warning-only path).
	StallPolicy *ResolvedStallPolicy
	// Stall is the Job's persisted stall state (status.stall), carried through
	// so the pure machine can derive the next stall phase.
	Stall *kubeadpv1alpha1.JobStallStatus
}

// JobDecisionKind classifies the transition chosen by decideJobState.
type JobDecisionKind string

const (
	JobDecisionKeepTerminal    JobDecisionKind = "KeepTerminal"
	JobDecisionRunningVerified JobDecisionKind = "RunningVerified"
	JobDecisionUnverified      JobDecisionKind = "Unverified"
	JobDecisionUnreachable     JobDecisionKind = "Unreachable"
	JobDecisionStalled         JobDecisionKind = "Stalled"
	JobDecisionTerminal        JobDecisionKind = "Terminal"
	JobDecisionLost            JobDecisionKind = "Lost"
	JobDecisionQueued          JobDecisionKind = "Queued"
	JobDecisionPending         JobDecisionKind = "Pending"
	JobDecisionSubmitFailed    JobDecisionKind = "SubmitFailed"
)

// JobStateDecision is the pure output of decideJobState.
// All Reason and Message fields are stable (no changing durations/timestamps)
// to prevent status churn.
type JobStateDecision struct {
	Kind            JobDecisionKind
	Phase           kubeadpv1alpha1.JobPhase
	WorkerStatus    string
	Reason          string
	Message         string
	SyncStale       bool
	Unverified      bool
	Stalled         bool
	WorkerReachable *bool
	RequeueAfter    time.Duration

	// StallAct is set when the Job is stalled, the stall policy is enabled,
	// and the current backoff wait has elapsed: the controller must now
	// perform the next stall action (stop-run-and-retry, or abort when
	// maxRetries is exhausted).
	StallAct bool
	// StallRecovered is set when a previously stalled Job began showing
	// activity again: the pending backoff wait is cancelled.
	StallRecovered bool
	// StallPhase is the next stall state machine phase to record, derived
	// purely from the input ("" means no change).
	StallPhase string
	// StallAttempt is the attempt count to record (see JobStallStatus.Attempt).
	StallAttempt int32
	// StallMessage is the human-readable message for the stall status.
	StallMessage string
	// StallNextActionAt, when set, is the time the next stall action is due.
	StallNextActionAt *time.Time
	// StallRequeueAfter overrides the normal requeue with the time until the
	// next stall action when one is pending (used to wake exactly at the
	// backoff deadline; capped by the caller).
	StallRequeueAfter time.Duration
}

// IsTerminal reports whether the decided Phase is terminal.
func (d JobStateDecision) IsTerminal() bool {
	return isJobFinished(d.Phase)
}

// decideJobState is a pure decision function (P2/P3) that maps all current
// observations of a Job to its next state, conditions, and requeue interval.
func decideJobState(in JobStateInput) JobStateDecision {
	// Rule 1: Never leave a terminal phase.
	if isJobFinished(in.CurrentPhase) {
		return JobStateDecision{
			Kind:         JobDecisionKeepTerminal,
			Phase:        in.CurrentPhase,
			WorkerStatus: in.WorkerStatus,
			Reason:       "AlreadyTerminal",
			Message:      "Job is already in a terminal phase",
		}
	}

	// Rule 2: Pending / Queued / Running Jobs without a worker JobID yet.
	if in.JobID == "" {
		return decidePreJobIDState(in)
	}

	// Rule 3: Worker explicitly returned 404 Not Found for this JobID -> lost.
	if in.WorkerReachable && in.WorkerNotFound {
		return JobStateDecision{
			Kind:            JobDecisionLost,
			Phase:           kubeadpv1alpha1.JobPhaseFailed,
			WorkerStatus:    "lost",
			Reason:          kubeadpv1alpha1.ReasonJobLost,
			Message:         fmt.Sprintf("Job %s was not found on worker", in.JobID),
			WorkerReachable: boolPtr(true),
		}
	}

	// Rule 4: Worker returned a terminal status -> adopt terminal outcome.
	if in.WorkerReachable && isTerminalJobStatus(in.WorkerStatus) {
		phase := kubeadpv1alpha1.JobPhaseCompleted
		if in.WorkerStatus == "lost" {
			phase = kubeadpv1alpha1.JobPhaseFailed
		}
		return JobStateDecision{
			Kind:            JobDecisionTerminal,
			Phase:           phase,
			WorkerStatus:    in.WorkerStatus,
			Reason:          workerStatusReason(in.WorkerStatus),
			Message:         fmt.Sprintf("Worker reported terminal status %s", in.WorkerStatus),
			WorkerReachable: boolPtr(true),
		}
	}

	// Rule 5: Detect worker restart via boot_id change.
	bootChanged := in.AgentBootID != "" && in.ObservedBootID != "" && in.AgentBootID != in.ObservedBootID

	// Rule 6: Worker unreachable.
	if !in.WorkerReachable {
		return decideUnreachableJobState(in, bootChanged)
	}

	// Rule 7: Worker is reachable and says "running" (or non-terminal).
	return decideReachableRunningJobState(in, bootChanged)
}

func decidePreJobIDState(in JobStateInput) JobStateDecision {
	if in.AgentNotFound && in.AgentMissingDuration > JobUnreachableGrace {
		return JobStateDecision{
			Kind:         JobDecisionSubmitFailed,
			Phase:        kubeadpv1alpha1.JobPhaseFailed,
			WorkerStatus: "lost",
			Reason:       kubeadpv1alpha1.ReasonAgentError,
			Message:      "Referenced Agent was not found beyond grace period",
		}
	}

	if in.CurrentPhase == kubeadpv1alpha1.JobPhaseQueued {
		if in.AgentSuspended || !in.AgentReady {
			return JobStateDecision{
				Kind:         JobDecisionQueued,
				Phase:        kubeadpv1alpha1.JobPhaseQueued,
				Reason:       kubeadpv1alpha1.ReasonAgentServerNotReady,
				Message:      "Waiting for Agent to become ready",
				RequeueAfter: JobMaxRequeueInterval,
			}
		}
		return JobStateDecision{
			Kind:         JobDecisionQueued,
			Phase:        kubeadpv1alpha1.JobPhaseQueued,
			Reason:       kubeadpv1alpha1.ReasonCapacityAvailable,
			Message:      "Job queued for admission",
			RequeueAfter: DefaultQueuedRequeueDelay,
		}
	}

	// Running without JobID: check submit pod.
	if in.CurrentPhase == kubeadpv1alpha1.JobPhaseRunning && !in.HasAttach {
		if !in.SubmitPodExists {
			refAge := in.SubmitPodAge
			if refAge == 0 && in.StartTime != nil {
				refAge = in.Now.Sub(*in.StartTime)
			}
			if refAge > JobLivenessGrace {
				return JobStateDecision{
					Kind:         JobDecisionSubmitFailed,
					Phase:        kubeadpv1alpha1.JobPhaseFailed,
					WorkerStatus: "lost",
					Reason:       kubeadpv1alpha1.ReasonPodNotFound,
					Message:      "Submit pod not found before worker job ID was reported",
				}
			}
			return JobStateDecision{
				Kind:         JobDecisionUnverified,
				Phase:        kubeadpv1alpha1.JobPhaseRunning,
				Reason:       "AwaitingSubmitPod",
				Message:      "Waiting for submit pod to appear",
				Unverified:   true,
				RequeueAfter: JobFastPollInterval,
			}
		}

		if in.SubmitPodPhase == corev1.PodFailed {
			return JobStateDecision{
				Kind:         JobDecisionSubmitFailed,
				Phase:        kubeadpv1alpha1.JobPhaseFailed,
				WorkerStatus: "lost",
				Reason:       kubeadpv1alpha1.ReasonSubmitFailed,
				Message:      "Submit pod failed before reporting a worker job ID",
			}
		}

		if in.SubmitPodPhase == corev1.PodSucceeded && in.SubmitPodAge > JobLivenessGrace {
			return JobStateDecision{
				Kind:         JobDecisionSubmitFailed,
				Phase:        kubeadpv1alpha1.JobPhaseFailed,
				WorkerStatus: "lost",
				Reason:       kubeadpv1alpha1.ReasonSubmitFailed,
				Message:      "Submit pod exited without reporting a worker job ID",
			}
		}

		return JobStateDecision{
			Kind:         JobDecisionUnverified,
			Phase:        kubeadpv1alpha1.JobPhaseRunning,
			Reason:       "AwaitingJobID",
			Message:      "Waiting for submit pod to report worker job ID",
			Unverified:   true,
			RequeueAfter: JobFastPollInterval,
		}
	}

	return JobStateDecision{
		Kind:         JobDecisionPending,
		Phase:        kubeadpv1alpha1.JobPhasePending,
		Reason:       "Pending",
		Message:      "Job is pending initialization",
		RequeueAfter: JobDefaultPollInterval,
	}
}

func decideUnreachableJobState(in JobStateInput, bootChanged bool) JobStateDecision {
	unreachableDur := time.Duration(0)
	if in.UnreachableSince != nil {
		unreachableDur = in.Now.Sub(*in.UnreachableSince)
	} else if in.ObservedAt != nil {
		unreachableDur = in.Now.Sub(*in.ObservedAt)
	} else if in.StartTime != nil {
		unreachableDur = in.Now.Sub(*in.StartTime)
	} else if !in.CreatedAt.IsZero() {
		unreachableDur = in.Now.Sub(in.CreatedAt)
	}

	// Beyond unreachableGrace when both agent is not ready AND persistence is off -> lost.
	if unreachableDur > JobUnreachableGrace && !in.AgentReady && !in.AgentPersistence {
		return JobStateDecision{
			Kind:            JobDecisionLost,
			Phase:           kubeadpv1alpha1.JobPhaseFailed,
			WorkerStatus:    "lost",
			Reason:          kubeadpv1alpha1.ReasonJobLost,
			Message:         fmt.Sprintf("Job %s lost: worker unreachable beyond grace period without persistence", in.JobID),
			SyncStale:       in.WorkerSupportsLiveness,
			WorkerReachable: boolPtr(false),
		}
	}

	// Liveness-capable worker: boot_id changed without persistence -> lost after livenessGrace.
	if in.WorkerSupportsLiveness && bootChanged && !in.AgentPersistence && unreachableDur > JobLivenessGrace {
		return JobStateDecision{
			Kind:            JobDecisionLost,
			Phase:           kubeadpv1alpha1.JobPhaseFailed,
			WorkerStatus:    "lost",
			Reason:          kubeadpv1alpha1.ReasonJobLost,
			Message:         fmt.Sprintf("Job %s lost: worker restarted without persistence and is unreachable", in.JobID),
			SyncStale:       true,
			WorkerReachable: boolPtr(false),
		}
	}

	// Absolute staleness ceiling: unreachable > maxStaleness (10m) -> lost.
	if unreachableDur > JobMaxStaleness {
		return JobStateDecision{
			Kind:            JobDecisionLost,
			Phase:           kubeadpv1alpha1.JobPhaseFailed,
			WorkerStatus:    "lost",
			Reason:          kubeadpv1alpha1.ReasonJobLost,
			Message:         fmt.Sprintf("Job %s lost: worker unreachable beyond max staleness", in.JobID),
			SyncStale:       true,
			WorkerReachable: boolPtr(false),
		}
	}

	return JobStateDecision{
		Kind:            JobDecisionUnreachable,
		Phase:           kubeadpv1alpha1.JobPhaseRunning,
		WorkerStatus:    in.WorkerStatus,
		Reason:          kubeadpv1alpha1.ReasonWorkerUnreachable,
		Message:         "Worker API is currently unreachable",
		SyncStale:       unreachableDur > JobLivenessGrace,
		Unverified:      in.WorkerSupportsLiveness,
		WorkerReachable: boolPtr(false),
		RequeueAfter:    workerSyncRetryDelay,
	}
}

func decideReachableRunningJobState(in JobStateInput, bootChanged bool) JobStateDecision {
	// Legacy workers do not emit liveness/boot_id: trust the worker's reported running status.
	if !in.WorkerSupportsLiveness {
		return JobStateDecision{
			Kind:            JobDecisionRunningVerified,
			Phase:           kubeadpv1alpha1.JobPhaseRunning,
			WorkerStatus:    "running",
			Reason:          "RunningLegacyWorker",
			Message:         "Worker reported job running",
			WorkerReachable: boolPtr(true),
			RequeueAfter:    JobDefaultPollInterval,
		}
	}

	// Evaluate explicit liveness evidence. Absent fields mean "unknown", never "false".
	explicitDead := false
	explicitAlive := false
	freshActivity := false
	stalledActivity := false

	// busyChild is true when the worker reports positive busy-child evidence
	// (at least one live descendant). A busy child is strong evidence the job
	// is working even when its activity log is idle, so an idle job with a
	// busy child must never be treated as stalled (per spec).
	busyChild := false

	if in.Liveness != nil {
		if in.Liveness.PIDAlive != nil && !*in.Liveness.PIDAlive {
			explicitDead = true
		}
		if in.Liveness.PIDStartTimeMatch != nil && !*in.Liveness.PIDStartTimeMatch {
			explicitDead = true
		}
		if in.Liveness.PIDAlive != nil && *in.Liveness.PIDAlive &&
			(in.Liveness.PIDStartTimeMatch == nil || *in.Liveness.PIDStartTimeMatch) {
			explicitAlive = true
		}
		if in.Liveness.HasBusyChild != nil {
			if *in.Liveness.HasBusyChild {
				busyChild = true
			}
		}
		if in.Liveness.LastActivityAt != nil {
			stallThreshold := effectiveStallThreshold(in.StallPolicy)
			actAge := in.Now.Sub(*in.Liveness.LastActivityAt)
			if actAge <= stallThreshold {
				freshActivity = true
			} else {
				stalledActivity = true
			}
		}
	}

	// A busy child overrides idle activity: the job is not stalled.
	if busyChild {
		stalledActivity = false
		freshActivity = true
	}

	// Explicit negative liveness -> job process is dead even if worker still says running.
	if explicitDead {
		return JobStateDecision{
			Kind:            JobDecisionLost,
			Phase:           kubeadpv1alpha1.JobPhaseFailed,
			WorkerStatus:    "lost",
			Reason:          kubeadpv1alpha1.ReasonJobLost,
			Message:         fmt.Sprintf("Job %s lost: worker reports process is no longer alive", in.JobID),
			WorkerReachable: boolPtr(true),
		}
	}

	// How long has this Job been unverified?
	unverifiedDur := time.Duration(0)
	if in.UnverifiedSince != nil {
		unverifiedDur = in.Now.Sub(*in.UnverifiedSince)
	} else if in.ObservedAt != nil {
		unverifiedDur = in.Now.Sub(*in.ObservedAt)
	} else if in.StartTime != nil {
		unverifiedDur = in.Now.Sub(*in.StartTime)
	} else if !in.CreatedAt.IsZero() {
		unverifiedDur = in.Now.Sub(in.CreatedAt)
	}

	// If boot_id changed and we do NOT have positive liveness, verify for livenessGrace (30s) then mark lost.
	if bootChanged && !explicitAlive {
		if unverifiedDur > JobLivenessGrace {
			return JobStateDecision{
				Kind:            JobDecisionLost,
				Phase:           kubeadpv1alpha1.JobPhaseFailed,
				WorkerStatus:    "lost",
				Reason:          kubeadpv1alpha1.ReasonJobLost,
				Message:         fmt.Sprintf("Job %s lost after worker restart", in.JobID),
				SyncStale:       true,
				WorkerReachable: boolPtr(true),
			}
		}
		return JobStateDecision{
			Kind:            JobDecisionUnverified,
			Phase:           kubeadpv1alpha1.JobPhaseRunning,
			WorkerStatus:    "running",
			Reason:          "VerifyingAfterRestart",
			Message:         "Verifying job liveness after worker restart",
			Unverified:      true,
			WorkerReachable: boolPtr(true),
			RequeueAfter:    JobFastPollInterval,
		}
	}

	// Positive liveness evidence.
	if explicitAlive {
		if stalledActivity {
			return decideStalledJobState(in)
		}
		pollInterval := runningPollInterval(in, busyChild)
		// Recovered from a stall: worker activity resumed. Cancel any pending
		// backoff wait but keep the attempt bookkeeping.
		if in.Stall != nil && (in.Stall.Phase == StallPhaseWaiting || in.Stall.Phase == StallPhaseRestarting) && in.StallPolicy != nil && in.StallPolicy.Enabled {
			return JobStateDecision{
				Kind:            JobDecisionRunningVerified,
				Phase:           kubeadpv1alpha1.JobPhaseRunning,
				WorkerStatus:    "running",
				Reason:          "RunningVerified",
				Message:         "Worker confirmed job process is alive",
				WorkerReachable: boolPtr(true),
				RequeueAfter:    pollInterval,
				StallRecovered:  true,
				StallPhase:      StallPhaseRecovered,
				StallMessage:    "Job resumed activity after being stalled",
			}
		}
		return JobStateDecision{
			Kind:            JobDecisionRunningVerified,
			Phase:           kubeadpv1alpha1.JobPhaseRunning,
			WorkerStatus:    "running",
			Reason:          "RunningVerified",
			Message:         "Worker confirmed job process is alive",
			WorkerReachable: boolPtr(true),
			RequeueAfter:    pollInterval,
		}
	}

	// Liveness struct absent or PIDAlive unknown: check fresh activity.
	if freshActivity {
		pollInterval := runningPollInterval(in, busyChild)
		if in.Stall != nil && (in.Stall.Phase == StallPhaseWaiting || in.Stall.Phase == StallPhaseRestarting) && in.StallPolicy != nil && in.StallPolicy.Enabled {
			return JobStateDecision{
				Kind:            JobDecisionRunningVerified,
				Phase:           kubeadpv1alpha1.JobPhaseRunning,
				WorkerStatus:    "running",
				Reason:          "RunningActivityObserved",
				Message:         "Worker reported recent job activity",
				WorkerReachable: boolPtr(true),
				RequeueAfter:    pollInterval,
				StallRecovered:  true,
				StallPhase:      StallPhaseRecovered,
				StallMessage:    "Job resumed activity after being stalled",
			}
		}
		return JobStateDecision{
			Kind:            JobDecisionRunningVerified,
			Phase:           kubeadpv1alpha1.JobPhaseRunning,
			WorkerStatus:    "running",
			Reason:          "RunningActivityObserved",
			Message:         "Worker reported recent job activity",
			WorkerReachable: boolPtr(true),
			RequeueAfter:    pollInterval,
		}
	}

	// No positive liveness evidence yet: allow up to maxStaleness (10m),
	// flagging WorkerSyncStale after livenessGrace (30s).
	if unverifiedDur > JobMaxStaleness {
		return JobStateDecision{
			Kind:            JobDecisionLost,
			Phase:           kubeadpv1alpha1.JobPhaseFailed,
			WorkerStatus:    "lost",
			Reason:          kubeadpv1alpha1.ReasonJobLost,
			Message:         fmt.Sprintf("Job %s lost: no positive liveness evidence within max staleness", in.JobID),
			SyncStale:       true,
			WorkerReachable: boolPtr(true),
		}
	}

	return JobStateDecision{
		Kind:            JobDecisionUnverified,
		Phase:           kubeadpv1alpha1.JobPhaseRunning,
		WorkerStatus:    "running",
		Reason:          "LivenessUnverified",
		Message:         "Job is running without positive liveness evidence",
		SyncStale:       unverifiedDur > JobLivenessGrace,
		Unverified:      true,
		WorkerReachable: boolPtr(true),
		RequeueAfter:    JobFastPollInterval,
	}
}

// effectiveStallThreshold returns the resolved stall threshold for a Job,
// falling back to JobStallThreshold when no positive policy threshold is set.
func effectiveStallThreshold(policy *ResolvedStallPolicy) time.Duration {
	if policy != nil && policy.Threshold > 0 {
		return policy.Threshold
	}
	return JobStallThreshold
}

// runningPollInterval returns the requeue delay for a healthy Running Job,
// shortening JobDefaultPollInterval when a short stallPolicy.threshold would
// otherwise expire before the next poll.
func runningPollInterval(in JobStateInput, busyChild bool) time.Duration {
	if busyChild || in.Liveness == nil || in.Liveness.LastActivityAt == nil {
		return JobDefaultPollInterval
	}
	remaining := effectiveStallThreshold(in.StallPolicy) - in.Now.Sub(*in.Liveness.LastActivityAt)
	if remaining >= 0 && remaining < JobDefaultPollInterval {
		return remaining + time.Millisecond
	}
	return JobDefaultPollInterval
}

// decideStalledJobState drives the stall-recovery state machine for a Job
// whose process is alive but idle (no busy child) for longer than the
// threshold. It is pure; the persisted status.Stall feeds the current phase.
//
// Phases (status.Stall.Phase):
//   - "":    first/next stall -> enter Waiting (backoff pending).
//   - Waiting: still stalled. Before NextActionAt -> keep waiting; at or after
//     NextActionAt -> if Attempt < MaxRetries issue a retry (Restarting,
//     StallAct=true, Attempt++), else abort (Phase Aborted, StallAct=true with
//     the terminal phase stemming from the caller).
//   - Recovered/Restarting -> carried in by the caller (recovery handled
//     earlier); here a fresh stall after recovery restarts the backoff.
//
// Activity that resumes (handled before this function) cancels the wait via
// the StallRecovered decision. This function never resets Attempt: a stall
// that recurs after a recovery continues at the next attempt count.
func decideStalledJobState(in JobStateInput) JobStateDecision {
	base := JobStateDecision{
		Kind:            JobDecisionStalled,
		Phase:           kubeadpv1alpha1.JobPhaseRunning,
		WorkerStatus:    "running",
		Reason:          "JobStalled",
		Message:         fmt.Sprintf("Job %s process is alive without recent activity", in.JobID),
		Stalled:         true,
		WorkerReachable: boolPtr(true),
		RequeueAfter:    JobMaxRequeueInterval,
	}

	// Policy disabled (or absent): warning-only, today's behaviour.
	if in.StallPolicy == nil || !in.StallPolicy.Enabled {
		return base
	}

	policy := *in.StallPolicy
	attempt := int32(0)
	if in.Stall != nil {
		attempt = in.Stall.Attempt
	}

	// Not yet waiting (first stall, or a fresh stall after recovery/backoff
	// completed): enter Waiting and start the backoff timer for this attempt.
	if in.Stall == nil || in.Stall.Phase == "" || in.Stall.Phase == StallPhaseRecovered {
		next := in.Now.Add(stallBackoffDelay(attempt, policy))
		base.StallPhase = StallPhaseWaiting
		base.StallAttempt = attempt
		base.StallNextActionAt = &next
		base.StallMessage = fmt.Sprintf("Job %s stalled (attempt %d of %d); acting at %s",
			in.JobID, attempt+1, policy.MaxRetries, next.Format(time.RFC3339))
		base.StallRequeueAfter = stallBackoffDelay(attempt, policy)
		return base
	}

	// Restarting phase: the previous retry was issued; on a continuing stall
	// the backoff for the next attempt starts when the retry lands (the
	// caller re-enters Waiting). Treat a still-stalled Restarting job as
	// waiting at the current attempt unless the retry was already issued.
	if in.Stall.Phase == StallPhaseRestarting && attempt > 0 {
		// The prior action (stop-run-and-retry) was taken; if the job is
		// STILL reported stalled this is the next stall episode: wait for the
		// backoff of the next attempt, then act again.
		next := in.Now.Add(stallBackoffDelay(attempt, policy))
		base.StallPhase = StallPhaseWaiting
		base.StallAttempt = attempt
		base.StallNextActionAt = &next
		base.StallMessage = fmt.Sprintf("Job %s stalled again (attempt %d of %d); acting at %s",
			in.JobID, attempt+1, policy.MaxRetries, next.Format(time.RFC3339))
		base.StallRequeueAfter = stallBackoffDelay(attempt, policy)
		return base
	}

	// Waiting with an existing backoff deadline.
	nextActionAt := in.Now
	if in.Stall.NextActionAt != nil {
		nextActionAt = in.Stall.NextActionAt.Time
	}

	if in.Now.Before(nextActionAt) {
		// Still within the backoff wait: keep waiting, wake at the deadline.
		remaining := nextActionAt.Sub(in.Now)
		base.StallPhase = StallPhaseWaiting
		base.StallAttempt = attempt
		base.StallNextActionAt = &nextActionAt
		base.StallMessage = fmt.Sprintf("Job %s stalled (attempt %d of %d); acting at %s",
			in.JobID, attempt+1, policy.MaxRetries, nextActionAt.Format(time.RFC3339))
		base.StallRequeueAfter = remaining
		return base
	}

	// Backoff elapsed and the job is still stalled: act.
	if attempt < policy.MaxRetries {
		// Stop-run-and-retry: phase Restarting, next attempt.
		base.StallAct = true
		base.StallPhase = StallPhaseRestarting
		base.StallAttempt = attempt + 1
		base.StallNextActionAt = nil
		base.StallMessage = fmt.Sprintf("Job %s is stalled; stopping run and retrying (attempt %d of %d)",
			in.JobID, attempt+1, policy.MaxRetries)
		base.RequeueAfter = JobFastPollInterval
		return base
	}

	// MaxRetries exhausted: abort. The caller maps this to Failed/Completed
	// with reason JobStalled; here we only signal the action.
	base.StallAct = true
	base.StallPhase = StallPhaseAborted
	base.StallAttempt = attempt
	base.StallNextActionAt = nil
	base.StallMessage = fmt.Sprintf("Job %s aborted after %d stalled attempts",
		in.JobID, policy.MaxRetries)
	base.RequeueAfter = JobDefaultPollInterval
	return base
}
