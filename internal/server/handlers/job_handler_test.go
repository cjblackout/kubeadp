// Copyright Contributors to the kubeadp project

package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	fakekubeadp "github.com/cjblackout/kubeadp/internal/kubeadp/fake"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

func TestJobHandler_List(t *testing.T) {
	tests := []struct {
		name       string
		namespace  string
		query      string
		objects    []runtime.Object
		wantTotal  int
		wantStatus int
	}{
		{
			name:      "returns jobs with pagination",
			namespace: "default",
			objects: []runtime.Object{
				&kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{
						Name:              "job-1",
						Namespace:         "default",
						CreationTimestamp: metav1.Now(),
					},
					Spec: kubeadpv1alpha1.JobSpec{
						AgentRef: &kubeadpv1alpha1.AgentReference{Name: "my-agent"},
					},
				},
				&kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{
						Name:              "job-2",
						Namespace:         "default",
						CreationTimestamp: metav1.Now(),
					},
					Spec: kubeadpv1alpha1.JobSpec{
						AgentRef: &kubeadpv1alpha1.AgentReference{Name: "my-agent"},
					},
				},
			},
			wantTotal:  2,
			wantStatus: http.StatusOK,
		},
		{
			name:      "filter by name",
			namespace: "default",
			query:     "name=job-1",
			objects: []runtime.Object{
				&kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "default"},
					Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
				},
				&kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "job-2", Namespace: "default"},
					Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
				},
			},
			wantTotal:  1,
			wantStatus: http.StatusOK,
		},
		{
			name:      "filter by phase",
			namespace: "default",
			query:     "phase=Running",
			objects: []runtime.Object{
				&kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "job-running", Namespace: "default"},
					Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
					Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning},
				},
				&kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "job-completed", Namespace: "default"},
					Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
					Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseCompleted},
				},
			},
			wantTotal:  1,
			wantStatus: http.StatusOK,
		},
		{
			name:       "empty list",
			namespace:  "default",
			objects:    []runtime.Object{},
			wantTotal:  0,
			wantStatus: http.StatusOK,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := newTestScheme()
			k8sClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(tt.objects...).
				Build()
			handler := NewJobHandler(k8sClient)

			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/"+tt.namespace+"/jobs", nil)
			r.URL = &url.URL{Path: "/api/v1/namespaces/" + tt.namespace + "/jobs", RawQuery: tt.query}

			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("namespace", tt.namespace)
			r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

			handler.List(w, r)

			if w.Code != tt.wantStatus {
				t.Fatalf("expected status %d, got %d: %s", tt.wantStatus, w.Code, w.Body.String())
			}

			var resp types.JobListResponse
			if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
				t.Fatalf("failed to decode response: %v", err)
			}

			if resp.Total != tt.wantTotal {
				t.Errorf("expected total %d, got %d", tt.wantTotal, resp.Total)
			}
		})
	}
}

func TestJobHandler_Get(t *testing.T) {
	tests := []struct {
		name       string
		namespace  string
		jobName    string
		objects    []runtime.Object
		wantStatus int
	}{
		{
			name:      "returns job",
			namespace: "default",
			jobName:   "my-job",
			objects: []runtime.Object{
				&kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "my-job", Namespace: "default"},
					Spec: kubeadpv1alpha1.JobSpec{
						AgentRef:    &kubeadpv1alpha1.AgentReference{Name: "my-agent"},
						Description: ptr.To("do something"),
					},
				},
			},
			wantStatus: http.StatusOK,
		},
		{
			name:       "handles not found",
			namespace:  "default",
			jobName:    "missing",
			objects:    []runtime.Object{},
			wantStatus: http.StatusNotFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := newTestScheme()
			k8sClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(tt.objects...).
				Build()
			handler := NewJobHandler(k8sClient)

			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.URL = &url.URL{Path: "/"}

			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("namespace", tt.namespace)
			rctx.URLParams.Add("name", tt.jobName)
			r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

			handler.Get(w, r)

			if w.Code != tt.wantStatus {
				t.Fatalf("expected status %d, got %d: %s", tt.wantStatus, w.Code, w.Body.String())
			}

			if tt.wantStatus == http.StatusOK {
				var resp types.JobResponse
				if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
					t.Fatalf("failed to decode response: %v", err)
				}
				if resp.Name != tt.jobName {
					t.Errorf("expected name %q, got %q", tt.jobName, resp.Name)
				}
				if resp.Description != "do something" {
					t.Errorf("expected description %q, got %q", "do something", resp.Description)
				}
			}
		})
	}
}

