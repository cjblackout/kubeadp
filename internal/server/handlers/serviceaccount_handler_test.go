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
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

func TestServiceAccountHandler(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	saInUse := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "runner-sa",
			Namespace: "default",
			Labels:    map[string]string{"env": "dev"},
		},
		ImagePullSecrets: []corev1.LocalObjectReference{{Name: "regcred"}},
	}
	saUnused := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{Name: "unused-sa", Namespace: "default"},
	}
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "agent-1", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
	}

	k8sClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(saInUse, saUnused, agent,
		&corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: a2a.AgentSAName("agent-1"), Namespace: "default"}},
	).Build()
	h := NewServiceAccountHandler(k8sClient)

	r := chi.NewRouter()
	r.Get("/api/v1/namespaces/{namespace}/serviceaccounts", h.List)
	r.Post("/api/v1/namespaces/{namespace}/serviceaccounts", h.Create)
	r.Get("/api/v1/namespaces/{namespace}/serviceaccounts/{name}", h.Get)
	r.Delete("/api/v1/namespaces/{namespace}/serviceaccounts/{name}", h.Delete)

	t.Run("list service accounts with references", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/default/serviceaccounts", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var resp types.ServiceAccountListResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(resp.ServiceAccounts) != 3 {
			t.Fatalf("expected 3 service accounts, got %d", len(resp.ServiceAccounts))
		}
	})

	t.Run("create rejects invalid DNS-1123 label", func(t *testing.T) {
		body, _ := json.Marshal(types.CreateServiceAccountRequest{Name: "Invalid_Name"})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/default/serviceaccounts", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("expected 422, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("create valid service account", func(t *testing.T) {
		body, _ := json.Marshal(types.CreateServiceAccountRequest{Name: "new-sa", Labels: map[string]string{"team": "core"}})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/default/serviceaccounts", bytes.NewReader(body))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusCreated {
			t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("delete refuses 409 when referenced by agent", func(t *testing.T) {
		// The Agent's operator-managed account is always referenced.
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/namespaces/default/serviceaccounts/"+a2a.AgentSAName("agent-1"), nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusConflict {
			t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("delete succeeds when unreferenced", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodDelete, "/api/v1/namespaces/default/serviceaccounts/unused-sa", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusNoContent {
			t.Fatalf("expected 204, got %d: %s", rec.Code, rec.Body.String())
		}
	})
}
