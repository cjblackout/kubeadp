// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestAgentToTeamRequests(t *testing.T) {
	ctx := context.Background()

	t.Run("agent with teamRef enqueues team", func(t *testing.T) {
		ag := &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "agent-1", Namespace: "ns-a"},
			Spec: kubeadpv1alpha1.AgentSpec{
				TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team-alpha"},
			},
		}
		reqs := agentToTeamRequests(ctx, ag)
		if len(reqs) != 1 {
			t.Fatalf("expected 1 request, got %d", len(reqs))
		}
		if reqs[0].Namespace != "ns-a" || reqs[0].Name != "team-alpha" {
			t.Fatalf("unexpected request: %+v", reqs[0])
		}
	})

	t.Run("agent without teamRef returns nil", func(t *testing.T) {
		ag := &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "agent-2", Namespace: "ns-a"},
		}
		if reqs := agentToTeamRequests(ctx, ag); len(reqs) != 0 {
			t.Fatalf("expected 0 requests, got %d", len(reqs))
		}
	})
}

func TestTeamReconciler_PopulatesMembers(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add scheme: %v", err)
	}

	team := &kubeadpv1alpha1.Team{
		ObjectMeta: metav1.ObjectMeta{Name: "team-alpha", Namespace: "default"},
	}
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "agent-1", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team-alpha"},
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(team, agent).
		WithStatusSubresource(&kubeadpv1alpha1.Team{}).
		Build()

	r := &TeamReconciler{Client: cl, Scheme: scheme}
	_, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Namespace: "default", Name: "team-alpha"},
	})
	if err != nil {
		t.Fatalf("reconcile failed: %v", err)
	}

	var got kubeadpv1alpha1.Team
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "team-alpha"}, &got); err != nil {
		t.Fatalf("get team: %v", err)
	}
	if len(got.Status.Members) != 1 || got.Status.Members[0].Agent != "agent-1" {
		t.Fatalf("expected team.Status.Members to contain agent-1, got %+v", got.Status.Members)
	}
}

func TestTeamReconciler_DeletionBlockedByMembersRequeues(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add scheme: %v", err)
	}

	now := metav1.Now()
	team := &kubeadpv1alpha1.Team{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "team-alpha",
			Namespace:         "default",
			Finalizers:        []string{TeamFinalizer},
			DeletionTimestamp: &now,
		},
	}
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "agent-1", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team-alpha"},
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(team, agent).
		WithStatusSubresource(&kubeadpv1alpha1.Team{}).
		Build()

	r := &TeamReconciler{Client: cl, Scheme: scheme}
	res, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Namespace: "default", Name: "team-alpha"},
	})
	if err != nil {
		t.Fatalf("blocked deletion should requeue, not error: %v", err)
	}
	if res.RequeueAfter != teamDeletionRequeueAfter {
		t.Fatalf("expected requeue after %s, got %+v", teamDeletionRequeueAfter, res)
	}

	var got kubeadpv1alpha1.Team
	if err := cl.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "team-alpha"}, &got); err != nil {
		t.Fatalf("team should still exist while blocked: %v", err)
	}
	cond := meta.FindStatusCondition(got.Status.Conditions, "Ready")
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "MembersExist" {
		t.Fatalf("expected Ready=False/MembersExist condition, got %+v", cond)
	}
	if len(got.Finalizers) != 1 || got.Finalizers[0] != TeamFinalizer {
		t.Fatalf("finalizer should be kept while members exist, got %v", got.Finalizers)
	}
}
