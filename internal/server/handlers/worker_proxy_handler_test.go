// Copyright Contributors to the kubeadp project

package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestStartWorkerJob_InvalidJSON(t *testing.T) {
	h := NewAgentWorkerHandler(nil, "cluster.local")
	r := chi.NewRouter()
	r.Post("/api/v1/namespaces/{namespace}/agents/{name}/worker/jobs", h.StartWorkerJob)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/default/agents/dev/worker/jobs", strings.NewReader("{bad"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest && w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 400 or 500 (no k8s client), got %d: %s", w.Code, w.Body.String())
	}
}
