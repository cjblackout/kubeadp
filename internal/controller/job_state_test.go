// Copyright Contributors to the kubeadp project

package controller

import (
	"fmt"
	"math/rand"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestDecideJobState_Table(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	ptrBool := func(b bool) *bool { return &b }
	ptrTime := func(d time.Duration) *time.Time {
		ts := now.Add(-d)
		return &ts
	}

	type testCase struct {
		name             string
		in               JobStateInput
		wantPhase        kubeadpv1alpha1.JobPhase
		wantKind         JobDecisionKind
		wantReason       string
		wantSyncStale    *bool
		wantStalled      *bool
		wantMaxRequeue   time.Duration
		wantNonZeroQueue bool
	}

	cases := []testCase{
		// Terminal phases never leave terminal.
		{
			name: "completed stays completed even if worker says running",
			in: JobStateInput{
				Now:                    now,
				CurrentPhase:           kubeadpv1alpha1.JobPhaseCompleted,
				JobID:                  "job-1",
				WorkerSupportsLiveness: true,
				WorkerReachable:        true,
				WorkerStatus:           "running",
			},
			wantPhase: kubeadpv1alpha1.JobPhaseCompleted,
			wantKind:  JobDecisionKeepTerminal,
		},
		{
			name: "failed stays failed even if worker says done",
			in: JobStateInput{
				Now:                    now,
				CurrentPhase:           kubeadpv1alpha1.JobPhaseFailed,
				JobID:                  "job-1",
				WorkerSupportsLiveness: true,
				WorkerReachable:        true,
				WorkerStatus:           "done",
			},
			wantPhase: kubeadpv1alpha1.JobPhaseFailed,
			wantKind:  JobDecisionKeepTerminal,
		},
		// Legacy worker (WorkerSupportsLiveness=false): running for 1h stays Running, no stale condition.
		{
			name: "legacy worker running for 1h stays running with no stale condition",
			in: JobStateInput{
				Now:                    now,
				CurrentPhase:           kubeadpv1alpha1.JobPhaseRunning,
				JobID:                  "job-legacy-1h",
				CreatedAt:              now.Add(-1 * time.Hour),
				StartTime:              ptrTime(1 * time.Hour),
				ObservedAt:             ptrTime(1 * time.Hour),
				WorkerSupportsLiveness: false,
				WorkerReachable:        true,
				WorkerStatus:           "running",
			},
			wantPhase:        kubeadpv1alpha1.JobPhaseRunning,
			wantKind:         JobDecisionRunningVerified,
			wantSyncStale:    ptrBool(false),
			wantMaxRequeue:   JobMaxRequeueInterval,
			wantNonZeroQueue: true,
		},
		{
			name: "legacy worker 404 marks lost",
			in: JobStateInput{
				Now:                    now,
				CurrentPhase:           kubeadpv1alpha1.JobPhaseRunning,
				JobID:                  "job-legacy-404",
				WorkerSupportsLiveness: false,
				WorkerReachable:        true,
				WorkerNotFound:         true,
			},
			wantPhase: kubeadpv1alpha1.JobPhaseFailed,
			wantKind:  JobDecisionLost,
		},
		// Queued/Pending jobs keep waiting when Agent is unready, fail only when Agent missing > grace.
		{
			name: "queued job keeps waiting even after 30m when agent not ready",
			in: JobStateInput{
				Now:          now,
				CurrentPhase: kubeadpv1alpha1.JobPhaseQueued,
				CreatedAt:    now.Add(-30 * time.Minute),
				AgentReady:   false,
			},
			wantPhase:        kubeadpv1alpha1.JobPhaseQueued,
			wantKind:         JobDecisionQueued,
			wantMaxRequeue:   JobMaxRequeueInterval,
			wantNonZeroQueue: true,
		},
		{
			name: "queued job fails when agent not found beyond grace",
			in: JobStateInput{
				Now:                  now,
				CurrentPhase:         kubeadpv1alpha1.JobPhaseQueued,
				CreatedAt:            now.Add(-10 * time.Minute),
				AgentNotFound:        true,
				AgentMissingDuration: 6 * time.Minute,
			},
			wantPhase:  kubeadpv1alpha1.JobPhaseFailed,
			wantKind:   JobDecisionSubmitFailed,
			wantReason: kubeadpv1alpha1.ReasonAgentNotFound,
		},
		// Worker 404 -> lost.
		{
			name: "worker not found marks job lost",
			in: JobStateInput{
				Now:                    now,
				CurrentPhase:           kubeadpv1alpha1.JobPhaseRunning,
				JobID:                  "job-404",
				WorkerSupportsLiveness: true,
				WorkerReachable:        true,
				WorkerNotFound:         true,
			},
			wantPhase: kubeadpv1alpha1.JobPhaseFailed,
			wantKind:  JobDecisionLost,
		},
		// Explicit negative liveness -> lost immediately.
		{
			name: "pid_alive false marks job lost immediately",
			in: JobStateInput{
				Now:                    now,
				CurrentPhase:           kubeadpv1alpha1.JobPhaseRunning,
				JobID:                  "job-dead",
				WorkerSupportsLiveness: true,
				WorkerReachable:        true,
				WorkerStatus:           "running",
				Liveness:               &WorkerLiveness{PIDAlive: ptrBool(false)},
			},
			wantPhase: kubeadpv1alpha1.JobPhaseFailed,
			wantKind:  JobDecisionLost,
		},
		{
			name: "pid_start_time_match false marks job lost immediately",
			in: JobStateInput{
				Now:                    now,
				CurrentPhase:           kubeadpv1alpha1.JobPhaseRunning,
				JobID:                  "job-reused-pid",
				WorkerSupportsLiveness: true,
				WorkerReachable:        true,
				WorkerStatus:           "running",
				Liveness:               &WorkerLiveness{PIDAlive: ptrBool(true), PIDStartTimeMatch: ptrBool(false)},
			},
			wantPhase: kubeadpv1alpha1.JobPhaseFailed,
			wantKind:  JobDecisionLost,
		},
		// Positive liveness with fresh activity -> RunningVerified.
		{
			name: "positive liveness with fresh activity",
			in: JobStateInput{
				Now:                    now,
				CurrentPhase:           kubeadpv1alpha1.JobPhaseRunning,
				JobID:                  "job-ok",
				WorkerSupportsLiveness: true,
				WorkerReachable:        true,
				WorkerStatus:           "running",
				Liveness: &WorkerLiveness{
					PIDAlive:          ptrBool(true),
					PIDStartTimeMatch: ptrBool(true),
					LastActivityAt:    ptrTime(10 * time.Second),
				},
			},
			wantPhase:        kubeadpv1alpha1.JobPhaseRunning,
			wantKind:         JobDecisionRunningVerified,
			wantMaxRequeue:   JobMaxRequeueInterval,
			wantNonZeroQueue: true,
		},
		// Stalled activity (> 20m) with alive PID -> Stalled.
		{
			name: "alive pid with no activity for 25m is stalled",
			in: JobStateInput{
				Now:                    now,
				CurrentPhase:           kubeadpv1alpha1.JobPhaseRunning,
				JobID:                  "job-stalled",
				WorkerSupportsLiveness: true,
				WorkerReachable:        true,
				WorkerStatus:           "running",
				Liveness: &WorkerLiveness{
					PIDAlive:       boolPtr(true),
					LastActivityAt: ptrTime(25 * time.Minute),
				},
			},
			wantPhase:        kubeadpv1alpha1.JobPhaseRunning,
			wantKind:         JobDecisionStalled,
			wantStalled:      ptrBool(true),
			wantMaxRequeue:   JobMaxRequeueInterval,
			wantNonZeroQueue: true,
		},
		// Boot ID changed -> verify within 30s, lost after 30s.
		{
			name: "boot_id changed within livenessGrace verifies",
			in: JobStateInput{
				Now:                    now,
				CurrentPhase:           kubeadpv1alpha1.JobPhaseRunning,
				JobID:                  "job-boot",
				ObservedBootID:         "boot-1",
				AgentBootID:            "boot-2",
				UnverifiedSince:        ptrTime(10 * time.Second),
				WorkerSupportsLiveness: true,
				WorkerReachable:        true,
				WorkerStatus:           "running",
			},
			wantPhase:        kubeadpv1alpha1.JobPhaseRunning,
			wantKind:         JobDecisionUnverified,
			wantMaxRequeue:   JobMaxRequeueInterval,
			wantNonZeroQueue: true,
		},
		{
			name: "boot_id changed past livenessGrace marks lost",
			in: JobStateInput{
				Now:                    now,
				CurrentPhase:           kubeadpv1alpha1.JobPhaseRunning,
				JobID:                  "job-boot-expired",
				ObservedBootID:         "boot-1",
				AgentBootID:            "boot-2",
				UnverifiedSince:        ptrTime(35 * time.Second),
				WorkerSupportsLiveness: true,
				WorkerReachable:        true,
				WorkerStatus:           "running",
			},
			wantPhase:     kubeadpv1alpha1.JobPhaseFailed,
			wantKind:      JobDecisionLost,
			wantSyncStale: ptrBool(true),
		},
	}

	// Matrix expansion across worker status x liveness x reachability x age.
	workerStatuses := []string{"running", "done", "failed", "incomplete", "quota-exhausted", "killed", "self-terminated", "lost"}
	livenessModes := []string{"legacy", "absent", "alive", "dead"}
	reachabilities := []bool{true, false}
	ages := []time.Duration{5 * time.Second, 45 * time.Second, 6 * time.Minute, 12 * time.Minute}

	for _, ws := range workerStatuses {
		for _, lm := range livenessModes {
			for _, reach := range reachabilities {
				for _, age := range ages {
					supportsLiv := lm != "legacy"
					var liv *WorkerLiveness
					switch lm {
					case "alive":
						liv = &WorkerLiveness{PIDAlive: ptrBool(true), PIDStartTimeMatch: ptrBool(true), LastActivityAt: ptrTime(5 * time.Second)}
					case "dead":
						liv = &WorkerLiveness{PIDAlive: ptrBool(false)}
					}
					in := JobStateInput{
						Now:                    now,
						CurrentPhase:           kubeadpv1alpha1.JobPhaseRunning,
						JobID:                  "job-matrix",
						CreatedAt:              now.Add(-age),
						StartTime:              ptrTime(age),
						ObservedAt:             ptrTime(age),
						UnreachableSince:       ptrTime(age),
						UnverifiedSince:        ptrTime(age),
						AgentReady:             true,
						WorkerSupportsLiveness: supportsLiv,
						WorkerReachable:        reach,
						WorkerStatus:           ws,
						Liveness:               liv,
					}
					var wantPhase kubeadpv1alpha1.JobPhase
					var wantKind JobDecisionKind
					var needQueue bool
					switch {
					case reach && isTerminalJobStatus(ws):
						wantKind = JobDecisionTerminal
						if ws == "lost" {
							wantPhase = kubeadpv1alpha1.JobPhaseFailed
						} else {
							wantPhase = kubeadpv1alpha1.JobPhaseCompleted
						}
					case !reach:
						// An unreachable worker is never lost, no matter how long
						// it has been down: lost requires a reachable worker that
						// does not know the job. Keep retrying as Unreachable.
						wantPhase = kubeadpv1alpha1.JobPhaseRunning
						wantKind = JobDecisionUnreachable
						needQueue = true
					case !supportsLiv:
						wantPhase = kubeadpv1alpha1.JobPhaseRunning
						wantKind = JobDecisionRunningVerified
						needQueue = true
					case lm == "dead":
						wantPhase = kubeadpv1alpha1.JobPhaseFailed
						wantKind = JobDecisionLost
					case lm == "alive":
						wantPhase = kubeadpv1alpha1.JobPhaseRunning
						wantKind = JobDecisionRunningVerified
						needQueue = true
					default: // absent liveness on liveness-capable worker
						if age > JobMaxStaleness {
							wantPhase = kubeadpv1alpha1.JobPhaseFailed
							wantKind = JobDecisionLost
						} else {
							wantPhase = kubeadpv1alpha1.JobPhaseRunning
							wantKind = JobDecisionUnverified
							needQueue = true
						}
					}
					cases = append(cases, testCase{
						name:             fmt.Sprintf("ws=%s/liv=%s/reach=%v/age=%s", ws, lm, reach, age),
						in:               in,
						wantPhase:        wantPhase,
						wantKind:         wantKind,
						wantMaxRequeue:   JobMaxRequeueInterval,
						wantNonZeroQueue: needQueue,
					})
				}
			}
		}
	}

	if len(cases) < 60 {
		t.Fatalf("expected at least 60 table cases, got %d", len(cases))
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := decideJobState(tc.in)
			if got.Phase != tc.wantPhase {
				t.Fatalf("Phase = %q, want %q (decision=%+v)", got.Phase, tc.wantPhase, got)
			}
			if got.Kind != tc.wantKind {
				t.Fatalf("Kind = %q, want %q (decision=%+v)", got.Kind, tc.wantKind, got)
			}
			if tc.wantReason != "" && got.Reason != tc.wantReason {
				t.Fatalf("Reason = %q, want %q (decision=%+v)", got.Reason, tc.wantReason, got)
			}
			if tc.wantSyncStale != nil && got.SyncStale != *tc.wantSyncStale {
				t.Fatalf("SyncStale = %v, want %v", got.SyncStale, *tc.wantSyncStale)
			}
			if tc.wantStalled != nil && got.Stalled != *tc.wantStalled {
				t.Fatalf("Stalled = %v, want %v", got.Stalled, *tc.wantStalled)
			}
			if tc.wantNonZeroQueue {
				if got.RequeueAfter <= 0 || got.RequeueAfter > tc.wantMaxRequeue {
					t.Fatalf("RequeueAfter = %s, want (0, %s]", got.RequeueAfter, tc.wantMaxRequeue)
				}
			}
		})
	}
}

