// Copyright Contributors to the kubeadp project

package features

import (
	"testing"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestComputeAgentAndTeamFeatures(t *testing.T) {
	disabled := false
	team := &kubeadpv1alpha1.Team{
		Spec: kubeadpv1alpha1.TeamSpec{
			A2A: &kubeadpv1alpha1.TeamA2ASpec{Enabled: &disabled},
		},
	}
	eng := kubeadpv1alpha1.AgentEngine("opencode")
	agent := &kubeadpv1alpha1.Agent{
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: "default"},
			Engine:  &eng,
		},
		Status: kubeadpv1alpha1.AgentStatus{
			Ready: true,
		},
	}
	job := &kubeadpv1alpha1.Job{
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:  "Failed",
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "lost"},
		},
	}

	got := Compute(ScopeInput{Team: team, Agent: agent, Job: job})
	if got["team.a2a"].Enabled {
		t.Fatalf("expected team.a2a to be disabled")
	}
	if !got["agent.createJob"].Enabled {
		t.Fatalf("expected agent.createJob to be enabled")
	}
	if got["agent.createSession"].Enabled {
		t.Fatalf("expected agent.createSession to be disabled for worker")
	}
	if got["job.diff"].Enabled {
		t.Fatalf("expected job.diff to be disabled when worker is lost")
	}
	if !got["job.retry"].Enabled {
		t.Fatalf("expected job.retry to be enabled for Failed job")
	}
}