func TestJobHandler_Create(t *testing.T) {
	tests := []struct {
		name       string
		body       interface{}
		wantStatus int
		wantErr    string
	}{
		{
			name: "creates job with agentRef",
			body: types.CreateJobRequest{
				Name:        "new-job",
				Description: "test job",
				AgentRef:    &types.AgentReference{Name: "my-agent"},
				JobStartOptions: types.JobStartOptions{
					Project: "web",
					Model:   "m",
				},
			},
			wantStatus: http.StatusCreated,
		},
		{
			name: "creates job with repository",
			body: types.CreateJobRequest{
				Name:        "new-job-repo",
				Description: "test job",
				AgentRef:    &types.AgentReference{Name: "my-agent"},
				JobStartOptions: types.JobStartOptions{
					Project:    "web",
					Model:      "m",
					Repository: "api",
				},
			},
			wantStatus: http.StatusCreated,
		},
		{
			name: "validates description required",
			body: types.CreateJobRequest{
				Name:     "no-desc",
				AgentRef: &types.AgentReference{Name: "my-agent"},
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "validates agentRef required",
			body: types.CreateJobRequest{
				Name:        "no-refs",
				Description: "no refs",
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "project is required",
			body: types.CreateJobRequest{
				Name:        "no-project",
				Description: "no project",
				AgentRef:    &types.AgentReference{Name: "my-agent"},
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "project not attached to the agent",
			body: types.CreateJobRequest{
				Name:        "bad-project",
				Description: "bad project",
				AgentRef:    &types.AgentReference{Name: "my-agent"},
				JobStartOptions: types.JobStartOptions{
					Project: "other",
					Model:   "m",
				},
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "repository not part of the project",
			body: types.CreateJobRequest{
				Name:        "bad-repo",
				Description: "bad repo",
				AgentRef:    &types.AgentReference{Name: "my-agent"},
				JobStartOptions: types.JobStartOptions{
					Project:    "web",
					Model:      "m",
					Repository: "warehouse",
				},
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "repository equals the project name but the project has repositories",
			body: types.CreateJobRequest{
				Name:        "self-repo",
				Description: "self repo",
				AgentRef:    &types.AgentReference{Name: "my-agent"},
				JobStartOptions: types.JobStartOptions{
					Project:    "web",
					Model:      "m",
					Repository: "web",
				},
			},
			// The project web has repositories; naming the project itself is not a
			// repository, so the create is refused (repository_unknown) instead of
			// being accepted and failing later.
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "repository names a project that does not exist",
			body: types.CreateJobRequest{
				Name:        "missing-project",
				Description: "missing project",
				AgentRef:    &types.AgentReference{Name: "my-agent"},
				JobStartOptions: types.JobStartOptions{
					Project:    "nope",
					Model:      "m",
					Repository: "api",
				},
			},
			wantStatus: http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := newTestScheme()
			agent := &kubeadpv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{Name: "my-agent", Namespace: "default"},
				Spec: kubeadpv1alpha1.AgentSpec{
					WorkspaceDir: "/workspace",
					Projects:     []kubeadpv1alpha1.ProjectReference{{Name: "web"}},
				},
			}
			project := &kubeadpv1alpha1.Project{
				ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
				Spec: kubeadpv1alpha1.ProjectSpec{
					Repos: []kubeadpv1alpha1.ProjectRepo{
						{Name: "api", Git: kubeadpv1alpha1.GitContext{Repository: "https://github.com/o/api.git"}},
					},
				},
			}
			k8sClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(agent, project).
				Build()
			handler := NewJobHandler(k8sClient)

			bodyBytes, _ := json.Marshal(tt.body)
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(bodyBytes))
			r.URL = &url.URL{Path: "/"}

			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("namespace", "default")
			r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

			handler.Create(w, r)

			if w.Code != tt.wantStatus {
				t.Fatalf("expected status %d, got %d: %s", tt.wantStatus, w.Code, w.Body.String())
			}

			if tt.wantStatus == http.StatusCreated {
				var resp types.JobResponse
				if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
					t.Fatalf("failed to decode response: %v", err)
				}
				if resp.Namespace != "default" {
					t.Errorf("expected namespace %q, got %q", "default", resp.Namespace)
				}
			}
		})
	}
}

func TestJobHandler_CreateStoresRunSettings(t *testing.T) {
	// Grants, skills, MCP servers and instructions are settable at create time
	// and must be stored on the Job spec.
	scheme := newTestScheme()
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "my-agent", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			WorkspaceDir: "/workspace",
			Projects:     []kubeadpv1alpha1.ProjectReference{{Name: "web"}},
		},
	}
	project := &kubeadpv1alpha1.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "web", Namespace: "default"},
		Spec:       kubeadpv1alpha1.ProjectSpec{},
	}
	k8sClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, project).
		Build()
	handler := NewJobHandler(k8sClient)

	body := types.CreateJobRequest{
		Name:        "run-settings",
		Description: "test job",
		AgentRef:    &types.AgentReference{Name: "my-agent"},
		JobStartOptions: types.JobStartOptions{
			Project: "web",
			Model:   "m",
		},
		Grants: &kubeadpv1alpha1.SessionGrants{
			ROPaths: []string{"/opt/tools"},
			Env:     []string{"FOO"},
		},
		Skills: []kubeadpv1alpha1.SkillSource{
			{Name: "sk", Git: &kubeadpv1alpha1.GitSkillSource{Repository: "https://example.com/skills.git"}},
		},
		MCPServers: []kubeadpv1alpha1.MCPServerSpec{
			{Name: "fs", Package: "server-filesystem"},
		},
		Instructions: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "cm"}, Key: "instructions.md"},
	}
	bodyBytes, _ := json.Marshal(body)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(bodyBytes))
	r.URL = &url.URL{Path: "/"}
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("namespace", "default")
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

	handler.Create(w, r)
	if w.Code != http.StatusCreated {
		t.Fatalf("expected status %d, got %d: %s", http.StatusCreated, w.Code, w.Body.String())
	}

	var job kubeadpv1alpha1.Job
	if err := k8sClient.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "run-settings"}, &job); err != nil {
		t.Fatalf("get created job: %v", err)
	}
	if job.Spec.Grants == nil || len(job.Spec.Grants.ROPaths) != 1 || len(job.Spec.Grants.Env) != 1 {
		t.Errorf("grants = %v, want roPaths and env stored", job.Spec.Grants)
	}
	if len(job.Spec.Skills) != 1 || job.Spec.Skills[0].Name != "sk" {
		t.Errorf("skills = %v, want the requested skill", job.Spec.Skills)
	}
	if len(job.Spec.MCPServers) != 1 || job.Spec.MCPServers[0].Package != "server-filesystem" {
		t.Errorf("mcpServers = %v, want the requested server", job.Spec.MCPServers)
	}
	if job.Spec.Instructions == nil || job.Spec.Instructions.Name != "cm" || job.Spec.Instructions.Key != "instructions.md" {
		t.Errorf("instructions = %v, want cm/instructions.md", job.Spec.Instructions)
	}
}