// TestDecideJobState_AlwaysPersistent covers the always-persistent semantics:
// a worker restart (boot_id change) or a transient unreachable window never
// loses a running Job — only an agent that is gone (not ready) beyond the
// unreachable grace, or absolute staleness, does.
func TestDecideJobState_AlwaysPersistent(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	ptrTime := func(d time.Duration) *time.Time {
		ts := now.Add(-d)
		return &ts
	}

	base := JobStateInput{
		Now:                    now,
		CurrentPhase:           kubeadpv1alpha1.JobPhaseRunning,
		JobID:                  "job-persistent",
		CreatedAt:              now.Add(-time.Hour),
		StartTime:              ptrTime(time.Hour),
		ObservedAt:             ptrTime(time.Hour),
		ObservedBootID:         "boot-1",
		UnreachableSince:       ptrTime(45 * time.Second),
		AgentBootID:            "boot-2",
		AgentReady:             true,
		WorkerSupportsLiveness: true,
		WorkerReachable:        false,
	}

	// Worker restarted (boot id changed) and briefly unreachable: the Job stays
	// running/unreachable — never lost.
	dec := decideJobState(base)
	if dec.Kind != JobDecisionUnreachable || dec.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Fatalf("restart must not lose the job: kind=%s phase=%s", dec.Kind, dec.Phase)
	}

	// Same, but the agent is gone (not ready) for a long time: still never lost —
	// the job keeps waiting for the worker to report again.
	gone := base
	gone.AgentReady = false
	gone.UnreachableSince = ptrTime(6 * time.Minute)
	dec = decideJobState(gone)
	if dec.Kind != JobDecisionUnreachable || dec.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Fatalf("agent gone beyond grace must stay unreachable, never lost: kind=%s phase=%s", dec.Kind, dec.Phase)
	}

	// Within the grace period the agent-gone case still waits.
	young := base
	young.AgentReady = false
	dec = decideJobState(young)
	if dec.Kind != JobDecisionUnreachable {
		t.Fatalf("agent gone within grace must stay unreachable: kind=%s", dec.Kind)
	}

	// Absolute staleness still never loses the job: only a reachable worker
	// that reports the job missing (or a failed submit) can mark it lost.
	stale := base
	stale.UnreachableSince = ptrTime(JobMaxStaleness + time.Minute)
	dec = decideJobState(stale)
	if dec.Kind != JobDecisionUnreachable {
		t.Fatalf("staleness must not lose the job: kind=%s", dec.Kind)
	}
}

