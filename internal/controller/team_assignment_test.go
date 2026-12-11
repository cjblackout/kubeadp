// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func newTeamTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := kubeadpv1alpha1.AddToScheme(s); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	return s
}

func TestEnsureAgentTeamRef_DefaultAssignmentAndIdempotency(t *testing.T) {
	ctx := context.Background()
	s := newTeamTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "ns1"},
		Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(agent).Build()

	updated, err := EnsureAgentTeamRef(ctx, c, agent, nil)
	if err != nil {
		t.Fatalf("EnsureAgentTeamRef failed: %v", err)
	}
	if !updated {
		t.Fatal("expected updated=true on first call")
	}
	if agent.Spec.TeamRef == nil || agent.Spec.TeamRef.Name != "default" {
		t.Fatalf("expected teamRef=default, got %+v", agent.Spec.TeamRef)
	}

	var team kubeadpv1alpha1.Team
	if err := c.Get(ctx, client.ObjectKey{Namespace: "ns1", Name: "default"}, &team); err != nil {
		t.Fatalf("expected default Team to be created: %v", err)
	}

	// Idempotent second call
	updated, err = EnsureAgentTeamRef(ctx, c, agent, nil)
	if err != nil {
		t.Fatalf("second EnsureAgentTeamRef failed: %v", err)
	}
	if updated {
		t.Fatal("expected updated=false on idempotent second call")
	}
}

func TestEnsureAgentTeamRef_PeerGroupMapping(t *testing.T) {
	ctx := context.Background()
	s := newTeamTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a2", Namespace: "ns1"},
		Spec: kubeadpv1alpha1.AgentSpec{
			WorkspaceDir: "/workspace",
			PeerGroup:    "alpha",
		},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(agent).Build()

	updated, err := EnsureAgentTeamRef(ctx, c, agent, nil)
	if err != nil {
		t.Fatalf("EnsureAgentTeamRef failed: %v", err)
	}
	if !updated {
		t.Fatal("expected updated=true")
	}
	if agent.Spec.TeamRef == nil || agent.Spec.TeamRef.Name != "alpha" {
		t.Fatalf("expected teamRef=alpha, got %+v", agent.Spec.TeamRef)
	}

	var team kubeadpv1alpha1.Team
	if err := c.Get(ctx, client.ObjectKey{Namespace: "ns1", Name: "alpha"}, &team); err != nil {
		t.Fatalf("expected alpha Team to be created: %v", err)
	}
}

func TestEnsureAgentTeamRef_TemplateProvidesTeamRef(t *testing.T) {
	ctx := context.Background()
	s := newTeamTestScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a3", Namespace: "ns1"},
		Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
	}
	tmpl := &kubeadpv1alpha1.AgentTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "t1", Namespace: "ns1"},
		Spec: kubeadpv1alpha1.AgentTemplateSpec{
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: "tmpl-team"},
		},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(agent, tmpl).Build()

	updated, err := EnsureAgentTeamRef(ctx, c, agent, tmpl)
	if err != nil {
		t.Fatalf("EnsureAgentTeamRef failed: %v", err)
	}
	if updated {
		t.Fatal("expected updated=false when template provides teamRef")
	}
	if agent.Spec.TeamRef != nil {
		t.Fatalf("expected agent.Spec.TeamRef to remain nil, got %+v", agent.Spec.TeamRef)
	}
}
