// Copyright Contributors to the kubeadp project

package handlers

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestSubresourceRoutesUseServerClient(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add scheme: %v", err)
	}

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "default"},
	}
	job.Status.Phase = kubeadpv1alpha1.JobPhaseRunning

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "agent-1", Namespace: "default"},
	}

	session := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "agent-1", Namespace: "default"},
	}

	serverClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(job, agent, session).Build()
	forbiddingClient := fake.NewClientBuilder().WithScheme(scheme).WithObjects(job, agent, session).
		WithInterceptorFuncs(interceptor.Funcs{
			Update: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.UpdateOption) error {
				return apierrors.NewForbidden(schema.GroupResource{Group: "kubeadp.io"}, obj.GetName(), nil)
			},
		}).Build()

	t.Run("JobHandler.Stop uses defaultClient", func(t *testing.T) {
		h := NewJobHandler(serverClient)
		req := httptest.NewRequest(http.MethodPost, "/namespaces/default/jobs/job-1/stop", nil)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("namespace", "default")
		rctx.URLParams.Add("name", "job-1")
		ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rctx)
		ctx = context.WithValue(ctx, ClientContextKey{}, forbiddingClient)
		req = req.WithContext(ctx)

		w := httptest.NewRecorder()
		h.Stop(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("expected 200 OK, got %d: %s", w.Code, w.Body.String())
		}
	})

	t.Run("AgentSessionHandler.UpdateShare and DeleteShare use defaultClient", func(t *testing.T) {
		h := NewAgentSessionHandler(serverClient, k8sfake.NewSimpleClientset(), "cluster.local")
		req := httptest.NewRequest(http.MethodPost, "/namespaces/default/agentsessions/agent-1/share", bytes.NewBufferString(`{"enabled":true}`))
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("namespace", "default")
		rctx.URLParams.Add("name", "agent-1")
		ctx := context.WithValue(req.Context(), chi.RouteCtxKey, rctx)
		ctx = context.WithValue(ctx, ClientContextKey{}, forbiddingClient)
		req = req.WithContext(ctx)

		w := httptest.NewRecorder()
		h.UpdateShare(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("UpdateShare: expected 200 OK, got %d: %s", w.Code, w.Body.String())
		}

		delReq := httptest.NewRequest(http.MethodDelete, "/namespaces/default/agentsessions/agent-1/share", nil)
		delReq = delReq.WithContext(ctx)
		wDel := httptest.NewRecorder()
		h.DeleteShare(wDel, delReq)
		if wDel.Code != http.StatusOK {
			t.Fatalf("DeleteShare: expected 200 OK, got %d: %s", wDel.Code, wDel.Body.String())
		}
	})
}
