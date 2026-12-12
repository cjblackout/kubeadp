// Copyright Contributors to the kubeadp project

package handlers

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

func TestAgentCreateInvalidServiceAccountName(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	k8sClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	h := NewAgentHandler(k8sClient)

	r := chi.NewRouter()
	r.Post("/api/v1/namespaces/{namespace}/agents", h.Create)

	body, _ := json.Marshal(types.CreateAgentRequest{
		Name:               "bad-sa-agent",
		TeamRef:            &kubeadpv1alpha1.TeamReference{Name: "default"},
		WorkspaceDir:       "/workspace",
		ServiceAccountName: "/default",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/default/agents", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "serviceAccountName") {
		t.Fatalf("expected error message to mention serviceAccountName, got: %s", rec.Body.String())
	}
}
