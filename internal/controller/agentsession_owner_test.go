// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// An AgentSession that predates Agent ownership must be repaired to carry its
// Agent as controller owner, so it is garbage-collected with the Agent.
func TestAgentSessionRepairsOwnerReference(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add corev1: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add kubeadpv1alpha1: %v", err)
	}

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "orch-1",
			Namespace: "default",
			UID:       types.UID("agent-uid-1"),
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions},
		},
		Status: kubeadpv1alpha1.AgentStatus{
			Ready: true,
		},
	}
	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "sess-1",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef:  kubeadpv1alpha1.LocalAgentReference{Name: "orch-1"},
			Suspended: true,
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, session).
		WithStatusSubresource(agent, session).
		Build()

	r := &AgentSessionReconciler{
		Client:   c,
		Scheme:   scheme,
		Recorder: events.NewFakeRecorder(10),
	}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: "sess-1", Namespace: "default"},
	}); err != nil {
		t.Fatalf("Reconcile returned error: %v", err)
	}

	var got kubeadpv1alpha1.AgentSession
	if err := c.Get(context.Background(), types.NamespacedName{Name: "sess-1", Namespace: "default"}, &got); err != nil {
		t.Fatalf("get session: %v", err)
	}
	owner := metav1.GetControllerOf(&got)
	if owner == nil {
		t.Fatalf("session has no controller owner after repair")
	}
	if owner.Name != "orch-1" || owner.UID != "agent-uid-1" {
		t.Fatalf("unexpected controller owner: %+v", owner)
	}
}