func TestDecideJobState_StallPolicy(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	ptrBool := func(b bool) *bool { return &b }

	policy := func(jobLevel, workerLevel, clusterLevel *kubeadpv1alpha1.StallPolicy) *ResolvedStallPolicy {
		r := resolveStallPolicy(jobLevel, workerLevel, clusterLevel)
		return &r
	}

	stallStatus := func(phase string, attempt int32, nextActionAt *time.Time) *kubeadpv1alpha1.JobStallStatus {
		var next *metav1.Time
		if nextActionAt != nil {
			next = &metav1.Time{Time: *nextActionAt}
		}
		return &kubeadpv1alpha1.JobStallStatus{Phase: phase, Attempt: attempt, NextActionAt: next}
	}

	stalledInput := func(mut func(*JobStateInput)) JobStateInput {
		in := JobStateInput{
			Now:                    now,
			CurrentPhase:           kubeadpv1alpha1.JobPhaseRunning,
			JobID:                  "job-stall",
			WorkerSupportsLiveness: true,
			WorkerReachable:        true,
			WorkerStatus:           "running",
			StallPolicy:            policy(nil, nil, nil),
			Liveness: &WorkerLiveness{
				PIDAlive:       ptrBool(true),
				LastActivityAt: ptrTimeFrom(now, -25*time.Minute),
			},
		}
		if mut != nil {
			mut(&in)
		}
		return in
	}

	cases := []struct {
		name       string
		in         JobStateInput
		wantPhase  kubeadpv1alpha1.JobPhase
		wantKind   JobDecisionKind
		wantStall  bool
		wantAct    bool
		wantRecov  bool
		wantStallP string
		wantAtt    int32
		wantMsg    func(string) bool
	}{
		{
			name:       "policy disabled keeps warning-only stalled",
			in:         stalledInput(func(in *JobStateInput) { in.StallPolicy = policy(ptrPolicy(false, nil), nil, nil) }),
			wantPhase:  kubeadpv1alpha1.JobPhaseRunning,
			wantKind:   JobDecisionStalled,
			wantStall:  true,
			wantStallP: "",
		},
		{
			name:       "nil policy is disabled (warning-only)",
			in:         stalledInput(func(in *JobStateInput) { in.StallPolicy = nil }),
			wantPhase:  kubeadpv1alpha1.JobPhaseRunning,
			wantKind:   JobDecisionStalled,
			wantStall:  true,
			wantStallP: "",
		},
		{
			name:       "first stall enters waiting with backoff",
			in:         stalledInput(nil),
			wantPhase:  kubeadpv1alpha1.JobPhaseRunning,
			wantKind:   JobDecisionStalled,
			wantStall:  true,
			wantStallP: StallPhaseWaiting,
			wantAtt:    0,
			wantMsg: func(m string) bool {
				return m == "Job job-stall stalled (attempt 1 of 2); acting at 2026-12-02T12:01:00Z"
			},
		},
		{
			name: "restart survives: waiting with persisted next action not yet due",
			in: stalledInput(func(in *JobStateInput) {
				in.Stall = stallStatus(StallPhaseWaiting, 0, ptrTimeFrom(now, 5*time.Minute))
			}),
			wantPhase:  kubeadpv1alpha1.JobPhaseRunning,
			wantKind:   JobDecisionStalled,
			wantStall:  true,
			wantStallP: StallPhaseWaiting,
			wantAtt:    0,
		},
		{
			name: "backoff elapsed still stalled acts (restarting attempt 1)",
			in: stalledInput(func(in *JobStateInput) {
				in.Stall = stallStatus(StallPhaseWaiting, 0, ptrTimeFrom(now, -1*time.Minute))
			}),
			wantPhase:  kubeadpv1alpha1.JobPhaseRunning,
			wantKind:   JobDecisionStalled,
			wantStall:  true,
			wantAct:    true,
			wantStallP: StallPhaseRestarting,
			wantAtt:    1,
			wantMsg: func(m string) bool {
				return m == "Job job-stall is stalled; stopping run and retrying (attempt 1 of 2)"
			},
		},
		{
			name: "second backoff elapsed acts (restarting attempt 2)",
			in: stalledInput(func(in *JobStateInput) {
				in.Stall = stallStatus(StallPhaseWaiting, 1, ptrTimeFrom(now, -1*time.Minute))
			}),
			wantPhase:  kubeadpv1alpha1.JobPhaseRunning,
			wantKind:   JobDecisionStalled,
			wantStall:  true,
			wantAct:    true,
			wantStallP: StallPhaseRestarting,
			wantAtt:    2,
			wantMsg: func(m string) bool {
				return m == "Job job-stall is stalled; stopping run and retrying (attempt 2 of 2)"
			},
		},
		{
			name: "max retries exhausted aborts",
			in: stalledInput(func(in *JobStateInput) {
				in.Stall = stallStatus(StallPhaseWaiting, 2, ptrTimeFrom(now, -1*time.Minute))
			}),
			wantPhase:  kubeadpv1alpha1.JobPhaseRunning,
			wantKind:   JobDecisionStalled,
			wantStall:  true,
			wantAct:    true,
			wantStallP: StallPhaseAborted,
			wantAtt:    2,
			wantMsg: func(m string) bool {
				return m == "Job job-stall aborted after 2 stalled attempts"
			},
		},
		{
			name: "still stalled after a retry re-enters waiting for next backoff",
			in: stalledInput(func(in *JobStateInput) {
				in.Stall = stallStatus(StallPhaseRestarting, 1, nil)
			}),
			wantPhase:  kubeadpv1alpha1.JobPhaseRunning,
			wantKind:   JobDecisionStalled,
			wantStall:  true,
			wantStallP: StallPhaseWaiting,
			wantAtt:    1,
			wantMsg: func(m string) bool {
				return m == "Job job-stall stalled again (attempt 2 of 2); acting at 2026-12-02T12:02:00Z"
			},
		},
		{
			name: "stall with zero max retries aborts immediately",
			in: stalledInput(func(in *JobStateInput) {
				in.StallPolicy = policy(ptrPolicy(true, func(sp *kubeadpv1alpha1.StallPolicy) {
					sp.MaxRetries = ptrInt32(0)
				}), nil, nil)
				in.Stall = stallStatus(StallPhaseWaiting, 0, ptrTimeFrom(now, -1*time.Minute))
			}),
			wantPhase:  kubeadpv1alpha1.JobPhaseRunning,
			wantKind:   JobDecisionStalled,
			wantStall:  true,
			wantAct:    true,
			wantStallP: StallPhaseAborted,
			wantAtt:    0,
			wantMsg: func(m string) bool {
				return m == "Job job-stall aborted after 0 stalled attempts"
			},
		},
		{
			name: "activity during waiting recovers",
			in: stalledInput(func(in *JobStateInput) {
				in.Stall = stallStatus(StallPhaseWaiting, 0, ptrTimeFrom(now, 5*time.Minute))
				in.Liveness = &WorkerLiveness{
					PIDAlive:          ptrBool(true),
					PIDStartTimeMatch: ptrBool(true),
					LastActivityAt:    ptrTimeFrom(now, -5*time.Second),
				}
			}),
			wantPhase:  kubeadpv1alpha1.JobPhaseRunning,
			wantKind:   JobDecisionRunningVerified,
			wantRecov:  true,
			wantStallP: StallPhaseRecovered,
		},
		{
			name: "idle with busy child is not stalled",
			in: stalledInput(func(in *JobStateInput) {
				in.Liveness = &WorkerLiveness{
					PIDAlive:       boolPtr(true),
					LastActivityAt: ptrTimeFrom(now, -25*time.Minute),
					HasBusyChild:   ptrBool(true),
					ChildCount:     ptrInt32(1),
				}
			}),
			wantPhase: kubeadpv1alpha1.JobPhaseRunning,
			wantKind:  JobDecisionRunningVerified,
			wantStall: false,
		},
		{
			name: "idle with busy child during waiting recovers (not stalled)",
			in: stalledInput(func(in *JobStateInput) {
				in.Stall = stallStatus(StallPhaseWaiting, 0, ptrTimeFrom(now, 5*time.Minute))
				in.Liveness = &WorkerLiveness{
					PIDAlive:       boolPtr(true),
					LastActivityAt: ptrTimeFrom(now, -25*time.Minute),
					HasBusyChild:   ptrBool(true),
					ChildCount:     ptrInt32(2),
				}
			}),
			wantPhase:  kubeadpv1alpha1.JobPhaseRunning,
			wantKind:   JobDecisionRunningVerified,
			wantRecov:  true,
			wantStallP: StallPhaseRecovered,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := decideJobState(tc.in)
			if got.Phase != tc.wantPhase {
				t.Fatalf("Phase = %q, want %q (decision=%+v)", got.Phase, tc.wantPhase, got)
			}
			if got.Kind != tc.wantKind {
				t.Fatalf("Kind = %q, want %q (decision=%+v)", got.Kind, tc.wantKind, got)
			}
			if got.Stalled != tc.wantStall {
				t.Fatalf("Stalled = %v, want %v (decision=%+v)", got.Stalled, tc.wantStall, got)
			}
			if got.StallAct != tc.wantAct {
				t.Fatalf("StallAct = %v, want %v (decision=%+v)", got.StallAct, tc.wantAct, got)
			}
			if got.StallRecovered != tc.wantRecov {
				t.Fatalf("StallRecovered = %v, want %v (decision=%+v)", got.StallRecovered, tc.wantRecov, got)
			}
			if got.StallPhase != tc.wantStallP {
				t.Fatalf("StallPhase = %q, want %q (decision=%+v)", got.StallPhase, tc.wantStallP, got)
			}
			if got.StallAttempt != tc.wantAtt {
				t.Fatalf("StallAttempt = %d, want %d (decision=%+v)", got.StallAttempt, tc.wantAtt, got)
			}
			if tc.wantMsg != nil && !tc.wantMsg(got.StallMessage) {
				t.Fatalf("StallMessage = %q, want match (decision=%+v)", got.StallMessage, got)
			}
		})
	}
}

