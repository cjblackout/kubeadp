// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// A Job says whether its Agent does not exist or cannot be used.
func TestAgentErrorReason(t *testing.T) {
	scheme := newTestAgentReconcilerScheme(t)
	broken := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "broken", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{TemplateRef: &kubeadpv1alpha1.AgentTemplateReference{Name: "gone"}},
	}
	r := &JobReconciler{Client: fake.NewClientBuilder().WithScheme(scheme).WithObjects(broken).Build()}

	for agent, want := range map[string]string{
		"missing": kubeadpv1alpha1.ReasonAgentNotFound,
		"broken":  kubeadpv1alpha1.ReasonAgentError,
	} {
		job := &kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: "job", Namespace: "default"},
			Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: agent}},
		}
		_, _, err := r.getAgentConfigWithName(context.Background(), job)
		if err == nil {
			t.Fatalf("agent %q: expected an error", agent)
		}
		if got := agentErrorReason(err); got != want {
			t.Errorf("agent %q: reason %s, want %s", agent, got, want)
		}
		if agent == "missing" && !strings.Contains(err.Error(), agent) {
			t.Errorf("the message does not name the agent: %v", err)
		}
	}
}
