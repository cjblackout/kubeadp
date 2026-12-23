// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	crfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestAgentSessionCreate(t *testing.T) {
	orchAgent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Role:     kubeadpv1alpha1.AgentRoleOrchestrator,
			Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}},
		},
	}
	workerAgent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{Role: kubeadpv1alpha1.AgentRoleWorker},
	}
	defaultRoleAgent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "default-role", Namespace: "default"},
	}

	c := crfake.NewClientBuilder().
		WithScheme(newTestScheme()).
		WithObjects(orchAgent, workerAgent, defaultRoleAgent).
		Build()
	h := NewAgentSessionHandler(c, fake.NewSimpleClientset(), "cluster.local")

	tests := []struct {
		name     string
		body     string
		wantCode int
		wantBody string
	}{
		{
			name:     "orchestrator ok",
			body:     `{"name":"s1","agentName":"orch","project":"web"}`,
			wantCode: http.StatusCreated,
		},
		{
			name:     "project is required",
			body:     `{"name":"s1","agentName":"orch"}`,
			wantCode: http.StatusBadRequest,
			wantBody: "project is required",
		},
		{
			name:     "project not attached to the agent",
			body:     `{"name":"s1","agentName":"orch","project":"other"}`,
			wantCode: http.StatusBadRequest,
			wantBody: "project other is not attached to agent orch; attached projects: web",
		},
		{
			name:     "worker rejected with 422",
			body:     `{"name":"s2","agentName":"worker","project":"web"}`,
			wantCode: http.StatusUnprocessableEntity,
			wantBody: "agent worker is a worker; sessions run on orchestrator agents",
		},
		{
			name:     "empty role treated as worker and rejected with 422",
			body:     `{"name":"s3","agentName":"default-role","project":"web"}`,
			wantCode: http.StatusUnprocessableEntity,
			wantBody: "agent default-role is a worker; sessions run on orchestrator agents",
		},
		{
			name:     "missing agent returns 404",
			body:     `{"name":"s4","agentName":"missing","project":"web"}`,
			wantCode: http.StatusNotFound,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/default/agentsessions", strings.NewReader(tc.body))
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("namespace", "default")
			req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
			w := httptest.NewRecorder()

			h.Create(w, req)

			if w.Code != tc.wantCode {
				t.Fatalf("status %d, want %d: %s", w.Code, tc.wantCode, w.Body.String())
			}
			if tc.wantBody != "" && !strings.Contains(w.Body.String(), tc.wantBody) {
				t.Fatalf("body %q does not contain %q", w.Body.String(), tc.wantBody)
			}
		})
	}
}
