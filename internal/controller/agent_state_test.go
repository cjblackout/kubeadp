// Copyright Contributors to the kubeadp project

package controller

import (
	"testing"
	"time"
)

func TestDecideAgentState(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	staleTime := now.Add(-5 * time.Minute)
	freshTime := now.Add(-10 * time.Second)

	tests := []struct {
		name            string
		in              AgentStateInput
		wantReady       bool
		wantSyncStale   bool
		wantVersionSkew bool
		wantRequeueJobs bool
	}{
		{
			name: "healthy ready agent",
			in: AgentStateInput{
				Now:             now,
				DeploymentReady: true,
				WorkerReachable: true,
				PodUID:          "uid-1",
				ObservedPodUID:  "uid-1",
				WorkerBootID:    "boot-1",
				ObservedBootID:  "boot-1",
				WorkerVersion:   "v1.2.0",
				OperatorVersion: "v1.2.1",
				LastSyncTime:    &freshTime,
			},
			wantReady: true,
		},
		{
			name: "suspended agent",
			in: AgentStateInput{
				Now:             now,
				Suspended:       true,
				DeploymentReady: false,
			},
			wantReady: false,
		},
		{
			name: "pod restarted triggers job requeue",
			in: AgentStateInput{
				Now:             now,
				DeploymentReady: true,
				WorkerReachable: true,
				PodUID:          "uid-2",
				ObservedPodUID:  "uid-1",
			},
			wantReady:       true,
			wantRequeueJobs: true,
		},
		{
			name: "boot_id changed triggers job requeue",
			in: AgentStateInput{
				Now:             now,
				DeploymentReady: true,
				WorkerReachable: true,
				WorkerBootID:    "boot-2",
				ObservedBootID:  "boot-1",
			},
			wantReady:       true,
			wantRequeueJobs: true,
		},
		{
			name: "unreachable beyond stale threshold sets sync stale",
			in: AgentStateInput{
				Now:             now,
				DeploymentReady: true,
				WorkerReachable: false,
				LastSyncTime:    &staleTime,
			},
			wantReady:     false,
			wantSyncStale: true,
		},
		{
			name: "n-1 minor skew is tolerated",
			in: AgentStateInput{
				Now:             now,
				DeploymentReady: true,
				WorkerReachable: true,
				WorkerVersion:   "v1.1.0",
				OperatorVersion: "v1.2.0",
			},
			wantReady:       true,
			wantVersionSkew: false,
		},
		{
			name: "minor skew > 1 is flagged without blocking readiness",
			in: AgentStateInput{
				Now:             now,
				DeploymentReady: true,
				WorkerReachable: true,
				WorkerVersion:   "v1.0.0",
				OperatorVersion: "v1.3.0",
			},
			wantReady:       true,
			wantVersionSkew: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := decideAgentState(tc.in)
			if got.Ready != tc.wantReady {
				t.Fatalf("Ready = %v, want %v", got.Ready, tc.wantReady)
			}
			if got.SyncStale != tc.wantSyncStale {
				t.Fatalf("SyncStale = %v, want %v", got.SyncStale, tc.wantSyncStale)
			}
			if got.VersionSkew != tc.wantVersionSkew {
				t.Fatalf("VersionSkew = %v, want %v", got.VersionSkew, tc.wantVersionSkew)
			}
			if got.ShouldRequeueJobs != tc.wantRequeueJobs {
				t.Fatalf("ShouldRequeueJobs = %v, want %v", got.ShouldRequeueJobs, tc.wantRequeueJobs)
			}
		})
	}
}
