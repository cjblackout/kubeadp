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
			Hosts:    []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions},
			Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}},
		},
	}
	orch2 := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch-2", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:    []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions},
			Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}},
		},
	}

	k8sClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(orch1, orch2).Build()
	h := NewAgentSessionHandler(k8sClient, k8sfake.NewSimpleClientset(), "cluster.local")

	r := chi.NewRouter()
	r.Post("/api/v1/namespaces/{namespace}/agentsessions", h.Create)

	create := func(agentName, displayName string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(types.CreateAgentSessionRequest{Model: "m", DisplayName: displayName, AgentName: agentName, Project: "web"})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/default/agentsessions", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// First agent derives resource name "test-orch-1" and displayName "test".
	rec1 := create("orch-1", "test")
	if rec1.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec1.Code, rec1.Body.String())
	}
	var resp1 types.AgentSessionResponse
	_ = json.Unmarshal(rec1.Body.Bytes(), &resp1)
	if resp1.Name != "test-orch-1" || resp1.DisplayName != "test" {
		t.Fatalf("unexpected first response: %+v", resp1)
	}

	// Second agent with same display name gets its own derived name "test-orch-2".
	rec2 := create("orch-2", "test")
	if rec2.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec2.Code, rec2.Body.String())
	}
	var resp2 types.AgentSessionResponse
	_ = json.Unmarshal(rec2.Body.Bytes(), &resp2)
	if resp2.Name != "test-orch-2" || resp2.DisplayName != "test" {
		t.Fatalf("unexpected second response: %+v", resp2)
	}

	// Same agent + same displayName returns 409 Conflict.
	rec3 := create("orch-1", "test")
	if rec3.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", rec3.Code, rec3.Body.String())
	}
}

func TestAgentSessionExplicitNameAndLongName(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	orch := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch-1", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:    []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions},
			Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}},
		},
	}

	k8sClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(orch).Build()
	h := NewAgentSessionHandler(k8sClient, k8sfake.NewSimpleClientset(), "cluster.local")

	r := chi.NewRouter()
	r.Post("/api/v1/namespaces/{namespace}/agentsessions", h.Create)

	// An explicit name is kept as-is.
	body, _ := json.Marshal(types.CreateAgentSessionRequest{Model: "m", Name: "my-session", DisplayName: "Trello", AgentName: "orch-1", Project: "web"})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/default/agentsessions", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp types.AgentSessionResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Name != "my-session" || resp.DisplayName != "Trello" {
		t.Fatalf("unexpected explicit-name response: %+v", resp)
	}

	// A display name without a usable character is refused.
	body2, _ := json.Marshal(types.CreateAgentSessionRequest{Model: "m", DisplayName: "!!!", AgentName: "orch-1", Project: "web"})
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/default/agentsessions", bytes.NewReader(body2)))
	if rec2.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unusable display name, got %d: %s", rec2.Code, rec2.Body.String())
	}

	// A long display name produces a derived name within the 63-char limit.
	long := "this-is-a-very-long-display-name-that-would-easily-exceed-the-kubernetes-dns-label-limit-of-63-characters"
	body3, _ := json.Marshal(types.CreateAgentSessionRequest{Model: "m", DisplayName: long, AgentName: "orch-1", Project: "web"})
	rec3 := httptest.NewRecorder()
	r.ServeHTTP(rec3, httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/default/agentsessions", bytes.NewReader(body3)))
	if rec3.Code != http.StatusCreated {
		t.Fatalf("expected 201 for long name, got %d: %s", rec3.Code, rec3.Body.String())
	}
	var resp3 types.AgentSessionResponse
	_ = json.Unmarshal(rec3.Body.Bytes(), &resp3)
	if len(resp3.Name) > 63 || resp3.Name == "" {
		t.Fatalf("derived name %q exceeds 63 chars or is empty", resp3.Name)
	}
}
