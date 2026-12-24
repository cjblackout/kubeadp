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
	bank, source := ResolveSessionHindsightBank(nil, nil, agent, s)
	if bank != "session-project" {
		t.Fatalf("expected the session's own project bank, got %q", bank)
	}
	if source != HindsightSourceProject {
		t.Fatalf("expected project source, got %q", source)
	}
}

func TestResolveSessionHindsightBankExplicitWins(t *testing.T) {
	s := &kubeadpv1alpha1.AgentSession{}
	s.Namespace = "ns"
	s.Spec.Project = "a-project"
	s.Spec.Hindsight = &kubeadpv1alpha1.ProjectHindsight{Bank: "explicit-bank"}

	bank, source := ResolveSessionHindsightBank(nil, nil, nil, s)
	if bank != "explicit-bank" {
		t.Fatalf("expected explicit bank, got %q", bank)
	}
	if source != HindsightSourceExplicit {
		t.Fatalf("expected explicit source, got %q", source)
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

	bank, source := ResolveSessionHindsightBank(nil, nil, agent, s)
	if bank != "worker-bank" {
		t.Fatalf("expected worker default bank, got %q", bank)
	}
	if source != HindsightSourceWorker {
		t.Fatalf("expected worker source, got %q", source)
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
