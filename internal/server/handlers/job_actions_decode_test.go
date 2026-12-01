// Copyright Contributors to the KubeOpenCode project

package handlers

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
)

func TestJobActionRejectsMalformedAndOversizedJSON(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := kubeopenv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add scheme: %v", err)
	}
	job := &kubeopenv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "default"},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(job).Build()
	h := NewJobActionHandler(c, nil, "cluster.local")

	t.Run("Pause rejects malformed JSON instead of silently resuming", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/namespaces/default/jobs/job-1/pause", bytes.NewBufferString(`{bad json`))
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("namespace", "default")
		rctx.URLParams.Add("name", "job-1")
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))

		w := httptest.NewRecorder()
		h.Pause(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("Retry rejects oversized JSON body", func(t *testing.T) {
		big := append([]byte(`{"prompt":"`), bytes.Repeat([]byte("a"), maxActionBodyBytes+10)...)
		big = append(big, []byte(`"}`)...)
		req := httptest.NewRequest(http.MethodPost, "/namespaces/default/jobs/job-1/retry", bytes.NewReader(big))
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("namespace", "default")
		rctx.URLParams.Add("name", "job-1")
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))

		w := httptest.NewRecorder()
		h.Retry(w, req)
		if w.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 Bad Request for oversized body, got %d", w.Code)
		}
	})
}
