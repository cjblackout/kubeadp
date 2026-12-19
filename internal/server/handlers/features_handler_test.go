// Copyright Contributors to the kubeadp project

package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestFeaturesHandler_Schema(t *testing.T) {
	h := NewFeaturesHandler(nil)
	r := chi.NewRouter()
	r.Get("/api/v1/schemas/{kind}", h.Schema)

	t.Run("known kind returns 200", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/schemas/Agent", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal response: %v", err)
		}
		if body["kind"] != "Agent" {
			t.Fatalf("expected kind Agent, got %v", body["kind"])
		}
	})

	t.Run("unknown kind returns 404 with error body", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/schemas/NonExistentKind", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404, got %d: %s", rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal error response: %v", err)
		}
		if _, ok := body["error"]; !ok {
			t.Fatalf("expected error field in 404 body, got %v", body)
		}
	})
}
