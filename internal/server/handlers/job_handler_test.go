// Copyright Contributors to the KubeOpenCode project

package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
	"github.com/kubeopencode/kubeopencode/internal/server/types"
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
				&kubeopenv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{
						Name:              "job-1",
						Namespace:         "default",
						CreationTimestamp: metav1.Now(),
					},
					Spec: kubeopenv1alpha1.JobSpec{
						AgentRef: &kubeopenv1alpha1.AgentReference{Name: "my-agent"},
					},
				},
				&kubeopenv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{
						Name:              "job-2",
						Namespace:         "default",
						CreationTimestamp: metav1.Now(),
					},
					Spec: kubeopenv1alpha1.JobSpec{
						AgentRef: &kubeopenv1alpha1.AgentReference{Name: "my-agent"},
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
				&kubeopenv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "default"},
					Spec:       kubeopenv1alpha1.JobSpec{AgentRef: &kubeopenv1alpha1.AgentReference{Name: "a"}},
				},
				&kubeopenv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "job-2", Namespace: "default"},
					Spec:       kubeopenv1alpha1.JobSpec{AgentRef: &kubeopenv1alpha1.AgentReference{Name: "a"}},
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
				&kubeopenv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "job-running", Namespace: "default"},
					Spec:       kubeopenv1alpha1.JobSpec{AgentRef: &kubeopenv1alpha1.AgentReference{Name: "a"}},
					Status:     kubeopenv1alpha1.JobExecutionStatus{Phase: kubeopenv1alpha1.JobPhaseRunning},
				},
				&kubeopenv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "job-completed", Namespace: "default"},
					Spec:       kubeopenv1alpha1.JobSpec{AgentRef: &kubeopenv1alpha1.AgentReference{Name: "a"}},
					Status:     kubeopenv1alpha1.JobExecutionStatus{Phase: kubeopenv1alpha1.JobPhaseCompleted},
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
			handler := NewJobHandler(k8sClient, nil, nil)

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
				&kubeopenv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "my-job", Namespace: "default"},
					Spec: kubeopenv1alpha1.JobSpec{
						AgentRef:    &kubeopenv1alpha1.AgentReference{Name: "my-agent"},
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
			handler := NewJobHandler(k8sClient, nil, nil)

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
			},
			wantStatus: http.StatusCreated,
		},
		{
			name: "creates job with templateRef",
			body: types.CreateJobRequest{
				Name:        "tmpl-job",
				Description: "template job",
				TemplateRef: &types.AgentTemplateReference{Name: "my-tmpl"},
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
			name: "validates mutual exclusivity",
			body: types.CreateJobRequest{
				Name:        "both-refs",
				Description: "has both",
				AgentRef:    &types.AgentReference{Name: "a"},
				TemplateRef: &types.AgentTemplateReference{Name: "t"},
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "validates at least one ref required",
			body: types.CreateJobRequest{
				Name:        "no-refs",
				Description: "no refs",
			},
			wantStatus: http.StatusBadRequest,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := newTestScheme()
			k8sClient := fake.NewClientBuilder().
				WithScheme(scheme).
				Build()
			handler := NewJobHandler(k8sClient, nil, nil)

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
				&kubeopenv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "my-job", Namespace: "default"},
					Spec: kubeopenv1alpha1.JobSpec{
						AgentRef: &kubeopenv1alpha1.AgentReference{Name: "a"},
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
			handler := NewJobHandler(k8sClient, nil, nil)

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
				var job kubeopenv1alpha1.Job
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
				&kubeopenv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "running-job", Namespace: "default"},
					Spec: kubeopenv1alpha1.JobSpec{
						AgentRef: &kubeopenv1alpha1.AgentReference{Name: "a"},
					},
					Status: kubeopenv1alpha1.JobExecutionStatus{
						Phase: kubeopenv1alpha1.JobPhaseRunning,
					},
				},
			},
			wantStatus: http.StatusOK,
		},
		{
			name:    "rejects non-running job",
			jobName: "completed-job",
			objects: []runtime.Object{
				&kubeopenv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "completed-job", Namespace: "default"},
					Spec: kubeopenv1alpha1.JobSpec{
						AgentRef: &kubeopenv1alpha1.AgentReference{Name: "a"},
					},
					Status: kubeopenv1alpha1.JobExecutionStatus{
						Phase: kubeopenv1alpha1.JobPhaseCompleted,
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
				WithStatusSubresource(&kubeopenv1alpha1.Job{}).
				Build()
			handler := NewJobHandler(k8sClient, nil, nil)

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
				var job kubeopenv1alpha1.Job
				if err := k8sClient.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: tt.jobName}, &job); err != nil {
					t.Fatalf("failed to get job: %v", err)
				}
				if job.Annotations["kubeopencode.io/stop"] != "true" {
					t.Errorf("expected stop annotation to be set, got annotations: %v", job.Annotations)
				}
			}
		})
	}
}
