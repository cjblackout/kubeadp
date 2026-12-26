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
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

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

func TestProjectHandlerCreateUpdateFullSpec(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	k8sClient := fake.NewClientBuilder().WithScheme(scheme).Build()
	h := NewProjectHandler(k8sClient, "cluster.local")

	r := chi.NewRouter()
	r.Post("/api/v1/namespaces/{namespace}/projects", h.Create)
	r.Get("/api/v1/namespaces/{namespace}/projects/{name}", h.Get)
	r.Put("/api/v1/namespaces/{namespace}/projects/{name}", h.Update)

	createBody := `{
		"name": "full-proj",
		"displayName": "Full Project",
		"description": "All fields",
		"repos": [{"name": "app", "description": "Main repo", "git": {"repository": "https://example.org/org/app.git", "ref": "main", "secretRef": {"name": "git-creds"}}}],
		"contexts": [{"name": "notes", "type": "Text", "text": "hello"}],
		"skills": [{"name": "core-skills", "git": {"repository": "https://example.org/org/skills.git", "ref": "main"}}],
		"plugins": [{"name": "example-plugin", "target": "server"}],
		"credentials": [{"name": "api-token", "secretRef": {"name": "api-secret", "key": "token"}, "env": "API_TOKEN"}],
		"externalSecrets": [{"name": "ext-creds", "storeRef": {"name": "vault", "kind": "ClusterSecretStore"}, "data": [{"secretKey": "token", "key": "secret/app", "property": "token"}]}],
		"mcpServers": [{"name": "fs", "package": "server-fs"}],
		"instructions": {"name": "rules", "key": "rules.md"},
		"grants": {"roPaths": ["/opt/tools"]},
		"hindsight": {"bank": "full-bank", "turnSync": true}
	}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/namespaces/default/projects", bytes.NewBufferString(createBody))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	var created types.ProjectResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatalf("unmarshal create: %v", err)
	}
	if created.Spec == nil || len(created.Spec.Repos) != 1 || len(created.Spec.Contexts) != 1 || len(created.Spec.Skills) != 1 || len(created.Spec.Plugins) != 1 || len(created.Spec.Credentials) != 1 || len(created.Spec.ExternalSecrets) != 1 || created.Spec.Hindsight == nil || created.Spec.Hindsight.Bank != "full-bank" {
		t.Fatalf("expected full spec in create response, got: %+v", created.Spec)
	}
	if s := created.Spec; len(s.MCPServers) != 1 || s.Instructions == nil || s.Grants == nil || len(s.Grants.ROPaths) != 1 {
		t.Fatalf("MCP servers, instructions or grants were dropped: %+v", s)
	}

	updateBody := `{
		"displayName": "Full Project Updated",
		"description": "Updated",
		"hindsight": {"bank": "updated-bank", "turnSync": false}
	}`
	req = httptest.NewRequest(http.MethodPut, "/api/v1/namespaces/default/projects/full-proj", bytes.NewBufferString(updateBody))
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("update status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var updated types.ProjectResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &updated); err != nil {
		t.Fatalf("unmarshal update: %v", err)
	}
	if updated.DisplayName != "Full Project Updated" || updated.Spec == nil || updated.Spec.Hindsight == nil || updated.Spec.Hindsight.Bank != "updated-bank" {
		t.Fatalf("unexpected updated response: %+v", updated)
	}
}

func TestProjectHandlerK8sErrorMapping(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	c := fake.NewClientBuilder().WithScheme(scheme).Build()

	h := NewProjectHandler(c, "cluster.local")
	r := chi.NewRouter()
	r.Get("/api/v1/namespaces/{namespace}/projects", h.List)
	r.Get("/api/v1/namespaces/{namespace}/projects/{name}", h.Get)
	r.Get("/api/v1/namespaces/{namespace}/projects/{name}/repos/{repo}/branches", h.Branches)

	forbidden := apierrors.NewForbidden(schema.GroupResource{Resource: "projects"}, "demo", errors.New("denied"))
	cases := []struct {
		name string
		path string
		fn   interceptor.Funcs
	}{
		{
			name: "list forbidden answers 403",
			path: "/api/v1/namespaces/default/projects",
			fn: interceptor.Funcs{
				List: func(context.Context, client.WithWatch, client.ObjectList, ...client.ListOption) error {
					return forbidden
				},
			},
		},
		{
			name: "get forbidden answers 403",
			path: "/api/v1/namespaces/default/projects/demo",
			fn: interceptor.Funcs{
				Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
					return forbidden
				},
			},
		},
		{
			name: "branches forbidden answers 403",
			path: "/api/v1/namespaces/default/projects/demo/repos/app/branches",
			fn: interceptor.Funcs{
				Get: func(context.Context, client.WithWatch, client.ObjectKey, client.Object, ...client.GetOption) error {
					return forbidden
				},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			denied := interceptor.NewClient(c, tc.fn)
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			req = req.WithContext(context.WithValue(req.Context(), ClientContextKey{}, denied))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body.String())
			}
		})
	}
}
