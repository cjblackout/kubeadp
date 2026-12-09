// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestInheritedTemplateQuotaEnforced(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add scheme: %v", err)
	}

	// Agent has nil Spec.Quota because quota is inherited from an AgentTemplate.
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "agent-from-tpl",
			Namespace: "default",
		},
	}
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "job-1",
			Namespace: "default",
		},
	}
	quota := &kubeadpv1alpha1.QuotaConfig{
		MaxJobStarts:  int32Ptr(1),
		WindowSeconds: int32Ptr(3600),
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent).
		WithStatusSubresource(agent).
		Build()

	r := &JobReconciler{Client: c, Scheme: scheme}
	ctx := context.Background()

	if err := r.recordJobStart(ctx, agent, job, quota); err != nil {
		t.Fatalf("recordJobStart failed: %v", err)
	}

	var updated kubeadpv1alpha1.Agent
	if err := c.Get(ctx, types.NamespacedName{Name: agent.Name, Namespace: agent.Namespace}, &updated); err != nil {
		t.Fatalf("get agent failed: %v", err)
	}
	if len(updated.Status.JobStartHistory) != 1 {
		t.Fatalf("expected 1 job start recorded, got %d", len(updated.Status.JobStartHistory))
	}

	hasQuota, _, err := r.checkAgentQuota(ctx, &updated, quota)
	if err != nil {
		t.Fatalf("checkAgentQuota failed: %v", err)
	}
	if hasQuota {
		t.Fatal("expected hasQuota=false when inherited quota is exhausted")
	}

	if err := r.removeJobStart(ctx, &updated, job, quota); err != nil {
		t.Fatalf("removeJobStart failed: %v", err)
	}
	if err := c.Get(ctx, types.NamespacedName{Name: agent.Name, Namespace: agent.Namespace}, &updated); err != nil {
		t.Fatalf("get agent failed: %v", err)
	}
	if len(updated.Status.JobStartHistory) != 0 {
		t.Fatalf("expected 0 job starts after rollback, got %d", len(updated.Status.JobStartHistory))
	}
}
