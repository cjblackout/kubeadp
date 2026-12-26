// Copyright Contributors to the kubeadp project

package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// Agents no longer take a serviceAccountName: the operator always runs an
// Agent as its own generated ServiceAccount. A manifest that still carries the
// retired field is refused by name instead of losing it silently.
func TestAgentCreateRefusesServiceAccountName(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	k8sClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	h := NewAgentHandler(k8sClient)

	r := chi.NewRouter()
	r.Post("/api/v1/namespaces/{namespace}/agents", h.Create)

	body := `{"metadata":{"name":"legacy-sa-agent"},"spec":{"teamRef":{"name":"default"},"workspaceDir":"/workspace","serviceAccountName":"default"}}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/default/agents", strings.NewReader(body))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "serviceAccountName") {
		t.Fatalf("expected 400 naming the field, got %d: %s", rec.Code, rec.Body.String())
	}
}
