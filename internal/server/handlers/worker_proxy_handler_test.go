// Copyright Contributors to the kubeadp project

package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

func TestStartWorkerJob_InvalidJSON(t *testing.T) {
	h := NewAgentWorkerHandler(nil, "cluster.local")
	r := chi.NewRouter()
	r.Post("/api/v1/namespaces/{namespace}/agents/{name}/worker/jobs", h.StartWorkerJob)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/default/agents/dev/worker/jobs", strings.NewReader("{bad"))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest && w.Code != http.StatusInternalServerError {
		t.Fatalf("expected 400 or 500 (no k8s client), got %d: %s", w.Code, w.Body.String())
	}
}

func TestStartWorkerJob_UpstreamResponses(t *testing.T) {
	tests := []struct {
		name          string
		workerStatus  int
		workerBody    string
		closeWorker   bool
		wantStatus    int
		wantCode      string
		wantError     string
		wantExactBody string
	}{
		{
			name:          "worker returns 201 created",
			workerStatus:  http.StatusCreated,
			workerBody:    `{"id":"job-123","status":"running"}`,
			wantStatus:    http.StatusCreated,
			wantExactBody: `{"id":"job-123","status":"running"}`,
		},
		{
			name:         "worker returns 422 invalid_body",
			workerStatus: http.StatusUnprocessableEntity,
			workerBody:   `{"code":"invalid_body","message":"missing field project"}`,
			wantStatus:   http.StatusUnprocessableEntity,
			wantCode:     "invalid_body",
		},
		{
			name:         "worker returns 404 not_found",
			workerStatus: http.StatusNotFound,
			workerBody:   `{"code":"not_found","message":"unknown project"}`,
			wantStatus:   http.StatusNotFound,
			wantCode:     "not_found",
		},
		{
			name:        "worker unreachable returns 502 worker_unreachable",
			closeWorker: true,
			wantStatus:  http.StatusBadGateway,
			wantError:   "worker_unreachable",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tt.workerStatus)
				_, _ = w.Write([]byte(tt.workerBody))
			}))
			if tt.closeWorker {
				srv.Close()
			} else {
				defer srv.Close()
			}

			scheme := runtime.NewScheme()
			_ = corev1.AddToScheme(scheme)
			_ = kubeadpv1alpha1.AddToScheme(scheme)

			agent := &kubeadpv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{Name: "dev", Namespace: "default"},
				Status:     kubeadpv1alpha1.AgentStatus{URL: srv.URL, Ready: true},
			}
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: controller.KubeadpSecretName("dev"), Namespace: "default"},
				Data:       map[string][]byte{controller.KubeadpAPITokenKey: []byte("tok")},
			}
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret).Build()
			h := NewAgentWorkerHandler(cl, "cluster.local")

			r := chi.NewRouter()
			r.Post("/api/v1/namespaces/{namespace}/agents/{name}/worker/jobs", h.StartWorkerJob)

			req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/default/agents/dev/worker/jobs", strings.NewReader(`{"prompt":"hi"}`))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			if w.Code != tt.wantStatus {
				t.Fatalf("status = %d, want %d (body: %s)", w.Code, tt.wantStatus, w.Body.String())
			}
			if tt.wantExactBody != "" {
				if strings.TrimSpace(w.Body.String()) != tt.wantExactBody {
					t.Fatalf("body = %q, want %q", w.Body.String(), tt.wantExactBody)
				}
				return
			}
			var resp types.ErrorResponse
			if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
				t.Fatalf("unmarshal error response: %v (body: %s)", err, w.Body.String())
			}
			if tt.wantCode != "" && resp.Code != tt.wantCode {
				t.Fatalf("error code = %q, want %q (body: %s)", resp.Code, tt.wantCode, w.Body.String())
			}
			if tt.wantError != "" && resp.Error != tt.wantError {
				t.Fatalf("error = %q, want %q (body: %s)", resp.Error, tt.wantError, w.Body.String())
			}
		})
	}
}
