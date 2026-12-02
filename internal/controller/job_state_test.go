// Copyright Contributors to the kubeadp project

package controller

import (
	"fmt"
	"math/rand"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"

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
			wantPhase: kubeadpv1alpha1.JobPhaseFailed,
			wantKind:  JobDecisionSubmitFailed,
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
					PIDAlive:       ptrBool(true),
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

	// Matrix expansion across worker status x liveness x reachability x age x persistence.
	workerStatuses := []string{"running", "done", "failed", "incomplete", "quota-exhausted", "killed", "self-terminated", "lost"}
	livenessModes := []string{"legacy", "absent", "alive", "dead"}
	reachabilities := []bool{true, false}
	ages := []time.Duration{5 * time.Second, 45 * time.Second, 6 * time.Minute, 12 * time.Minute}
	persistences := []bool{true, false}

	for _, ws := range workerStatuses {
		for _, lm := range livenessModes {
			for _, reach := range reachabilities {
				for _, age := range ages {
					for _, pers := range persistences {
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
							AgentPersistence:       pers,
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
							if age > JobMaxStaleness {
								wantPhase = kubeadpv1alpha1.JobPhaseFailed
								wantKind = JobDecisionLost
							} else {
								// AgentReady is true in this matrix, so unreachableGrace (!AgentReady && !AgentPersistence) does not fire.
								wantPhase = kubeadpv1alpha1.JobPhaseRunning
								wantKind = JobDecisionUnreachable
								needQueue = true
							}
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
							name:             fmt.Sprintf("ws=%s/liv=%s/reach=%v/age=%s/pers=%v", ws, lm, reach, age, pers),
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
	}

	// Pre-JobID submit pod combinations.
	podPhases := []corev1.PodPhase{corev1.PodPending, corev1.PodRunning, corev1.PodSucceeded, corev1.PodFailed}
	for _, pp := range podPhases {
		for _, age := range []time.Duration{10 * time.Second, 45 * time.Second} {
			in := JobStateInput{
				Now:             now,
				CurrentPhase:    kubeadpv1alpha1.JobPhaseRunning,
				SubmitPodExists: true,
				SubmitPodPhase:  pp,
				SubmitPodAge:    age,
			}
			wantPhase := kubeadpv1alpha1.JobPhaseRunning
			wantKind := JobDecisionUnverified
			needQueue := true
			if pp == corev1.PodFailed || (pp == corev1.PodSucceeded && age > JobLivenessGrace) {
				wantPhase = kubeadpv1alpha1.JobPhaseFailed
				wantKind = JobDecisionSubmitFailed
				needQueue = false
			}
			cases = append(cases, testCase{
				name:             fmt.Sprintf("preJobID/podPhase=%s/age=%s", pp, age),
				in:               in,
				wantPhase:        wantPhase,
				wantKind:         wantKind,
				wantMaxRequeue:   JobMaxRequeueInterval,
				wantNonZeroQueue: needQueue,
			})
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
		persistence := rng.Intn(2) == 0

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
				AgentPersistence:       persistence,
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