func TestJobHandler_CreateRepositoryRequired(t *testing.T) {
	// A Project with several repositories needs the Job to name one; without a
	// repository the create must be refused with repository_required that lists
	// the available repositories.
	scheme := newTestScheme()
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "multi-agent", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			WorkspaceDir: "/workspace",
			Projects:     []kubeadpv1alpha1.ProjectReference{{Name: "multi"}},
		},
	}
	project := &kubeadpv1alpha1.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "multi", Namespace: "default"},
		Spec: kubeadpv1alpha1.ProjectSpec{
			Repos: []kubeadpv1alpha1.ProjectRepo{
				{Name: "api", Git: kubeadpv1alpha1.GitContext{Repository: "https://github.com/o/api.git"}},
				{Name: "web", Git: kubeadpv1alpha1.GitContext{Repository: "https://github.com/o/web.git"}},
			},
		},
	}
	k8sClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, project).
		Build()
	handler := NewJobHandler(k8sClient)

	body := types.CreateJobRequest{
		Name:        "need-repo",
		Description: "need repo",
		AgentRef:    &types.AgentReference{Name: "multi-agent"},
		JobStartOptions: types.JobStartOptions{
			Project: "multi",
			Model:   "m",
		},
	}
	bodyBytes, _ := json.Marshal(body)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(bodyBytes))
	r.URL = &url.URL{Path: "/"}
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("namespace", "default")
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

	handler.Create(w, r)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected status 400, got %d: %s", w.Code, w.Body.String())
	}
	var resp types.ErrorResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if resp.Code != "repository_required" {
		t.Errorf("expected code %q, got %q (message: %s)", "repository_required", resp.Code, resp.Message)
	}
	for _, want := range []string{`"api"`, `"web"`} {
		if !strings.Contains(resp.Message, want) {
			t.Errorf("expected message to list repository %s, got: %s", want, resp.Message)
		}
	}
}

