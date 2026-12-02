// Copyright Contributors to the kubeadp project

package teams

import (
	"strings"
	"testing"
)

func TestTeamValidity(t *testing.T) {
	tests := []struct {
		name           string
		group          string
		members        int
		orchestrators  int
		workers        int
		secretExists   bool
		allReady       bool
		wantValid      bool
		wantReason     string
		wantMsgContain string
	}{
		{
			name:  "valid team with orchestrator and worker",
			group: "dev", members: 2, orchestrators: 1, workers: 1,
			secretExists: true, allReady: true,
			wantValid: true, wantReason: ReasonAllMembersReady,
			wantMsgContain: "orchestrator",
		},
		{
			name:  "two orchestrators with a worker is still valid",
			group: "dev", members: 3, orchestrators: 2, workers: 1,
			secretExists: true, allReady: true,
			wantValid: true, wantReason: ReasonAllMembersReady,
		},
		{
			name:  "no orchestrator member",
			group: "dev", members: 3, orchestrators: 0, workers: 3,
			secretExists: true, allReady: true,
			wantValid: false, wantReason: ReasonNoOrchestrator,
			wantMsgContain: "no orchestrator",
		},
		{
			name:  "no worker member",
			group: "dev", members: 2, orchestrators: 2, workers: 0,
			secretExists: true, allReady: true,
			wantValid: false, wantReason: ReasonNoWorker,
			wantMsgContain: "no worker",
		},
		{
			name:  "single member",
			group: "dev", members: 1, orchestrators: 1, workers: 0,
			secretExists: true, allReady: true,
			wantValid: false, wantReason: ReasonSingleMember,
			wantMsgContain: "single member",
		},
		{
			name:  "no members at all",
			group: "dev", members: 0, orchestrators: 0, workers: 0,
			secretExists: true, allReady: true,
			wantValid: false, wantReason: ReasonNoOrchestrator,
			wantMsgContain: "no members",
		},
		{
			name:  "member not ready",
			group: "dev", members: 2, orchestrators: 1, workers: 1,
			secretExists: true, allReady: false,
			wantValid: false, wantReason: ReasonSomeMembersNotReady,
			wantMsgContain: "not ready",
		},
		{
			name:  "shared secret missing",
			group: "dev", members: 2, orchestrators: 1, workers: 1,
			secretExists: false, allReady: true,
			wantValid: false, wantReason: ReasonSecretMissing,
			wantMsgContain: "secret",
		},
		{
			name:  "shape wins over missing secret",
			group: "dev", members: 1, orchestrators: 1, workers: 0,
			secretExists: false, allReady: true,
			wantValid: false, wantReason: ReasonSingleMember,
			wantMsgContain: "single member",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			valid, reason, message := TeamValidity(tt.group, tt.members, tt.orchestrators, tt.workers, tt.secretExists, tt.allReady)
			if valid != tt.wantValid {
				t.Errorf("valid = %v, want %v", valid, tt.wantValid)
			}
			if reason != tt.wantReason {
				t.Errorf("reason = %q, want %q", reason, tt.wantReason)
			}
			if tt.wantMsgContain != "" && !strings.Contains(message, tt.wantMsgContain) {
				t.Errorf("message = %q, want it to contain %q", message, tt.wantMsgContain)
			}
		})
	}
}

func TestGroupSecretName(t *testing.T) {
	if got := GroupSecretName("dev"); got != "kubeadp-group-dev" {
		t.Fatalf("GroupSecretName(dev) = %q", got)
	}
}
