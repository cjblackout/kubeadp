// Copyright Contributors to the kubeadp project

package controller

import (
	"fmt"
	"time"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

const (
	// JobLivenessGrace is how long a Running Job without positive liveness
	// evidence (or after a worker boot_id change) is given to report liveness
	// before being flagged unverified or marked lost.
	JobLivenessGrace = 30 * time.Second

	// JobUnreachableGrace is how long a Job waits for a missing Agent before it fails.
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
	CreatedAt        time.Time
	StartTime        *time.Time
	ObservedAt       *time.Time
	ObservedBootID   string
	UnreachableSince *time.Time
	UnverifiedSince  *time.Time

	AgentReady           bool
	AgentSuspended       bool
	AgentNotFound        bool
	AgentMissingDuration time.Duration
	AgentBootID          string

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
	JobDecisionPaused          JobDecisionKind = "Paused"
	JobDecisionUnverified      JobDecisionKind = "Unverified"
	JobDecisionUnreachable     JobDecisionKind = "Unreachable"
	JobDecisionStalled         JobDecisionKind = "Stalled"
	JobDecisionTerminal        JobDecisionKind = "Terminal"
	JobDecisionLost            JobDecisionKind = "Lost"
	JobDecisionQueued          JobDecisionKind = "Queued"
	JobDecisionPending         JobDecisionKind = "Pending"
	JobDecisionSubmitFailed    JobDecisionKind = "SubmitFailed"
	JobDecisionInterrupted     JobDecisionKind = "Interrupted"
	JobDecisionWaitingCreds    JobDecisionKind = "WaitingCredentials"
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
			Message:         fmt.Sprintf("The agent has no record of job %s", in.JobID),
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
			Message:         fmt.Sprintf("The agent reported terminal status %s", in.WorkerStatus),
			WorkerReachable: boolPtr(true),
		}
	}

	// Rule 5: Detect worker restart via boot_id change.
	bootChanged := in.AgentBootID != "" && in.ObservedBootID != "" && in.AgentBootID != in.ObservedBootID

	// Rule 6: Worker unreachable.
	if !in.WorkerReachable {
		return decideUnreachableJobState(in)
	}

	// Rule 6b: Worker reports paused -> keep non-terminal Running phase,
	// preserve WorkerStatus="paused", do not flag unverified, lost, or stalled.
	if in.WorkerStatus == workerStatusPaused {
		return JobStateDecision{
			Kind:            JobDecisionPaused,
			Phase:           kubeadpv1alpha1.JobPhaseRunning,
			WorkerStatus:    workerStatusPaused,
			Reason:          "Paused",
			Message:         "Job is paused",
			WorkerReachable: boolPtr(true),
			RequeueAfter:    JobDefaultPollInterval,
		}
	}

	// Rule 6c: Worker reports interrupted -> keep the non-terminal Running phase
	// and the slot. An interrupt cuts the running turn without ending the job:
	// the worktree and conversation are preserved and the job waits for a message
	// or a retry (the worker reports the attempt as terminal "interrupted", which
	// Rule 4 must NOT treat as a finished job, so it is matched here, before the
	// reachable-running fallback would mark the dead process lost).
	if in.WorkerStatus == workerStatusInterrupted {
		return JobStateDecision{
			Kind:            JobDecisionInterrupted,
			Phase:           kubeadpv1alpha1.JobPhaseRunning,
			WorkerStatus:    workerStatusInterrupted,
			Reason:          "Interrupted",
			Message:         "The job's running turn was interrupted; it waits for a message or a retry",
			WorkerReachable: boolPtr(true),
			RequeueAfter:    JobDefaultPollInterval,
		}
	}

	// Rule 6d: Worker reports waiting -> keep the non-terminal Running phase and
	// the slot. A job that was interrupted by a restart of the agent pod is not
	// at its end: it is waiting for its per-run credentials to be (re-)delivered,
	// after which it resumes in the same conversation and worktree. The worker
	// reports this as the non-terminal status "waiting", which Rule 4 must NOT
	// treat as a finished job (it is not a terminal worker status) and which must
	// be matched here, before the reachable-running fallback would mark the dead
	// process lost. Keeping the Job Running is what keeps the credential
	// re-delivery in the loop, and the slot stays with the job.
	if in.WorkerStatus == workerStatusWaiting {
		return JobStateDecision{
			Kind:            JobDecisionWaitingCreds,
			Phase:           kubeadpv1alpha1.JobPhaseRunning,
			WorkerStatus:    workerStatusWaiting,
			Reason:          "WaitingCredentials",
			Message:         "Waiting for per-run credentials after a restart of the agent; the job resumes in the same conversation and worktree",
			WorkerReachable: boolPtr(true),
			RequeueAfter:    JobDefaultPollInterval,
		}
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
			Reason:       kubeadpv1alpha1.ReasonAgentNotFound,
			Message:      "Referenced Agent was not found; refusing to retry",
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

	return JobStateDecision{
		Kind:         JobDecisionPending,
		Phase:        kubeadpv1alpha1.JobPhasePending,
		Reason:       "Pending",
		Message:      "Job is pending initialization",
		RequeueAfter: JobDefaultPollInterval,
	}
}

func decideUnreachableJobState(in JobStateInput) JobStateDecision {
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

	// An unreachable worker is never a "lost" job. Every Agent is persistent:
	// its job rows survive restarts and the Job only converges to its persisted
	// outcome once the worker reports again. A worker that is down for a while
	// (for example a node restart during an upgrade) must not fail a job that is
	// still running; instead keep retrying and report SyncStale/Unverified until
	// the worker answers. Lost is reserved for a reachable worker that explicitly
	// says it does not know the job (Rule 3) or for a failed submit (pre-JobID).

	return JobStateDecision{
		Kind:            JobDecisionUnreachable,
		Phase:           kubeadpv1alpha1.JobPhaseRunning,
		WorkerStatus:    in.WorkerStatus,
		Reason:          kubeadpv1alpha1.ReasonWorkerUnreachable,
		Message:         "The agent does not answer",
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
			Message:         "The agent reported the job running",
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
			Message:         fmt.Sprintf("Job %s lost: the agent reports the process is no longer alive", in.JobID),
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
				Message:         fmt.Sprintf("Job %s lost after an agent restart", in.JobID),
				SyncStale:       true,
				WorkerReachable: boolPtr(true),
			}
		}
		return JobStateDecision{
			Kind:            JobDecisionUnverified,
			Phase:           kubeadpv1alpha1.JobPhaseRunning,
			WorkerStatus:    "running",
			Reason:          "VerifyingAfterRestart",
			Message:         "Verifying job liveness after an agent restart",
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
				Message:         "The agent confirmed the job process is alive",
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
			Message:         "The agent confirmed the job process is alive",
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
				Message:         "The agent reported recent job activity",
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
			Message:         "The agent reported recent job activity",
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
