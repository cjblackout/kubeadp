// Copyright Contributors to the kubeadp project

package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/validation/field"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

func TestWriteK8sError(t *testing.T) {
	gr := schema.GroupResource{Group: "kubeadp.io", Resource: "agents"}

	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantMsg    string
	}{
		{
			name: "invalid with nil field strips prefix",
			err: apierrors.NewInvalid(
				schema.GroupKind{Group: "kubeadp.io", Kind: "Agent"},
				"x",
				field.ErrorList{field.Invalid(nil, "spec.worker", "spec.worker is not allowed when spec.role=orchestrator")},
			),
			wantStatus: http.StatusUnprocessableEntity,
			wantMsg:    `Agent.kubeadp.io "x" is invalid: Invalid value: "spec.worker": spec.worker is not allowed when spec.role=orchestrator`,
		},
		{
			name:       "already exists",
			err:        apierrors.NewAlreadyExists(gr, "x"),
			wantStatus: http.StatusConflict,
		},
		{
			name:       "not found",
			err:        apierrors.NewNotFound(gr, "x"),
			wantStatus: http.StatusNotFound,
		},
		{
			name:       "bad request",
			err:        apierrors.NewBadRequest("bad"),
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "forbidden",
			err:        apierrors.NewForbidden(gr, "x", errors.New("denied")),
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "conflict",
			err:        apierrors.NewConflict(gr, "x", errors.New("rv mismatch")),
			wantStatus: http.StatusConflict,
		},
		{
			name:       "too many requests",
			err:        apierrors.NewTooManyRequests("slow down", 5),
			wantStatus: http.StatusTooManyRequests,
		},
		{
			name:       "generic error stays 500",
			err:        errors.New("boom"),
			wantStatus: http.StatusInternalServerError,
			wantMsg:    "boom",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writeK8sError(rec, "Failed to create agent", tc.err)

			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d (body: %s)", rec.Code, tc.wantStatus, rec.Body.String())
			}

			var resp types.ErrorResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatalf("unmarshal response: %v", err)
			}
			if resp.Code != float64(tc.wantStatus) {
				t.Errorf("resp.Code = %v, want %d", resp.Code, tc.wantStatus)
			}
			if resp.Error != "Failed to create agent" {
				t.Errorf("resp.Error = %q, want %q", resp.Error, "Failed to create agent")
			}
			if tc.wantMsg != "" && resp.Message != tc.wantMsg {
				t.Errorf("resp.Message = %q, want %q", resp.Message, tc.wantMsg)
			}
		})
	}
}

func TestAgentCreate_OrchestratorWithWorkerReturns422(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if ag, ok := obj.(*kubeadpv1alpha1.Agent); ok && ag.Spec.Role == kubeadpv1alpha1.AgentRoleOrchestrator && ag.Spec.Worker != nil {
					return apierrors.NewInvalid(
						schema.GroupKind{Group: "kubeadp.io", Kind: "Agent"},
						ag.Name,
						field.ErrorList{field.Invalid(nil, "spec.worker", "spec.worker is not allowed when spec.role=orchestrator")},
					)
				}
				return cl.Create(ctx, obj, opts...)
			},
		}).
		Build()

	h := NewAgentHandler(c)
	body := `{"metadata":{"name":"orch-bad"},"spec":{"teamRef":{"name":"default"},"role":"orchestrator","workspaceDir":"/workspace","projects":[{"name":"web"}],"worker":{"gcMaxAgeDays":4}}}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/default/agents", bytes.NewBufferString(body))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("namespace", "default")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))

	rec := httptest.NewRecorder()
	h.Create(rec, req)

	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422 (body: %s)", rec.Code, rec.Body.String())
	}

	var resp types.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.Code != float64(http.StatusUnprocessableEntity) {
		t.Errorf("resp.Code = %v, want 422", resp.Code)
	}
	if resp.Message == "" || resp.Message == "<nil>: " {
		t.Errorf("unexpected resp.Message: %q", resp.Message)
	}
}

var _ = metav1.Status{}
