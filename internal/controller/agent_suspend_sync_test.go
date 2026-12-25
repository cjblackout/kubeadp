// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestSuspendedAgentSkipsWorkerSync(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add corev1: %v", err)
	}
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatalf("add appsv1: %v", err)
	}
	if err := rbacv1.AddToScheme(scheme); err != nil {
		t.Fatalf("add rbacv1: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add kubeadpv1alpha1: %v", err)
	}

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "suspended-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			TeamRef:      &kubeadpv1alpha1.TeamReference{Name: "default"},
			WorkspaceDir: "/workspace",
			Suspend:      true,
		},
		Status: kubeadpv1alpha1.AgentStatus{
			URL: srv.URL,
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, &kubeadpv1alpha1.Team{ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "default"}}).
		WithStatusSubresource(agent).
		Build()

	r := &AgentReconciler{
		Client:   c,
		Scheme:   scheme,
		Recorder: events.NewFakeRecorder(10),
	}

	res, err := r.Reconcile(context.Background(), ctrl.Request{
		NamespacedName: types.NamespacedName{Name: agent.Name, Namespace: agent.Namespace},
	})
	if err != nil {
		t.Fatalf("Reconcile returned error: %v", err)
	}
	if hits.Load() != 0 {
		t.Errorf("expected 0 worker HTTP requests for suspended agent, got %d", hits.Load())
	}
	if res.RequeueAfter != DefaultServerReconcileInterval {
		t.Errorf("expected RequeueAfter=%v, got %v", DefaultServerReconcileInterval, res.RequeueAfter)
	}
}