func TestDecideJobState_StallPolicy_BackoffSequence(t *testing.T) {
	ptrDur := func(d time.Duration) *metav1.Duration { return &metav1.Duration{Duration: d} }
	ptrBool := func(b bool) *bool { return &b }

	// Non-standard backoff: 30s doubling to max 4m.
	sp := &kubeadpv1alpha1.StallPolicy{
		Enabled:    ptrBool(true),
		Backoff:    ptrDur(30 * time.Second),
		BackoffMax: ptrDur(4 * time.Minute),
		MaxRetries: ptrInt32(3),
	}
	res := resolveStallPolicy(sp, nil, nil)

	if got, want := stallBackoffDelay(0, res), 30*time.Second; got != want {
		t.Fatalf("backoff(0) = %s, want %s", got, want)
	}
	if got, want := stallBackoffDelay(1, res), 60*time.Second; got != want {
		t.Fatalf("backoff(1) = %s, want %s", got, want)
	}
	if got, want := stallBackoffDelay(2, res), 2*time.Minute; got != want {
		t.Fatalf("backoff(2) = %s, want %s", got, want)
	}
	// Capped at BackoffMax.
	if got, want := stallBackoffDelay(3, res), 4*time.Minute; got != want {
		t.Fatalf("backoff(3) = %s, want %s", got, want)
	}
	if got, want := stallBackoffDelay(10, res), 4*time.Minute; got != want {
		t.Fatalf("backoff(10) = %s, want %s", got, want)
	}

	// Precedence: job overrides cluster workerDefaults per-field.
	cluster := &kubeadpv1alpha1.StallPolicy{Enabled: ptrBool(false), Backoff: ptrDur(5 * time.Minute)}
	job := &kubeadpv1alpha1.StallPolicy{Enabled: ptrBool(true)}
	merged := resolveStallPolicy(job, nil, cluster)
	if !merged.Enabled {
		t.Fatalf("job-level enabled should win over cluster disabled")
	}
	if merged.Backoff != 5*time.Minute {
		t.Fatalf("cluster-level backoff should fill in when job does not set it, got %s", merged.Backoff)
	}
}

