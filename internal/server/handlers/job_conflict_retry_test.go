// Copyright Contributors to the KubeOpenCode project

package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
)

func TestJobUpdatesRetryOnConflict(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := kubeopenv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add scheme: %v", err)
	}

	t.Run("Stop retries on conflict", func(t *testing.T) {
		job := &kubeopenv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "default"},
		}
		job.Status.Phase = kubeopenv1alpha1.JobPhaseRunning

		var updateCalls atomic.Int32
		c := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(job).
			WithInterceptorFuncs(interceptor.Funcs{
				Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
					if updateCalls.Add(1) == 1 {
						return apierrors.NewConflict(schema.GroupResource{Group: "kubeopencode.io", Resource: "jobs"}, obj.GetName(), nil)
					}
					return cl.Update(ctx, obj, opts...)
				},
			}).
			Build()

		h := NewJobHandler(c, nil, nil)
		req := httptest.NewRequest(http.MethodPost, "/namespaces/default/jobs/job-1/stop", nil)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("namespace", "default")
		rctx.URLParams.Add("name", "job-1")
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))

		w := httptest.NewRecorder()
		h.Stop(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 OK after conflict retry, got %d: %s", w.Code, w.Body.String())
		}
		if updateCalls.Load() != 2 {
			t.Errorf("expected 2 Update attempts, got %d", updateCalls.Load())
		}
	})

	t.Run("appendActionRequest retries on conflict", func(t *testing.T) {
		origWait := actionResultWait
		actionResultWait = 0
		defer func() { actionResultWait = origWait }()

		job := &kubeopenv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: "job-2", Namespace: "default"},
		}

		var updateCalls atomic.Int32
		c := fake.NewClientBuilder().
			WithScheme(scheme).
			WithObjects(job).
			WithInterceptorFuncs(interceptor.Funcs{
				Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
					if updateCalls.Add(1) == 1 {
						return apierrors.NewConflict(schema.GroupResource{Group: "kubeopencode.io", Resource: "jobs"}, obj.GetName(), nil)
					}
					return cl.Update(ctx, obj, opts...)
				},
			}).
			Build()

		h := NewJobActionHandler(c, nil, "cluster.local")
		req := httptest.NewRequest(http.MethodPost, "/namespaces/default/jobs/job-2/kill", nil)
		w := httptest.NewRecorder()
		h.appendActionRequest(w, req, "default", "job-2", kubeopenv1alpha1.JobActionRequest{Type: "kill"}, "killed")

		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 OK after conflict retry, got %d: %s", w.Code, w.Body.String())
		}
		if updateCalls.Load() != 2 {
			t.Errorf("expected 2 Update attempts, got %d", updateCalls.Load())
		}
	})
}
