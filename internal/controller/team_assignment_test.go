// Copyright Contributors to the kubeadp project

package controller

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestAgentsWithoutTeamRefGetDistinctSecrets(t *testing.T) {
	a1 := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "agent-one", Namespace: "ns1"},
		Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
	}
	a2 := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "agent-two", Namespace: "ns1"},
		Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
	}

	s1 := KubeadpSecretNameFor(a1)
	s2 := KubeadpSecretNameFor(a2)
	if s1 == s2 {
		t.Fatalf("expected distinct secrets for agents without teamRef, both got %q", s1)
	}
	if s1 != KubeadpSecretName("agent-one") {
		t.Fatalf("expected %q, got %q", KubeadpSecretName("agent-one"), s1)
	}
	if s2 != KubeadpSecretName("agent-two") {
		t.Fatalf("expected %q, got %q", KubeadpSecretName("agent-two"), s2)
	}
}
