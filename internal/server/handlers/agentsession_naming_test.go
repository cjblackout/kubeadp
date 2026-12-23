// Copyright Contributors to the kubeadp project

package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

func TestAgentSessionPerAgentNaming(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	orch1 := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch-1", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Role:     kubeadpv1alpha1.AgentRoleOrchestrator,
			Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}},
		},
	}
	orch2 := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch-2", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Role:     kubeadpv1alpha1.AgentRoleOrchestrator,
			Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}},
		},
	}

	k8sClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(orch1, orch2).Build()
	h := NewAgentSessionHandler(k8sClient, k8sfake.NewSimpleClientset(), "cluster.local")

	r := chi.NewRouter()
	r.Post("/api/v1/namespaces/{namespace}/agentsessions", h.Create)

	create := func(agentName, name string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(types.CreateAgentSessionRequest{Name: name, AgentName: agentName, Project: "web"})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/default/agentsessions", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// First agent gets resource name "test" and displayName "test".
	rec1 := create("orch-1", "test")
	if rec1.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec1.Code, rec1.Body.String())
	}
	var resp1 types.AgentSessionResponse
	_ = json.Unmarshal(rec1.Body.Bytes(), &resp1)
	if resp1.Name != "test" || resp1.DisplayName != "test" {
		t.Fatalf("unexpected first response: %+v", resp1)
	}

	// Second agent with same visible name "test" gets resource name "orch-2-test" and displayName "test".
	rec2 := create("orch-2", "test")
	if rec2.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec2.Code, rec2.Body.String())
	}
	var resp2 types.AgentSessionResponse
	_ = json.Unmarshal(rec2.Body.Bytes(), &resp2)
	if resp2.Name != "orch-2-test" || resp2.DisplayName != "test" {
		t.Fatalf("unexpected second response: %+v", resp2)
	}

	// Same agent + same displayName returns 409 Conflict.
	rec3 := create("orch-1", "test")
	if rec3.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", rec3.Code, rec3.Body.String())
	}
}