func TestJobHandler_Delete(t *testing.T) {
	tests := []struct {
		name       string
		jobName    string
		objects    []runtime.Object
		wantStatus int
	}{
		{
			name:    "deletes job",
			jobName: "my-job",
			objects: []runtime.Object{
				&kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "my-job", Namespace: "default"},
					Spec: kubeadpv1alpha1.JobSpec{
						AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
					},
				},
			},
			wantStatus: http.StatusNoContent,
		},
		{
			name:       "handles not found",
			jobName:    "missing",
			objects:    []runtime.Object{},
			wantStatus: http.StatusNotFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := newTestScheme()
			k8sClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(tt.objects...).
				Build()
			handler := NewJobHandler(k8sClient)

			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodDelete, "/", nil)
			r.URL = &url.URL{Path: "/"}

			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("namespace", "default")
			rctx.URLParams.Add("name", tt.jobName)
			r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

			handler.Delete(w, r)

			if w.Code != tt.wantStatus {
				t.Fatalf("expected status %d, got %d: %s", tt.wantStatus, w.Code, w.Body.String())
			}

			// Verify deletion
			if tt.wantStatus == http.StatusNoContent {
				var job kubeadpv1alpha1.Job
				err := k8sClient.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: tt.jobName}, &job)
				if err == nil {
					t.Error("expected job to be deleted")
				}
			}
		})
	}
}

func TestJobHandler_Stop(t *testing.T) {
	tests := []struct {
		name       string
		jobName    string
		objects    []runtime.Object
		wantStatus int
	}{
		{
			name:    "stops running job",
			jobName: "running-job",
			objects: []runtime.Object{
				&kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "running-job", Namespace: "default"},
					Spec: kubeadpv1alpha1.JobSpec{
						AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
					},
					Status: kubeadpv1alpha1.JobExecutionStatus{
						Phase: kubeadpv1alpha1.JobPhaseRunning,
					},
				},
			},
			wantStatus: http.StatusOK,
		},
		{
			name:    "stops a job that still waits",
			jobName: "queued-job",
			objects: []runtime.Object{
				&kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "queued-job", Namespace: "default"},
					Spec: kubeadpv1alpha1.JobSpec{
						AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
					},
					Status: kubeadpv1alpha1.JobExecutionStatus{
						Phase: kubeadpv1alpha1.JobPhaseQueued,
					},
				},
			},
			wantStatus: http.StatusOK,
		},
		{
			name:    "rejects a job that has ended",
			jobName: "completed-job",
			objects: []runtime.Object{
				&kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "completed-job", Namespace: "default"},
					Spec: kubeadpv1alpha1.JobSpec{
						AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
					},
					Status: kubeadpv1alpha1.JobExecutionStatus{
						Phase: kubeadpv1alpha1.JobPhaseCompleted,
					},
				},
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name:       "handles not found",
			jobName:    "missing",
			objects:    []runtime.Object{},
			wantStatus: http.StatusNotFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := newTestScheme()
			k8sClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(tt.objects...).
				WithStatusSubresource(&kubeadpv1alpha1.Job{}).
				Build()
			handler := NewJobHandler(k8sClient)

			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			r.URL = &url.URL{Path: "/"}

			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("namespace", "default")
			rctx.URLParams.Add("name", tt.jobName)
			r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

			handler.Stop(w, r)

			if w.Code != tt.wantStatus {
				t.Fatalf("expected status %d, got %d: %s", tt.wantStatus, w.Code, w.Body.String())
			}

			// Verify annotation was added
			if tt.wantStatus == http.StatusOK {
				var job kubeadpv1alpha1.Job
				if err := k8sClient.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: tt.jobName}, &job); err != nil {
					t.Fatalf("failed to get job: %v", err)
				}
				if job.Annotations["kubeadp.io/stop"] != "true" {
					t.Errorf("expected stop annotation to be set, got annotations: %v", job.Annotations)
				}
			}
		})
	}
}

