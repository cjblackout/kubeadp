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
		wantValid      bool
		wantReason     string
		wantMsgContain string
	}{
		{
			name:  "valid team with orchestrator and worker",
			group: "dev", members: 2, orchestrators: 1, workers: 1,
			wantValid: true,
		},
		{
			name:  "two orchestrators with a worker is still valid",
			group: "dev", members: 3, orchestrators: 2, workers: 1,
			wantValid: true,
		},
		{
			name:  "no orchestrator member",
			group: "dev", members: 3, orchestrators: 0, workers: 3,
			wantValid: false, wantReason: ReasonNoOrchestrator,
			wantMsgContain: "team has no orchestrator member",
		},
		{
			name:  "single worker has no orchestrator",
			group: "dev", members: 1, orchestrators: 0, workers: 1,
			wantValid: false, wantReason: ReasonNoOrchestrator,
			wantMsgContain: "team has no orchestrator member",
		},
		{
			name:  "no worker member",
			group: "dev", members: 2, orchestrators: 2, workers: 0,
			wantValid: false, wantReason: ReasonNoWorker,
			wantMsgContain: "team has no worker member",
		},
		{
			name:  "single orchestrator member",
			group: "dev", members: 1, orchestrators: 1, workers: 0,
			wantValid: false, wantReason: ReasonSingleMember,
			wantMsgContain: "single member",
		},
		{
			name:  "no members at all",
			group: "dev", members: 0, orchestrators: 0, workers: 0,
			wantValid: false, wantReason: ReasonNoAgents,
			wantMsgContain: "No agents reference this team",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			valid, reason, message := TeamValidity(tt.group, tt.members, tt.orchestrators, tt.workers)
			if valid != tt.wantValid {
				t.Errorf("valid = %v, want %v", valid, tt.wantValid)
			}
			if tt.wantReason == "" {
				if reason != "" {
					t.Errorf("reason = %q, want empty (valid case)", reason)
				}
			} else if reason != tt.wantReason {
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
