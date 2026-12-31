// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/teams"
)

func newTeamTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := corev1.AddToScheme(s); err != nil {
		t.Fatalf("add corev1 to scheme: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(s); err != nil {
		t.Fatalf("add kubeadpv1alpha1 to scheme: %v", err)
	}
	return s
}

func TestTeamReconciler_EmptyTeamInvalid(t *testing.T) {
	scheme := newTeamTestScheme(t)
	team := &kubeadpv1alpha1.Team{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "empty-team",
			Namespace: "default",
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(team).
		WithStatusSubresource(&kubeadpv1alpha1.Team{}).
		Build()

	r := &TeamReconciler{Client: cl, Scheme: scheme}
	_, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: team.Name, Namespace: team.Namespace},
	})
	if err != nil {
		t.Fatalf("Reconcile returned error: %v", err)
	}

	var got kubeadpv1alpha1.Team
	if err := cl.Get(context.Background(), types.NamespacedName{Name: team.Name, Namespace: team.Namespace}, &got); err != nil {
		t.Fatalf("Get team: %v", err)
	}

	validCond := meta.FindStatusCondition(got.Status.Conditions, "Valid")
	if validCond == nil {
		t.Fatalf("expected Valid condition to be set")
	}
	if validCond.Status != metav1.ConditionFalse {
		t.Errorf("Valid.Status = %q, want False", validCond.Status)
	}
	if validCond.Reason != TeamReasonNoAgents {
		t.Errorf("Valid.Reason = %q, want %q", validCond.Reason, TeamReasonNoAgents)
	}
	if validCond.Message != "No agents reference this team" {
		t.Errorf("Valid.Message = %q, want %q", validCond.Message, "No agents reference this team")
	}

	readyCond := meta.FindStatusCondition(got.Status.Conditions, "Ready")
	if readyCond == nil || readyCond.Status != metav1.ConditionFalse || readyCond.Reason != TeamReasonNoAgents {
		t.Errorf("Ready condition = %+v, want False/NoAgents", readyCond)
	}
}

func TestTeamReconciler_TeamWithAgentsValid(t *testing.T) {
	scheme := newTeamTestScheme(t)
	team := &kubeadpv1alpha1.Team{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "active-team",
			Namespace: "default",
		},
	}
	orch := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "orch-1",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions},
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: team.Name},
		},
		Status: kubeadpv1alpha1.AgentStatus{Ready: true},
	}
	worker := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "worker-1",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: team.Name},
		},
		Status: kubeadpv1alpha1.AgentStatus{Ready: true},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(team, orch, worker).
		WithStatusSubresource(&kubeadpv1alpha1.Team{}).
		Build()

	r := &TeamReconciler{Client: cl, Scheme: scheme}
	_, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: team.Name, Namespace: team.Namespace},
	})
	if err != nil {
		t.Fatalf("Reconcile returned error: %v", err)
	}

	var got kubeadpv1alpha1.Team
	if err := cl.Get(context.Background(), types.NamespacedName{Name: team.Name, Namespace: team.Namespace}, &got); err != nil {
		t.Fatalf("Get team: %v", err)
	}

	validCond := meta.FindStatusCondition(got.Status.Conditions, "Valid")
	if validCond == nil || validCond.Status != metav1.ConditionTrue || validCond.Reason != TeamReasonValid {
		t.Errorf("Valid condition = %+v, want True/Valid", validCond)
	}

	readyCond := meta.FindStatusCondition(got.Status.Conditions, "Ready")
	if readyCond == nil || readyCond.Status != metav1.ConditionTrue || readyCond.Reason != "Ready" {
		t.Errorf("Ready condition = %+v, want True/Ready", readyCond)
	}
}

func TestTeamReconciler_SuspendedMembersDoNotCount(t *testing.T) {
	scheme := newTeamTestScheme(t)
	worker := func(name string, ready, suspended bool) *kubeadpv1alpha1.Agent {
		return &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
			Spec: kubeadpv1alpha1.AgentSpec{
				Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
				Suspend: suspended,
				TeamRef: &kubeadpv1alpha1.TeamReference{Name: "workers"},
			},
			Status: kubeadpv1alpha1.AgentStatus{Ready: ready},
		}
	}
	cases := []struct {
		name       string
		agents     []*kubeadpv1alpha1.Agent
		wantStatus metav1.ConditionStatus
		wantReason string
	}{
		{"ready and suspended", []*kubeadpv1alpha1.Agent{worker("a", true, false), worker("b", false, true)}, metav1.ConditionTrue, "Ready"},
		{"not ready and suspended", []*kubeadpv1alpha1.Agent{worker("a", false, false), worker("b", false, true)}, metav1.ConditionFalse, "MembersNotReady"},
		{"all suspended", []*kubeadpv1alpha1.Agent{worker("a", false, true)}, metav1.ConditionFalse, teams.ReasonAllMembersSuspended},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			team := &kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "workers", Namespace: "default"}}
			b := fake.NewClientBuilder().WithScheme(scheme).WithObjects(team).WithStatusSubresource(&kubeadpv1alpha1.Team{})
			for _, a := range tc.agents {
				b = b.WithObjects(a)
			}
			cl := b.Build()
			key := types.NamespacedName{Name: "workers", Namespace: "default"}
			if _, err := (&TeamReconciler{Client: cl, Scheme: scheme}).Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
				t.Fatalf("Reconcile: %v", err)
			}
			var got kubeadpv1alpha1.Team
			if err := cl.Get(context.Background(), key, &got); err != nil {
				t.Fatalf("Get team: %v", err)
			}
			valid := meta.FindStatusCondition(got.Status.Conditions, "Valid")
			if valid == nil || valid.Status != metav1.ConditionTrue {
				t.Errorf("a team of workers only must be valid, got %+v", valid)
			}
			ready := meta.FindStatusCondition(got.Status.Conditions, "Ready")
			if ready == nil || ready.Status != tc.wantStatus || ready.Reason != tc.wantReason {
				t.Errorf("Ready = %+v, want %s/%s", ready, tc.wantStatus, tc.wantReason)
			}
		})
	}
}
