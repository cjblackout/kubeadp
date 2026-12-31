// Copyright Contributors to the kubeadp project

package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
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

	t.Run("returns CRD spec schema when client is configured", func(t *testing.T) {
		scheme := runtime.NewScheme()
		if err := apiextensionsv1.AddToScheme(scheme); err != nil {
			t.Fatalf("add scheme: %v", err)
		}
		crd := &apiextensionsv1.CustomResourceDefinition{
			ObjectMeta: metav1.ObjectMeta{Name: "agents.kubeadp.io"},
			Spec: apiextensionsv1.CustomResourceDefinitionSpec{
				Versions: []apiextensionsv1.CustomResourceDefinitionVersion{
					{
						Name:   "v1alpha1",
						Served: true,
						Schema: &apiextensionsv1.CustomResourceValidation{
							OpenAPIV3Schema: &apiextensionsv1.JSONSchemaProps{
								Type: "object",
								Properties: map[string]apiextensionsv1.JSONSchemaProps{
									"spec": {
										Type: "object",
										Properties: map[string]apiextensionsv1.JSONSchemaProps{
											"podSpec": {Type: "object"},
										},
									},
								},
							},
						},
					},
				},
			},
		}
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(crd).Build()
		handler := NewFeaturesHandler(cl)
		router := chi.NewRouter()
		router.Get("/api/v1/schemas/{kind}", handler.Schema)

		req := httptest.NewRequest(http.MethodGet, "/api/v1/schemas/Agent", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if body["version"] != "v1alpha1" {
			t.Fatalf("expected version v1alpha1, got %v", body["version"])
		}
		if _, ok := body["schema"].(map[string]any); !ok {
			t.Fatalf("expected schema object in response, got %v", body["schema"])
		}
	})
}