func ptrPolicy(enabled bool, mut func(*kubeadpv1alpha1.StallPolicy)) *kubeadpv1alpha1.StallPolicy {
	sp := &kubeadpv1alpha1.StallPolicy{Enabled: &enabled}
	if mut != nil {
		mut(sp)
	}
	return sp
}

func ptrInt32(v int32) *int32 { return &v }

func ptrTimeFrom(base time.Time, d time.Duration) *time.Time {
	ts := base.Add(d)
	return &ts
}

func TestDecideJobState_Property(t *testing.T) {
	const runs = 600
	const maxSteps = 200
	rng := rand.New(rand.NewSource(42))
	ptrBool := func(b bool) *bool { return &b }

	for run := 0; run < runs; run++ {
		base := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
		now := base
		phase := kubeadpv1alpha1.JobPhaseRunning
		jobID := "job-prop"
		observedBoot := "boot-0"
		agentBoot := "boot-0"
		supportsLiveness := rng.Intn(2) == 0
		var unreachableSince *time.Time
		var unverifiedSince *time.Time

		terminalReached := false
		for step := 0; step < maxSteps; step++ {
			now = now.Add(15 * time.Second)
			reachable := rng.Intn(4) != 0
			notFound := reachable && rng.Intn(20) == 0
			if supportsLiveness && rng.Intn(15) == 0 {
				agentBoot = fmt.Sprintf("boot-%d", step+1)
			}

			ws := "running"
			if reachable && rng.Intn(10) == 0 {
				ws = []string{"done", "failed", "killed", "self-terminated"}[rng.Intn(4)]
			}

			var liv *WorkerLiveness
			if supportsLiveness && reachable && ws == "running" {
				switch rng.Intn(4) {
				case 0:
					liv = &WorkerLiveness{PIDAlive: ptrBool(false)}
				case 1:
					if step < 10 {
						ts := now.Add(-2 * time.Second)
						liv = &WorkerLiveness{PIDAlive: ptrBool(true), PIDStartTimeMatch: ptrBool(true), LastActivityAt: &ts}
					}
				}
			}

			if !reachable && unreachableSince == nil {
				ts := now
				unreachableSince = &ts
			} else if reachable {
				unreachableSince = nil
			}
			if (liv == nil || liv.PIDAlive == nil || !*liv.PIDAlive) && unverifiedSince == nil {
				ts := now
				unverifiedSince = &ts
			} else if liv != nil && liv.PIDAlive != nil && *liv.PIDAlive {
				unverifiedSince = nil
			}

			dec := decideJobState(JobStateInput{
				Now:                    now,
				CurrentPhase:           phase,
				JobID:                  jobID,
				CreatedAt:              base,
				StartTime:              &base,
				ObservedAt:             &base,
				ObservedBootID:         observedBoot,
				UnreachableSince:       unreachableSince,
				UnverifiedSince:        unverifiedSince,
				AgentReady:             reachable,
				AgentBootID:            agentBoot,
				WorkerSupportsLiveness: supportsLiveness,
				WorkerReachable:        reachable,
				WorkerNotFound:         notFound,
				WorkerStatus:           ws,
				Liveness:               liv,
			})

			if terminalReached && dec.Phase != phase {
				t.Fatalf("run %d step %d: left terminal phase %s -> %s", run, step, phase, dec.Phase)
			}
			if !dec.IsTerminal() && (dec.RequeueAfter <= 0 || dec.RequeueAfter > JobMaxRequeueInterval) {
				t.Fatalf("run %d step %d: non-terminal decision has invalid RequeueAfter=%s", run, step, dec.RequeueAfter)
			}
			phase = dec.Phase
			if dec.IsTerminal() {
				terminalReached = true
			}
			if reachable && !notFound {
				observedBoot = agentBoot
			}
		}
		if supportsLiveness && !terminalReached {
			t.Fatalf("run %d (liveness-capable): did not reach terminal phase within %d steps", run, maxSteps)
		}
	}
}

