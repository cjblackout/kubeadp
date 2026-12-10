// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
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
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

func TestProjectHandler(t *testing.T) {
	workerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/projects/app/branches" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(kubeadp.ProjectBranchesResponse{
				Branches: []string{"main", "feature/ui"},
				Default:  "main",
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer workerSrv.Close()

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	proj := &kubeadpv1alpha1.Project{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "demo",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.ProjectSpec{
			DisplayName: "Demo Project",
			Description: "Example project",
			Repos: []kubeadpv1alpha1.ProjectRepo{
				{
					Name: "app",
					Git: kubeadpv1alpha1.GitContext{
						Repository: "https://example.com/org/app.git",
						Ref:        "main",
					},
				},
			},
		},
		Status: kubeadpv1alpha1.ProjectStatus{
			Agents: []string{"worker-1"},
			Conditions: []metav1.Condition{
				{
					Type:   "Valid",
					Status: metav1.ConditionTrue,
					Reason: "Valid",
				},
			},
		},
	}

	readyAgent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "worker-1",
			Namespace: "default",
		},
		Status: kubeadpv1alpha1.AgentStatus{
			Ready: true,
			URL:   workerSrv.URL,
		},
	}

	unreadyProj := &kubeadpv1alpha1.Project{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "offline",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.ProjectSpec{
			Repos: []kubeadpv1alpha1.ProjectRepo{
				{
					Name: "app",
					Git:  kubeadpv1alpha1.GitContext{Repository: "https://example.com/org/app.git"},
				},
			},
		},
	}

	k8sClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(proj, unreadyProj, readyAgent).
		Build()

	h := NewProjectHandler(k8sClient, "cluster.local")
	h.workerClientFn = func(_ context.Context, _, _ string) (*kubeadp.Client, error) {
		return kubeadp.New(workerSrv.URL, "token-xyz")
	}

	r := chi.NewRouter()
	r.Get("/api/v1/namespaces/{namespace}/projects", h.List)
	r.Get("/api/v1/namespaces/{namespace}/projects/{name}", h.Get)
	r.Get("/api/v1/namespaces/{namespace}/projects/{name}/repos/{repo}/branches", h.Branches)

	t.Run("list projects", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/default/projects", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var resp types.ProjectListResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if len(resp.Projects) != 2 {
			t.Fatalf("expected 2 projects, got %d", len(resp.Projects))
		}
	})

	t.Run("get project", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/default/projects/demo", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var resp types.ProjectResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if resp.Name != "demo" || resp.DisplayName != "Demo Project" || !resp.Valid {
			t.Fatalf("unexpected project response: %+v", resp)
		}
		if len(resp.Repos) != 1 || resp.Repos[0].Name != "app" || resp.Repos[0].DefaultBranch != "main" {
			t.Fatalf("unexpected repos: %+v", resp.Repos)
		}
	})

	t.Run("get missing project returns 404", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/default/projects/missing", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("expected 404, got %d", rec.Code)
		}
	})

	t.Run("branches returns worker branches", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/default/projects/demo/repos/app/branches", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		var resp types.ProjectBranchesResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if resp.Default != "main" || len(resp.Branches) != 2 {
			t.Fatalf("unexpected branches response: %+v", resp)
		}
	})

	t.Run("branches returns 409 when no ready agent", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/default/projects/offline/repos/app/branches", nil)
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		if rec.Code != http.StatusConflict {
			t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String())
		}
	})
}
