// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestInitializeJobRejectsOrchestratorAgent(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	orch := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:        []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions},
			WorkspaceDir: "/workspace",
		},
	}
	desc := "hi"
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "j-orch", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			Description: &desc,
			AgentRef:    &kubeadpv1alpha1.AgentReference{Name: "orch"},
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(orch, job).
		WithStatusSubresource(job).
		Build()

	r := &JobReconciler{
		Client: c,
		Scheme: scheme,
	}

	if _, err := r.initializeJob(context.Background(), job); err != nil {
		t.Fatalf("initializeJob returned error: %v", err)
	}

	var updated kubeadpv1alpha1.Job
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), &updated); err != nil {
		t.Fatalf("failed to get updated job: %v", err)
	}
	if updated.Status.Phase != kubeadpv1alpha1.JobPhaseFailed {
		t.Fatalf("phase = %q, want %q", updated.Status.Phase, kubeadpv1alpha1.JobPhaseFailed)
	}
	found := false
	for _, cond := range updated.Status.Conditions {
		if cond.Reason == kubeadpv1alpha1.ReasonAgentDoesNotHostJobs {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected condition reason %q, got %+v", kubeadpv1alpha1.ReasonAgentDoesNotHostJobs, updated.Status.Conditions)
	}

	var pods corev1.PodList
	if err := c.List(context.Background(), &pods, client.InNamespace("default")); err != nil {
		t.Fatalf("failed to list pods: %v", err)
	}
	if len(pods.Items) != 0 {
		t.Fatalf("expected no submit pod, found %d", len(pods.Items))
	}
}
