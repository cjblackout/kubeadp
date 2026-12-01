// Copyright Contributors to the KubeOpenCode project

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
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
)

func TestSuspendedAgentSkipsWorkerSync(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add corev1: %v", err)
	}
	if err := appsv1.AddToScheme(scheme); err != nil {
		t.Fatalf("add appsv1: %v", err)
	}
	if err := kubeopenv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add kubeopenv1alpha1: %v", err)
	}

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	agent := &kubeopenv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "suspended-agent",
			Namespace: "default",
		},
		Spec: kubeopenv1alpha1.AgentSpec{
			WorkspaceDir: "/workspace",
			Suspend:      true,
		},
		Status: kubeopenv1alpha1.AgentStatus{
			URL: srv.URL,
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent).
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
