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