func TestDecideJobStateStallThreshold(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)

	thresholdPolicy := func(d time.Duration) *kubeadpv1alpha1.StallPolicy {
		return &kubeadpv1alpha1.StallPolicy{
			Threshold: &metav1.Duration{Duration: d},
		}
	}

	cases := []struct {
		name           string
		jobPolicy      *kubeadpv1alpha1.StallPolicy
		workerPolicy   *kubeadpv1alpha1.StallPolicy
		clusterPolicy  *kubeadpv1alpha1.StallPolicy
		nilPolicy      bool
		activityAge    time.Duration
		busyChild      *bool
		wantKind       JobDecisionKind
		wantMaxRequeue time.Duration
	}{
		{
			name:        "shorter threshold (2m) flags stall at 3m",
			jobPolicy:   thresholdPolicy(2 * time.Minute),
			activityAge: 3 * time.Minute,
			wantKind:    JobDecisionStalled,
		},
		{
			name:        "shorter threshold (2m) stays running at 1m",
			jobPolicy:   thresholdPolicy(2 * time.Minute),
			activityAge: 1 * time.Minute,
			wantKind:    JobDecisionRunningVerified,
		},
		{
			name:           "very short threshold (2s) caps requeue to honour threshold in time",
			jobPolicy:      thresholdPolicy(2 * time.Second),
			activityAge:    0,
			wantKind:       JobDecisionRunningVerified,
			wantMaxRequeue: 2*time.Second + time.Millisecond,
		},
		{
			name:        "longer threshold (45m) stays running at 25m",
			jobPolicy:   thresholdPolicy(45 * time.Minute),
			activityAge: 25 * time.Minute,
			wantKind:    JobDecisionRunningVerified,
		},
		{
			name:        "longer threshold (45m) flags stall at 50m",
			jobPolicy:   thresholdPolicy(45 * time.Minute),
			activityAge: 50 * time.Minute,
			wantKind:    JobDecisionStalled,
		},
		{
			name:        "busy child overrides short threshold (2m) at 5m",
			jobPolicy:   thresholdPolicy(2 * time.Minute),
			activityAge: 5 * time.Minute,
			busyChild:   boolPtr(true),
			wantKind:    JobDecisionRunningVerified,
		},
		{
			name:          "layered resolution: job overrides agent and cluster",
			jobPolicy:     thresholdPolicy(5 * time.Minute),
			workerPolicy:  thresholdPolicy(15 * time.Minute),
			clusterPolicy: thresholdPolicy(30 * time.Minute),
			activityAge:   6 * time.Minute,
			wantKind:      JobDecisionStalled,
		},
		{
			name:          "layered resolution: agent overrides cluster",
			workerPolicy:  thresholdPolicy(15 * time.Minute),
			clusterPolicy: thresholdPolicy(30 * time.Minute),
			activityAge:   16 * time.Minute,
			wantKind:      JobDecisionStalled,
		},
		{
			name:          "layered resolution: cluster workerDefaults applies when job and agent unset",
			clusterPolicy: thresholdPolicy(30 * time.Minute),
			activityAge:   25 * time.Minute,
			wantKind:      JobDecisionRunningVerified,
		},
		{
			name:        "nil policy falls back to built-in 20m default",
			nilPolicy:   true,
			activityAge: 25 * time.Minute,
			wantKind:    JobDecisionStalled,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var resolved *ResolvedStallPolicy
			if !tc.nilPolicy {
				p := resolveStallPolicy(tc.jobPolicy, tc.workerPolicy, tc.clusterPolicy)
				resolved = &p
			}
			dec := decideJobState(JobStateInput{
				Now:                    now,
				CurrentPhase:           kubeadpv1alpha1.JobPhaseRunning,
				JobID:                  "job-threshold",
				WorkerSupportsLiveness: true,
				WorkerReachable:        true,
				WorkerStatus:           "running",
				StallPolicy:            resolved,
				Liveness: &WorkerLiveness{
					PIDAlive:       boolPtr(true),
					HasBusyChild:   tc.busyChild,
					LastActivityAt: ptrTimeFrom(now, -tc.activityAge),
				},
			})
			if dec.Kind != tc.wantKind {
				t.Fatalf("Kind = %s, want %s (reason=%s msg=%s)", dec.Kind, tc.wantKind, dec.Reason, dec.Message)
			}
			if tc.wantMaxRequeue > 0 && (dec.RequeueAfter <= 0 || dec.RequeueAfter > tc.wantMaxRequeue) {
				t.Fatalf("RequeueAfter = %s, want (0, %s]", dec.RequeueAfter, tc.wantMaxRequeue)
			}
		})
	}
}

