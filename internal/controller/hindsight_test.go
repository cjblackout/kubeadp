// Copyright Contributors to the kubeadp project

package controller

import (
	"testing"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestResolveSessionHindsightBankUsesSpecProject(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{}
	agent.Namespace = "ns"
	agent.Spec.Projects = []kubeadpv1alpha1.ProjectReference{{Name: "first-project"}}

	s := &kubeadpv1alpha1.AgentSession{}
	s.Namespace = "ns"
	s.Spec.Project = "session-project"

	// c == nil: projectHindsightBank falls back to the normalized project name.
	resolved := ResolveSessionHindsight(nil, nil, agent, s)
	if resolved.Bank != "session-project" {
		t.Fatalf("expected the session's own project bank, got %q", resolved.Bank)
	}
	if resolved.Source != HindsightSourceProject {
		t.Fatalf("expected project source, got %q", resolved.Source)
	}
}

func TestResolveSessionHindsightBankExplicitWins(t *testing.T) {
	s := &kubeadpv1alpha1.AgentSession{}
	s.Namespace = "ns"
	s.Spec.Project = "a-project"
	s.Spec.Hindsight = &kubeadpv1alpha1.ProjectHindsight{Bank: "explicit-bank"}

	resolved := ResolveSessionHindsight(nil, nil, nil, s)
	if resolved.Bank != "explicit-bank" {
		t.Fatalf("expected explicit bank, got %q", resolved.Bank)
	}
	if resolved.Source != HindsightSourceExplicit {
		t.Fatalf("expected explicit source, got %q", resolved.Source)
	}
}

func TestResolveSessionHindsightBankWorkerDefaultFallback(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{}
	agent.Namespace = "ns"
	agent.Spec.Worker = &kubeadpv1alpha1.WorkerConfig{
		Hindsight: &kubeadpv1alpha1.WorkerHindsightConfig{Bank: "worker-bank"},
	}

	s := &kubeadpv1alpha1.AgentSession{}
	s.Namespace = "ns"
	// No explicit bank, no project: falls back to the worker default.

	resolved := ResolveSessionHindsight(nil, nil, agent, s)
	if resolved.Bank != "worker-bank" {
		t.Fatalf("expected worker default bank, got %q", resolved.Bank)
	}
	if resolved.Source != HindsightSourceWorker {
		t.Fatalf("expected worker source, got %q", resolved.Source)
	}
}

func TestResolveJobHindsightBankDoesNotFallbackToAgentFirstProject(t *testing.T) {
	agent := &kubeadpv1alpha1.Agent{}
	agent.Namespace = "ns"
	agent.Spec.Projects = []kubeadpv1alpha1.ProjectReference{{Name: "first-project"}}

	job := &kubeadpv1alpha1.Job{}
	job.Namespace = "ns"

	// No job bank, no job project, no worker bank -> empty (never guesses first project).
	bank, source := ResolveJobHindsightBank(nil, nil, agent, job, "")
	if bank != "" || source != "" {
		t.Fatalf("expected empty bank and source, got (%q, %q)", bank, source)
	}

	// With worker.hindsight.bank -> worker bank.
	agent.Spec.Worker = &kubeadpv1alpha1.WorkerConfig{
		Hindsight: &kubeadpv1alpha1.WorkerHindsightConfig{Bank: "worker-bank"},
	}
	bank, source = ResolveJobHindsightBank(nil, nil, agent, job, "")
	if bank != "worker-bank" || source != HindsightSourceWorker {
		t.Fatalf("expected (worker-bank, worker), got (%q, %q)", bank, source)
	}

	// With job project -> project bank.
	bank, source = ResolveJobHindsightBank(nil, nil, agent, job, "job-project")
	if bank != "job-project" || source != HindsightSourceProject {
		t.Fatalf("expected (job-project, project), got (%q, %q)", bank, source)
	}

	// With explicit job bank -> explicit bank wins.
	job.Spec.Hindsight = &kubeadpv1alpha1.JobHindsight{Bank: "explicit-bank"}
	bank, source = ResolveJobHindsightBank(nil, nil, agent, job, "job-project")
	if bank != "explicit-bank" || source != HindsightSourceExplicit {
		t.Fatalf("expected (explicit-bank, explicit), got (%q, %q)", bank, source)
	}
}

func TestResolveAgentHindsightBankAndCondition(t *testing.T) {
	// Exactly one project -> uses that project's bank.
	single := &kubeadpv1alpha1.Agent{}
	single.Namespace = "ns"
	single.Spec.Projects = []kubeadpv1alpha1.ProjectReference{{Name: "only-project"}}
	bank, source := ResolveAgentHindsightBank(nil, nil, single)
	if bank != "only-project" || source != HindsightSourceProject {
		t.Fatalf("single project: got (%q, %q), want (only-project, project)", bank, source)
	}
	cond := agentMemoryBankCondition(single, bank, source)
	if cond.Type != ConditionTypeMemoryBankResolved || cond.Status != "True" || cond.Reason != "Resolved" {
		t.Fatalf("single project cond: %+v", cond)
	}

	// Several projects without worker default -> none, MemoryBankResolved=False reason SeveralProjects.
	multi := &kubeadpv1alpha1.Agent{}
	multi.Namespace = "ns"
	multi.Spec.Projects = []kubeadpv1alpha1.ProjectReference{{Name: "proj-a"}, {Name: "proj-b"}}
	bank, source = ResolveAgentHindsightBank(nil, nil, multi)
	if bank != "" || source != "" {
		t.Fatalf("multi project without worker bank: got (%q, %q), want empty", bank, source)
	}
	cond = agentMemoryBankCondition(multi, bank, source)
	if cond.Type != ConditionTypeMemoryBankResolved || cond.Status != "False" || cond.Reason != ReasonSeveralProjects {
		t.Fatalf("multi project cond: %+v", cond)
	}

	// Several projects with worker default -> worker bank.
	multi.Spec.Worker = &kubeadpv1alpha1.WorkerConfig{
		Hindsight: &kubeadpv1alpha1.WorkerHindsightConfig{Bank: "shared-bank"},
	}
	bank, source = ResolveAgentHindsightBank(nil, nil, multi)
	if bank != "shared-bank" || source != HindsightSourceWorker {
		t.Fatalf("multi project with worker bank: got (%q, %q), want (shared-bank, worker)", bank, source)
	}
	cond = agentMemoryBankCondition(multi, bank, source)
	if cond.Type != ConditionTypeMemoryBankResolved || cond.Status != "True" || cond.Reason != "Resolved" {
		t.Fatalf("multi project with worker bank cond: %+v", cond)
	}
}

func TestResolveSessionHindsightTurnSyncPrecedenceAndHash(t *testing.T) {
	tests := []struct {
		name    string
		session *kubeadpv1alpha1.ProjectHindsight
		project *kubeadpv1alpha1.ProjectHindsight
		worker  *kubeadpv1alpha1.WorkerHindsightConfig
		want    bool
	}{
		{
			name: "default off when nothing set",
			want: false,
		},
		{
			name:   "worker turnSync true enables",
			worker: &kubeadpv1alpha1.WorkerHindsightConfig{TurnSync: boolPtr(true)},
			want:   true,
		},
		{
			name:   "worker enabled false disables turnSync true",
			worker: &kubeadpv1alpha1.WorkerHindsightConfig{Enabled: boolPtr(false), TurnSync: boolPtr(true)},
			want:   false,
		},
		{
			name:    "project turnSync true overrides worker false",
			worker:  &kubeadpv1alpha1.WorkerHindsightConfig{Enabled: boolPtr(true), TurnSync: boolPtr(false)},
			project: &kubeadpv1alpha1.ProjectHindsight{TurnSync: boolPtr(true)},
			want:    true,
		},
		{
			name:    "project enabled false disables worker turnSync true",
			worker:  &kubeadpv1alpha1.WorkerHindsightConfig{Enabled: boolPtr(true), TurnSync: boolPtr(true)},
			project: &kubeadpv1alpha1.ProjectHindsight{Enabled: boolPtr(false)},
			want:    false,
		},
		{
			name:    "session enabled false overrides project turnSync true",
			project: &kubeadpv1alpha1.ProjectHindsight{Enabled: boolPtr(true), TurnSync: boolPtr(true)},
			session: &kubeadpv1alpha1.ProjectHindsight{Enabled: boolPtr(false)},
			want:    false,
		},
		{
			name:    "session turnSync false overrides project and worker true",
			worker:  &kubeadpv1alpha1.WorkerHindsightConfig{Enabled: boolPtr(true), TurnSync: boolPtr(true)},
			project: &kubeadpv1alpha1.ProjectHindsight{Enabled: boolPtr(true), TurnSync: boolPtr(true)},
			session: &kubeadpv1alpha1.ProjectHindsight{TurnSync: boolPtr(false)},
			want:    false,
		},
		{
			name:    "session enabled true and turnSync true override project enabled false",
			project: &kubeadpv1alpha1.ProjectHindsight{Enabled: boolPtr(false), TurnSync: boolPtr(false)},
			session: &kubeadpv1alpha1.ProjectHindsight{Enabled: boolPtr(true), TurnSync: boolPtr(true)},
			want:    true,
		},
		{
			name:    "session turnSync true inherits project enabled false and stays off",
			project: &kubeadpv1alpha1.ProjectHindsight{Enabled: boolPtr(false)},
			session: &kubeadpv1alpha1.ProjectHindsight{TurnSync: boolPtr(true)},
			want:    false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := resolveSessionHindsightTurnSync(tc.session, tc.project, tc.worker)
			if got != tc.want {
				t.Fatalf("resolveSessionHindsightTurnSync() = %v, want %v", got, tc.want)
			}
		})
	}

	agent := &kubeadpv1alpha1.Agent{}
	agent.Namespace = "ns"
	s := &kubeadpv1alpha1.AgentSession{}
	s.Name = "sess-a"
	s.Namespace = "ns"
	hashOff := SessionConfigHashWithHindsight(agent, s, "/workspace", "proj-a", false)
	hashOn := SessionConfigHashWithHindsight(agent, s, "/workspace", "proj-a", true)
	if hashOff == hashOn {
		t.Fatalf("expected config hash to change when turnSync toggles, both were %s", hashOff)
	}
	s.Spec.Hindsight = &kubeadpv1alpha1.ProjectHindsight{TurnSync: boolPtr(false)}
	renderedOff := renderSupervisorSessionWithHindsight(agent, s, "/workspace", "proj-a", false)
	if _, present := renderedOff.Env["AGENT_RUN_HINDSIGHT_TURN_SYNC"]; present {
		t.Fatalf("expected AGENT_RUN_HINDSIGHT_TURN_SYNC to be omitted when turnSync is false, got %+v", renderedOff.Env)
	}
}
