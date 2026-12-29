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
	crfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestJobCreateAgentRole(t *testing.T) {
	orchAgent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "orch", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{Hosts: []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostSessions}},
	}
	workerAgent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:    []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}},
		},
	}
	defaultRoleAgent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "default-role", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}},
		},
	}

	c := crfake.NewClientBuilder().
		WithScheme(newTestScheme()).
		WithObjects(orchAgent, workerAgent, defaultRoleAgent).
		Build()
	h := NewJobHandler(c)

	tests := []struct {
		name     string
		body     string
		wantCode int
		wantBody string
	}{
		{
			name:     "worker ok",
			body:     `{"name":"j1","description":"hi","agentRef":{"name":"worker"},"project":"web","model":"m"}`,
			wantCode: http.StatusCreated,
		},
		{
			name:     "empty role treated as worker ok",
			body:     `{"name":"j2","description":"hi","agentRef":{"name":"default-role"},"project":"web","model":"m"}`,
			wantCode: http.StatusCreated,
		},
		{
			name:     "orchestrator rejected with 422",
			body:     `{"name":"j3","description":"hi","agentRef":{"name":"orch"},"project":"web","model":"m"}`,
			wantCode: http.StatusUnprocessableEntity,
			wantBody: "Agent orch does not host jobs",
		},
		{
			name:     "missing agent allowed with 201",
			body:     `{"name":"j4","description":"hi","agentRef":{"name":"missing"},"project":"web","model":"m"}`,
			wantCode: http.StatusCreated,
		},
		{
			name:     "project is required",
			body:     `{"name":"j5","description":"hi","agentRef":{"name":"worker"}}`,
			wantCode: http.StatusBadRequest,
			wantBody: "project is required",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/default/jobs", strings.NewReader(tc.body))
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