func TestDecideJobStatePaused(t *testing.T) {
	now := time.Now().UTC()
	staleActivity := now.Add(-2 * time.Hour)
	dead := false
	policy := resolveStallPolicy(nil, nil, nil)

	dec := decideJobState(JobStateInput{
		Now:                    now,
		CurrentPhase:           kubeadpv1alpha1.JobPhaseRunning,
		JobID:                  "job-paused-1",
		WorkerSupportsLiveness: true,
		WorkerReachable:        true,
		WorkerStatus:           "paused",
		ObservedBootID:         "boot-old",
		AgentBootID:            "boot-new",
		StallPolicy:            &policy,
		Liveness: &WorkerLiveness{
			PIDAlive:       &dead,
			LastActivityAt: &staleActivity,
		},
	})

	if dec.Kind != JobDecisionPaused {
		t.Fatalf("Kind = %s, want %s", dec.Kind, JobDecisionPaused)
	}
	if dec.IsTerminal() {
		t.Fatalf("paused decision must not be terminal, got phase %s", dec.Phase)
	}
	if dec.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Fatalf("Phase = %s, want %s", dec.Phase, kubeadpv1alpha1.JobPhaseRunning)
	}
	if dec.WorkerStatus != "paused" {
		t.Fatalf("WorkerStatus = %q, want %q", dec.WorkerStatus, "paused")
	}
	if dec.Stalled || dec.StallAct || dec.Unverified || dec.SyncStale {
		t.Fatalf("paused decision must not flag stalled/unverified/stale: %+v", dec)
	}
	if dec.RequeueAfter <= 0 {
		t.Fatalf("RequeueAfter = %s, want > 0", dec.RequeueAfter)
	}
}

// An interrupted job keeps its non-terminal Running phase and its slot: the
// worker reports the attempt as terminal "interrupted" (the process is gone),
// but the Job is not finished -- it waits for a message or a retry. The dead
// process must NOT be marked lost or stalled, and the decision must not be
// terminal.
func TestDecideJobStateInterrupted(t *testing.T) {
	now := time.Now().UTC()
	dead := false
	policy := resolveStallPolicy(nil, nil, nil)

	dec := decideJobState(JobStateInput{
		Now:                    now,
		CurrentPhase:           kubeadpv1alpha1.JobPhaseRunning,
		JobID:                  "job-interrupted-1",
		WorkerSupportsLiveness: true,
		WorkerReachable:        true,
		WorkerStatus:           "interrupted",
		ObservedBootID:         "boot-old",
		AgentBootID:            "boot-new",
		StallPolicy:            &policy,
		Liveness: &WorkerLiveness{
			// The interrupt killed the run's process: it is no longer alive.
			PIDAlive: &dead,
		},
	})

	if dec.Kind != JobDecisionInterrupted {
		t.Fatalf("Kind = %s, want %s", dec.Kind, JobDecisionInterrupted)
	}
	if dec.IsTerminal() {
		t.Fatalf("interrupted decision must not be terminal, got phase %s", dec.Phase)
	}
	if dec.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Fatalf("Phase = %s, want %s", dec.Phase, kubeadpv1alpha1.JobPhaseRunning)
	}
	if dec.WorkerStatus != "interrupted" {
		t.Fatalf("WorkerStatus = %q, want %q", dec.WorkerStatus, "interrupted")
	}
	if dec.Stalled || dec.StallAct || dec.Unverified || dec.SyncStale {
		t.Fatalf("interrupted decision must not flag stalled/unverified/stale: %+v", dec)
	}
	if dec.RequeueAfter <= 0 {
		t.Fatalf("RequeueAfter = %s, want > 0", dec.RequeueAfter)
	}
}

