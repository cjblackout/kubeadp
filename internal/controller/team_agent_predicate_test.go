// Copyright Contributors to the kubeadp project

package controller

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/event"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// newTeamAgent builds an Agent with the given generation and ready status.
func newTeamAgent(gen int64, ready bool) *kubeadpv1alpha1.Agent {
	return &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Namespace:  "ns",
			Name:       "agent",
			Generation: gen,
		},
		Status: kubeadpv1alpha1.AgentStatus{Ready: ready},
	}
}

// TestTeamAgentChangedPredicate verifies the predicate passes exactly the
// events the Team reconciler reads: creation and deletion, a generation
// change (team reference or hosts), and a Status.Ready flip — which a
// GenerationChangedPredicate would miss because it does not touch the
// generation.
func TestTeamAgentChangedPredicate(t *testing.T) {
	p := teamAgentChangedPredicate()

	if !p.Create(event.CreateEvent{Object: newTeamAgent(1, false)}) {
		t.Errorf("Create should pass")
	}
	if !p.Delete(event.DeleteEvent{Object: newTeamAgent(1, false)}) {
		t.Errorf("Delete should pass")
	}

	// Same generation and same Ready: nothing the Team reads changed.
	if p.Update(event.UpdateEvent{ObjectOld: newTeamAgent(1, true), ObjectNew: newTeamAgent(1, true)}) {
		t.Errorf("Update with no generation or Ready change should not pass")
	}

	// Ready flip only: the Team must reconcile (an Agent going down/up).
	if !p.Update(event.UpdateEvent{ObjectOld: newTeamAgent(1, true), ObjectNew: newTeamAgent(1, false)}) {
		t.Errorf("Update changing only Status.Ready should pass")
	}

	// Hosts from the template: only the status changes.
	jobsOnly := newTeamAgent(1, true)
	jobsOnly.Status.Hosts = []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs}
	if !p.Update(event.UpdateEvent{ObjectOld: newTeamAgent(1, true), ObjectNew: jobsOnly}) {
		t.Errorf("Update changing only the hosts in use should pass")
	}

	// Generation change only (spec: team reference or hosts): pass.
	if !p.Update(event.UpdateEvent{ObjectOld: newTeamAgent(1, false), ObjectNew: newTeamAgent(2, false)}) {
		t.Errorf("Update changing only the generation should pass")
	}
}