// TestGetLogsPodlessJobServesWorkerLog verifies that GET /logs on a podless
// (agentRef) Job streams the Agent worker's job log instead of answering
// "Job has no pod".
func TestGetLogsPodlessJobServesWorkerLog(t *testing.T) {
	scheme := newTestScheme()

	fw := fakekubeadp.New("token-123")
	t.Cleanup(fw.Close)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-agent", Namespace: "default"},
		Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      controller.KubeadpSecretName("worker-agent"),
			Namespace: "default",
		},
		Data: map[string][]byte{controller.KubeadpAPITokenKey: []byte("token-123")},
	}
	// The podless Job has no Status.PodName but holds a worker job id.
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "podless-job", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "worker-agent"},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:  kubeadpv1alpha1.JobPhaseRunning,
			JobID:  "worker-job-1",
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "running"},
		},
	}
	fw.AddJob(&kubeadp.Job{JobID: "worker-job-1", Status: "running", Engine: "opencode"})
	fw.SetLog("worker-job-1", []byte("starting job...\n"))

	k8sClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithRuntimeObjects(agent, secret, job).
		Build()

	// The caller (impersonated client) sees the Job and Agent but not the worker token Secret.
	caller := fake.NewClientBuilder().
		WithScheme(scheme).
		WithRuntimeObjects(agent.DeepCopy(), job.DeepCopy()).
		Build()

	handler := NewJobHandler(k8sClient)
	r := chi.NewRouter()
	r.Get("/namespaces/{namespace}/jobs/{name}/logs", handler.GetLogs)

	req := httptest.NewRequest(http.MethodGet, "/namespaces/default/jobs/podless-job/logs?follow=false", nil)
	req = req.WithContext(context.WithValue(req.Context(), ClientContextKey{}, client.Client(caller)))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 from podless job /logs, got %d: %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("expected text/event-stream content type, got %q", ct)
	}
	body := w.Body.String()
	if !strings.Contains(body, `"type":"log"`) {
		t.Fatalf("expected a log event in the stream, got %q", body)
	}
	if !strings.Contains(body, "starting job...") {
		t.Fatalf("expected the worker log line in the stream, got %q", body)
	}
}

// TestGetLogsNegative verifies that /logs on a podless Job without a worker job id
// resolves to a resolvable error rather than pretending the Pod exists.
func TestGetLogsPodlessJobWithoutWorkerJob(t *testing.T) {
	scheme := newTestScheme()

	fw := fakekubeadp.New("token-123")
	t.Cleanup(fw.Close)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "worker-agent", Namespace: "default"},
		Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      controller.KubeadpSecretName("worker-agent"),
			Namespace: "default",
		},
		Data: map[string][]byte{controller.KubeadpAPITokenKey: []byte("token-123")},
	}
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "podless-job", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "worker-agent"},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhasePending},
	}

	k8sClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithRuntimeObjects(agent, secret, job).
		Build()

	handler := NewJobHandler(k8sClient)
	r := chi.NewRouter()
	r.Get("/namespaces/{namespace}/jobs/{name}/logs", handler.GetLogs)

	req := httptest.NewRequest(http.MethodGet, "/namespaces/default/jobs/podless-job/logs?follow=false", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	// The agent is fine, the job has only not run yet.
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "has not run on its agent") {
		t.Fatalf("expected 409 with the reason, got %d: %s", w.Code, w.Body.String())
	}
}

func TestJobToResponseTrackerAnnotations(t *testing.T) {
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "tracked-job",
			Namespace: "default",
			Annotations: map[string]string{
				kubeadpv1alpha1.AnnotationTrackerTask: "42",
				kubeadpv1alpha1.AnnotationTrackerURL:  "https://tasks.example.com/tasks/42",
			},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning},
	}

	resp := jobToResponse(job)
	if resp.TrackerTask != "42" {
		t.Fatalf("expected TrackerTask 42, got %q", resp.TrackerTask)
	}
	if resp.TrackerURL != "https://tasks.example.com/tasks/42" {
		t.Fatalf("expected TrackerURL https://tasks.example.com/tasks/42, got %q", resp.TrackerURL)
	}
}