// A job that is waiting for its per-run credentials to be (re-)delivered after a
// restart of the agent pod is not at its end: the operator keeps the non-terminal
// Running phase and the slot (like interrupted, not like paused), so the
// credential re-delivery stays in the loop. The dead process must NOT be marked
// lost, stalled, or terminal.
func TestDecideJobStateWaiting(t *testing.T) {
	now := time.Now().UTC()
	dead := false
	policy := resolveStallPolicy(nil, nil, nil)

	dec := decideJobState(JobStateInput{
		Now:                    now,
		CurrentPhase:           kubeadpv1alpha1.JobPhaseRunning,
		JobID:                  "job-waiting-1",
		WorkerSupportsLiveness: true,
		WorkerReachable:        true,
		WorkerStatus:           "waiting",
		ObservedBootID:         "boot-old",
		AgentBootID:            "boot-new",
		StallPolicy:            &policy,
		Liveness: &WorkerLiveness{
			// The restart killed the run's process: it is no longer alive, which
			// is exactly why the reachable-running fallback would mark it lost.
			PIDAlive: &dead,
		},
	})

	if dec.Kind != JobDecisionWaitingCreds {
		t.Fatalf("Kind = %s, want %s", dec.Kind, JobDecisionWaitingCreds)
	}
	if dec.IsTerminal() {
		t.Fatalf("waiting decision must not be terminal, got phase %s", dec.Phase)
	}
	if dec.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Fatalf("Phase = %s, want %s", dec.Phase, kubeadpv1alpha1.JobPhaseRunning)
	}
	if dec.WorkerStatus != "waiting" {
		t.Fatalf("WorkerStatus = %q, want %q", dec.WorkerStatus, "waiting")
	}
	if dec.Stalled || dec.StallAct || dec.Unverified || dec.SyncStale {
		t.Fatalf("waiting decision must not flag stalled/unverified/stale: %+v", dec)
	}
	if dec.RequeueAfter <= 0 {
		t.Fatalf("RequeueAfter = %s, want > 0", dec.RequeueAfter)
	}
}

// "waiting" is not a terminal worker status, so Rule 4 must not adopt it as a
// finished job (a dead process would otherwise be read as the end).
func TestWaitingIsNotTerminalJobStatus(t *testing.T) {
	if isTerminalJobStatus("waiting") {
		t.Fatal("'waiting' must not be treated as a terminal worker status")
	}
	// and it must not be confused with a paused job, which releases its slot.
	if workerStatusWaiting == workerStatusPaused {
		t.Fatal("waiting and paused must be distinct worker statuses")
	}
}

// An interrupted job holds its slot exactly like a running one: the scheduler
// must keep counting it against the Agent's capacity while it waits for a
// message or a retry, whereas a paused job releases its slot.
func TestHoldsRunningSlot(t *testing.T) {
	interruptedJob := &kubeadpv1alpha1.Job{
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{
				Status: "interrupted",
			},
		},
	}
	runningJob := &kubeadpv1alpha1.Job{
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{
				Status: "running",
			},
		},
	}
	pausedJob := &kubeadpv1alpha1.Job{
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{
				Status: "paused",
			},
		},
	}
	waitingJob := &kubeadpv1alpha1.Job{
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{
				Status: "waiting",
			},
		},
	}
	if !holdsRunningSlot(runningJob) {
		t.Fatal("a running job must hold its slot")
	}
	if !holdsRunningSlot(interruptedJob) {
		t.Fatal("an interrupted job must hold its slot")
	}
	if !holdsRunningSlot(waitingJob) {
		t.Fatal("a job waiting for credentials after a restart must keep its slot")
	}
	if holdsRunningSlot(pausedJob) {
		t.Fatal("a paused job must not hold its slot")
	}
}

func TestConsumesSlotForResumeOnPausedJob(t *testing.T) {
	pausedJob := &kubeadpv1alpha1.Job{
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{
				Status: "paused",
			},
		},
	}
	runningJob := &kubeadpv1alpha1.Job{
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{
				Status: "running",
			},
		},
	}
	resumeReq := kubeadpv1alpha1.JobActionRequest{ID: "r1", Type: "resume"}
	if !consumesSlot(pausedJob, resumeReq) {
		t.Fatal("resume on a paused job must consume a slot")
	}
	if consumesSlot(runningJob, resumeReq) {
		t.Fatal("resume on a running job must not consume a slot")
	}
}

func TestIsJobTimedOutSkipsPausedJob(t *testing.T) {
	old := metav1.NewTime(time.Now().Add(-2 * time.Hour))
	job := &kubeadpv1alpha1.Job{
		Spec: kubeadpv1alpha1.JobSpec{
			Timeout: &metav1.Duration{Duration: 30 * time.Minute},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:     kubeadpv1alpha1.JobPhaseRunning,
			StartTime: &old,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{
				Status: "paused",
			},
		},
	}
	if isJobTimedOut(job) {
		t.Fatal("paused job must not time out while paused")
	}
}

func TestTrackPausedTimeKeepsPauseOutOfTimeout(t *testing.T) {
	start := metav1.NewTime(time.Now().Add(-10 * time.Minute))
	pause := metav1.NewTime(start.Add(2 * time.Minute))
	resume := metav1.NewTime(pause.Add(7 * time.Minute))
	job := &kubeadpv1alpha1.Job{}
	job.Spec.Timeout = &metav1.Duration{Duration: 5 * time.Minute}
	job.Status.StartTime = &start
	w := ensureWorkerStatus(job)

	w.Status = workerStatusPaused
	trackPausedTime(job, w, pause)
	trackPausedTime(job, w, metav1.NewTime(pause.Add(time.Minute)))
	if w.PausedAt == nil || !w.PausedAt.Equal(&pause) {
		t.Fatalf("pausedAt = %v, want the first time the pause was seen", w.PausedAt)
	}
	if isJobTimedOut(job) {
		t.Fatal("a paused job must not time out")
	}

	w.Status = "running"
	trackPausedTime(job, w, resume)
	if w.PausedAt != nil {
		t.Fatal("pausedAt must be cleared when the job runs again")
	}
	if got := job.Status.StartTime.Sub(start.Time); got != 7*time.Minute {
		t.Fatalf("startTime moved by %s, want the length of the pause", got)
	}
	if isJobTimedOut(job) {
		t.Fatal("3 minutes of run time must not exceed a timeout of 5 minutes")
	}
}
