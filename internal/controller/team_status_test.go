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
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func findCondition(conds []metav1.Condition, typ string) *metav1.Condition {
	return meta.FindStatusCondition(conds, typ)
}

func teamTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add corev1: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add kubeadpv1alpha1: %v", err)
	}
	return scheme
}

func teamAgent(name string, role kubeadpv1alpha1.AgentRole, ready bool) *kubeadpv1alpha1.Agent {
	return &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default", UID: types.UID("uid-" + name)},
		Spec:       kubeadpv1alpha1.AgentSpec{Role: role, TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"}},
		Status:     kubeadpv1alpha1.AgentStatus{Ready: ready},
	}
}

func TestReconcileTeamStatus_Valid(t *testing.T) {
	orch := teamAgent("orch", kubeadpv1alpha1.AgentRoleOrchestrator, true)
	worker := teamAgent("worker", kubeadpv1alpha1.AgentRoleWorker, true)
	cl := fake.NewClientBuilder().WithScheme(teamTestScheme(t)).WithObjects(orch, worker).Build()
	r := &AgentReconciler{Client: cl}

	for _, a := range []*kubeadpv1alpha1.Agent{orch, worker} {
		changed, err := r.reconcileTeamStatus(context.Background(), a)
		if err != nil {
			t.Fatalf("reconcileTeamStatus(%s): %v", a.Name, err)
		}
		if !changed {
			t.Fatalf("expected team status change for %s", a.Name)
		}
		if a.Status.Team == nil {
			t.Fatalf("expected team status for %s", a.Name)
		}
		if a.Status.Team.Group != "team" || a.Status.Team.SecretName != KubeadpSecretNameFor(a) {
			t.Fatalf("unexpected team %+v", a.Status.Team)
		}
		if len(a.Status.Team.Members) != 2 {
			t.Fatalf("expected 2 members, got %d", len(a.Status.Team.Members))
		}
		cond := findCondition(a.Status.Conditions, AgentConditionTeamValid)
		if cond == nil || cond.Status != metav1.ConditionTrue || cond.Reason != TeamReasonValid {
			t.Fatalf("expected TeamValid True/Valid, got %+v", cond)
		}
	}
}

func TestReconcileTeamStatus_Reasons(t *testing.T) {
	cases := []struct {
		name   string
		agents []*kubeadpv1alpha1.Agent
		reason string
	}{
		{"orchestrator only", []*kubeadpv1alpha1.Agent{
			teamAgent("o1", kubeadpv1alpha1.AgentRoleOrchestrator, true),
			teamAgent("o2", kubeadpv1alpha1.AgentRoleOrchestrator, true),
		}, TeamReasonNoWorker},
		{"worker only", []*kubeadpv1alpha1.Agent{
			teamAgent("w1", kubeadpv1alpha1.AgentRoleWorker, true),
			teamAgent("w2", kubeadpv1alpha1.AgentRoleWorker, true),
		}, TeamReasonNoOrchestrator},
		{"single member", []*kubeadpv1alpha1.Agent{teamAgent("s", kubeadpv1alpha1.AgentRoleOrchestrator, true)}, TeamReasonSingleMember},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			objs := make([]client.Object, len(tc.agents))
			for i := range tc.agents {
				objs[i] = tc.agents[i]
			}
			cl := fake.NewClientBuilder().WithScheme(teamTestScheme(t)).WithObjects(objs...).Build()
			r := &AgentReconciler{Client: cl}
			a := tc.agents[0]
			if _, err := r.reconcileTeamStatus(context.Background(), a); err != nil {
				t.Fatalf("reconcileTeamStatus: %v", err)
			}
			cond := findCondition(a.Status.Conditions, AgentConditionTeamValid)
			if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != tc.reason {
				t.Fatalf("expected TeamValid False/%s, got %+v", tc.reason, cond)
			}
		})
	}
}

func TestReconcileTeamStatus_NoTeamRef(t *testing.T) {
	a := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "lone", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker},
	}
	cl := fake.NewClientBuilder().WithScheme(teamTestScheme(t)).WithObjects(a).Build()
	r := &AgentReconciler{Client: cl}
	if _, err := r.reconcileTeamStatus(context.Background(), a); err != nil {
		t.Fatalf("reconcileTeamStatus: %v", err)
	}
	if a.Status.Team != nil {
		t.Fatalf("expected no team status, got %+v", a.Status.Team)
	}
	cond := findCondition(a.Status.Conditions, AgentConditionTeamValid)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != TeamReasonNoTeam {
		t.Fatalf("expected TeamValid False/NoTeam, got %+v", cond)
	}
}

func TestReconcileTeamStatus_TokenEpochRotates(t *testing.T) {
	orch := teamAgent("orch", kubeadpv1alpha1.AgentRoleOrchestrator, true)
	worker := teamAgent("worker", kubeadpv1alpha1.AgentRoleWorker, true)
	cl := fake.NewClientBuilder().WithScheme(teamTestScheme(t)).WithObjects(orch, worker).Build()
	r := &AgentReconciler{Client: cl}
	ctx := context.Background()

	if _, err := r.reconcileTeamStatus(ctx, worker); err != nil {
		t.Fatalf("reconcileTeamStatus: %v", err)
	}
	epoch1 := worker.Status.Team.TokenEpoch

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretNameFor(worker), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("new-token")},
	}
	if err := cl.Create(ctx, secret); err != nil {
		t.Fatalf("create secret: %v", err)
	}
	if _, err := r.reconcileTeamStatus(ctx, worker); err != nil {
		t.Fatalf("reconcileTeamStatus: %v", err)
	}
	epoch2 := worker.Status.Team.TokenEpoch
	if epoch1 == epoch2 {
		t.Fatalf("expected token epoch to change after rotation, got %q", epoch2)
	}
	if worker.Status.Team.TokenEpoch == "" {
		t.Fatalf("expected a non-empty token epoch")
	}
}
