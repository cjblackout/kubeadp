// Copyright Contributors to the kubeadp project

package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func a2aPolicyObject(name, ns string) *kubeadpv1alpha1.A2APolicy {
	return &kubeadpv1alpha1.A2APolicy{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: kubeadpv1alpha1.A2APolicySpec{
			Rules: []kubeadpv1alpha1.A2APolicyRule{},
		},
	}
}

func newA2APolicyTestRouter(h *A2APoliciesHandler) http.Handler {
	r := chi.NewRouter()
	r.Route("/api/v1/namespaces/{namespace}/a2apolicies", func(r chi.Router) {
		r.Get("/", h.List)
		r.Post("/", h.Create)
		r.Get("/{name}", h.Get)
		r.Put("/{name}", h.Update)
		r.Delete("/{name}", h.Delete)
	})
	return r
}

// TestA2APoliciesAuthDisabledRefusesEdit verifies that with authentication
// switched off, creating, updating and deleting an A2APolicy answers 403 with a
// clear message, while reads (list and get) still work.
func TestA2APoliciesAuthDisabledRefusesEdit(t *testing.T) {
	k8sClient := fake.NewClientBuilder().WithScheme(newTestScheme()).WithRuntimeObjects(a2aPolicyObject("exist", "ns1")).Build()
	h := NewA2APoliciesHandler(k8sClient, false)
	router := newA2APolicyTestRouter(h)

	// Reads are still allowed.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/ns1/a2apolicies/", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("namespace", "ns1")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200: %s", w.Code, w.Body.String())
	}

	req = httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/ns1/a2apolicies/exist", nil)
	rctx = chi.NewRouteContext()
	rctx.URLParams.Add("namespace", "ns1")
	rctx.URLParams.Add("name", "exist")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	w = httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("get status = %d, want 200: %s", w.Code, w.Body.String())
	}

	// Each edit verb answers 403 without touching the client.
	createBody, _ := json.Marshal(A2APolicyCreateRequest{Name: "new", Spec: kubeadpv1alpha1.A2APolicySpec{}})
	cases := []struct {
		method string
		path   string
		body   []byte
	}{
		{http.MethodPost, "/api/v1/namespaces/ns1/a2apolicies/", createBody},
		{http.MethodPut, "/api/v1/namespaces/ns1/a2apolicies/exist", []byte(`{}`)},
		{http.MethodDelete, "/api/v1/namespaces/ns1/a2apolicies/exist", nil},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewReader(tc.body))
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("namespace", "ns1")
		rctx.URLParams.Add("name", "exist")
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s %s status = %d, want 403: %s", tc.method, tc.path, w.Code, w.Body.String())
		}
		if w.Body.String() == "" {
			t.Fatalf("%s %s: expected a 403 explanation body", tc.method, tc.path)
		}
	}

	// The key insight: nothing was created, updated or deleted.
	var list kubeadpv1alpha1.A2APolicyList
	if err := k8sClient.List(context.Background(), &list, client.InNamespace("ns1")); err != nil {
		t.Fatalf("list client: %v", err)
	}
	if len(list.Items) != 1 {
		t.Fatalf("client has %d policies, want 1 (edits must not reach the store)", len(list.Items))
	}
}

// TestA2APoliciesAuthEnabledAllowsEdit verifies that with authentication
// enabled the handler edits as before (regression guard for the gate).
func TestA2APoliciesAuthEnabledAllowsEdit(t *testing.T) {
	k8sClient := fake.NewClientBuilder().WithScheme(newTestScheme()).Build()
	h := NewA2APoliciesHandler(k8sClient, true)
	router := newA2APolicyTestRouter(h)

	createBody, _ := json.Marshal(A2APolicyCreateRequest{
		Name: "new",
		Spec: kubeadpv1alpha1.A2APolicySpec{Rules: []kubeadpv1alpha1.A2APolicyRule{}},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/ns1/a2apolicies/", bytes.NewReader(createBody))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("namespace", "ns1")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201: %s", w.Code, w.Body.String())
	}

	var p kubeadpv1alpha1.A2APolicy
	if err := k8sClient.Get(context.Background(), client.ObjectKey{Namespace: "ns1", Name: "new"}, &p); err != nil {
		t.Fatalf("get created policy: %v", err)
	}
}
