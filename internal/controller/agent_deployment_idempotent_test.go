// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"context"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

func TestReconcileDeploymentIdempotentNoUpdateOnSecondReconcile(t *testing.T) {
	scheme := newTestAgentReconcilerScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "idem-worker",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
		},
	}

	var deployUpdates int
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, &kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "default"}}).
		WithStatusSubresource(agent).
		WithInterceptorFuncs(interceptor.Funcs{
			Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				if _, ok := obj.(*appsv1.Deployment); ok {
					deployUpdates++
				}
				return cl.Update(ctx, obj, opts...)
			},
		}).
		Build()

	r := &AgentReconciler{
		Client:   c,
		Scheme:   scheme,
		Recorder: events.NewFakeRecorder(10),
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: agent.Name, Namespace: agent.Namespace}}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}

	var dep1 appsv1.Deployment
	depKey := types.NamespacedName{Name: ServerDeploymentName(agent.Name), Namespace: agent.Namespace}
	if err := c.Get(context.Background(), depKey, &dep1); err != nil {
		t.Fatalf("get deployment after first reconcile: %v", err)
	}
	hash1 := dep1.Annotations[DeploymentSpecHashAnnotationKey]
	if hash1 == "" {
		t.Fatalf("expected %s annotation to be set", DeploymentSpecHashAnnotationKey)
	}
	workerHash1 := dep1.Spec.Template.Annotations[WorkerConfigHashAnnotationKey]

	deployUpdates = 0
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	if deployUpdates != 0 {
		t.Fatalf("expected 0 Deployment updates on unchanged second reconcile, got %d", deployUpdates)
	}

	var dep2 appsv1.Deployment
	if err := c.Get(context.Background(), depKey, &dep2); err != nil {
		t.Fatalf("get deployment after second reconcile: %v", err)
	}
	if dep2.Annotations[DeploymentSpecHashAnnotationKey] != hash1 {
		t.Fatalf("deployment spec hash changed: %q -> %q", hash1, dep2.Annotations[DeploymentSpecHashAnnotationKey])
	}
	if dep2.Spec.Template.Annotations[WorkerConfigHashAnnotationKey] != workerHash1 {
		t.Fatalf("worker config hash changed: %q -> %q", workerHash1, dep2.Spec.Template.Annotations[WorkerConfigHashAnnotationKey])
	}
}

func TestReconcileOrchestratorLiveApplyBareSessionDoesNotRollDeployment(t *testing.T) {
	scheme := newTestAgentReconcilerScheme(t)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "idem-orch",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:        []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions},
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
		},
		Status: kubeadpv1alpha1.AgentStatus{
			Worker: &kubeadpv1alpha1.WorkerStatus{
				Features: []string{kubeadp.FeatureSessionsApply},
			},
		},
	}

	var deployUpdates int
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, &kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "default"}}).
		WithStatusSubresource(agent).
		WithInterceptorFuncs(interceptor.Funcs{
			Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				if _, ok := obj.(*appsv1.Deployment); ok {
					deployUpdates++
				}
				return cl.Update(ctx, obj, opts...)
			},
		}).
		Build()

	r := &AgentReconciler{
		Client:   c,
		Scheme:   scheme,
		Recorder: events.NewFakeRecorder(10),
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: agent.Name, Namespace: agent.Namespace}}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}

	var dep1 appsv1.Deployment
	depKey := types.NamespacedName{Name: ServerDeploymentName(agent.Name), Namespace: agent.Namespace}
	if err := c.Get(context.Background(), depKey, &dep1); err != nil {
		t.Fatalf("get deployment: %v", err)
	}
	orchHash1 := dep1.Spec.Template.Annotations[OrchestratorConfigHashAnnotationKey]
	if orchHash1 == "" {
		t.Fatalf("expected %s to be set", OrchestratorConfigHashAnnotationKey)
	}

	// Add a bare AgentSession; with sessions.apply active this must not roll the orchestrator Deployment.
	sess := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "live-session",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSessionSpec{
			AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: agent.Name},
		},
	}
	if err := c.Create(context.Background(), sess); err != nil {
		t.Fatalf("create AgentSession: %v", err)
	}

	deployUpdates = 0
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("second reconcile after adding bare session: %v", err)
	}
	if deployUpdates != 0 {
		t.Fatalf("expected 0 Deployment updates when adding bare session with sessions.apply, got %d", deployUpdates)
	}

	var dep2 appsv1.Deployment
	if err := c.Get(context.Background(), depKey, &dep2); err != nil {
		t.Fatalf("get deployment after session create: %v", err)
	}
	if dep2.Spec.Template.Annotations[OrchestratorConfigHashAnnotationKey] != orchHash1 {
		t.Fatalf("orchestrator config hash changed on bare session create: %q -> %q", orchHash1, dep2.Spec.Template.Annotations[OrchestratorConfigHashAnnotationKey])
	}
}
