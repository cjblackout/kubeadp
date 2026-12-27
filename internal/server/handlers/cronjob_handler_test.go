// Copyright Contributors to the kubeadp project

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
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

func TestCronJobHandler_ListAll(t *testing.T) {
	tests := []struct {
		name       string
		objects    []runtime.Object
		wantTotal  int
		wantStatus int
	}{
		{
			name: "returns cronjobs across namespaces",
			objects: []runtime.Object{
				&kubeadpv1alpha1.CronJob{
					ObjectMeta: metav1.ObjectMeta{Name: "ct-1", Namespace: "default"},
					Spec: kubeadpv1alpha1.CronJobSpec{
						Schedule: "*/5 * * * *",
						JobTemplate: kubeadpv1alpha1.JobTemplateSpec{
							Spec: kubeadpv1alpha1.JobSpec{
								AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
							},
						},
					},
				},
				&kubeadpv1alpha1.CronJob{
					ObjectMeta: metav1.ObjectMeta{Name: "ct-2", Namespace: "production"},
					Spec: kubeadpv1alpha1.CronJobSpec{
						Schedule: "0 * * * *",
						JobTemplate: kubeadpv1alpha1.JobTemplateSpec{
							Spec: kubeadpv1alpha1.JobSpec{
								AgentRef: &kubeadpv1alpha1.AgentReference{Name: "b"},
							},
						},
					},
				},
			},
			wantTotal:  2,
			wantStatus: http.StatusOK,
		},
		{
			name:       "returns empty list",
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
			handler := NewCronJobHandler(k8sClient)

			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/api/v1/cronjobs", nil)
			r.URL = &url.URL{Path: "/api/v1/cronjobs"}

			handler.ListAll(w, r)

			if w.Code != tt.wantStatus {
				t.Fatalf("expected status %d, got %d: %s", tt.wantStatus, w.Code, w.Body.String())
			}

			var resp types.CronJobListResponse
			if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
				t.Fatalf("failed to decode response: %v", err)
			}

			if resp.Total != tt.wantTotal {
				t.Errorf("expected total %d, got %d", tt.wantTotal, resp.Total)
			}

			if resp.Pagination == nil {
				t.Fatal("expected non-nil pagination")
			}
		})
	}
}

func TestCronJobHandler_Get(t *testing.T) {
	tests := []struct {
		name       string
		namespace  string
		ctName     string
		objects    []runtime.Object
		wantStatus int
	}{
		{
			name:      "returns cronjob",
			namespace: "default",
			ctName:    "my-ct",
			objects: []runtime.Object{
				&kubeadpv1alpha1.CronJob{
					ObjectMeta: metav1.ObjectMeta{Name: "my-ct", Namespace: "default"},
					Spec: kubeadpv1alpha1.CronJobSpec{
						Schedule: "*/10 * * * *",
						JobTemplate: kubeadpv1alpha1.JobTemplateSpec{
							Spec: kubeadpv1alpha1.JobSpec{
								AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
							},
						},
					},
				},
			},
			wantStatus: http.StatusOK,
		},
		{
			name:       "handles not found",
			namespace:  "default",
			ctName:     "missing",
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
			handler := NewCronJobHandler(k8sClient)

			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.URL = &url.URL{Path: "/"}

			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("namespace", tt.namespace)
			rctx.URLParams.Add("name", tt.ctName)
			r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

			handler.Get(w, r)

			if w.Code != tt.wantStatus {
				t.Fatalf("expected status %d, got %d: %s", tt.wantStatus, w.Code, w.Body.String())
			}

			if tt.wantStatus == http.StatusOK {
				var resp types.CronJobResponse
				if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
					t.Fatalf("failed to decode response: %v", err)
				}
				if resp.Name != tt.ctName {
					t.Errorf("expected name %q, got %q", tt.ctName, resp.Name)
				}
				if resp.Schedule != "*/10 * * * *" {
					t.Errorf("expected schedule %q, got %q", "*/10 * * * *", resp.Schedule)
				}
			}
		})
	}
}

func TestCronJobHandler_Create(t *testing.T) {
	tests := []struct {
		name       string
		body       types.CreateCronJobRequest
		wantStatus int
		wantName   string
	}{
		{
			name: "creates cronjob with agentRef",
			body: types.CreateCronJobRequest{
				Name:        "new-ct",
				Schedule:    "*/5 * * * *",
				Description: "run every 5 minutes",
				AgentRef:    &types.AgentReference{Name: "my-agent"},
				JobStartOptions: types.JobStartOptions{
					Project: "web",
					Model:   "m",
				},
			},
			wantStatus: http.StatusCreated,
		},
		{
			name: "creates cronjob with repository",
			body: types.CreateCronJobRequest{
				Name:        "new-ct-repo",
				Schedule:    "*/5 * * * *",
				Description: "run with a repository",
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
			name: "names the cronjob after its display name and agent",
			body: types.CreateCronJobRequest{
				DisplayName: "Nightly Review",
				Schedule:    "*/5 * * * *",
				Description: "run",
				AgentRef:    &types.AgentReference{Name: "my-agent"},
				JobStartOptions: types.JobStartOptions{
					Project: "web",
					Model:   "m",
				},
			},
			wantStatus: http.StatusCreated,
			wantName:   "nightly-review-my-agent",
		},
		{
			name: "validates schedule required",
			body: types.CreateCronJobRequest{
				Name:     "no-schedule",
				AgentRef: &types.AgentReference{Name: "a"},
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "validates agentRef required",
			body: types.CreateCronJobRequest{
				Name:     "no-ref",
				Schedule: "*/5 * * * *",
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "validates invalid cron expression",
			body: types.CreateCronJobRequest{
				Name:     "bad-cron",
				Schedule: "not a cron",
				AgentRef: &types.AgentReference{Name: "a"},
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "project is required",
			body: types.CreateCronJobRequest{
				Name:        "no-project",
				Schedule:    "*/5 * * * *",
				Description: "no project",
				AgentRef:    &types.AgentReference{Name: "my-agent"},
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "project not attached to the agent",
			body: types.CreateCronJobRequest{
				Name:            "bad-project",
				Schedule:        "*/5 * * * *",
				Description:     "bad project",
				AgentRef:        &types.AgentReference{Name: "my-agent"},
				JobStartOptions: types.JobStartOptions{Project: "other", Model: "m"},
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "rejects zero timeout",
			body: types.CreateCronJobRequest{
				Name:            "zero-timeout",
				Schedule:        "*/5 * * * *",
				AgentRef:        &types.AgentReference{Name: "my-agent"},
				JobStartOptions: types.JobStartOptions{Project: "web", Model: "m"},
				Timeout:         "0s",
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "rejects negative timeout",
			body: types.CreateCronJobRequest{
				Name:            "negative-timeout",
				Schedule:        "*/5 * * * *",
				AgentRef:        &types.AgentReference{Name: "my-agent"},
				JobStartOptions: types.JobStartOptions{Project: "web", Model: "m"},
				Timeout:         "-5m",
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "accepts positive timeout",
			body: types.CreateCronJobRequest{
				Name:            "positive-timeout",
				DisplayName:     "Nightly review",
				Schedule:        "*/5 * * * *",
				AgentRef:        &types.AgentReference{Name: "my-agent"},
				JobStartOptions: types.JobStartOptions{Project: "web", Model: "m"},
				Timeout:         "30m",
			},
			wantStatus: http.StatusCreated,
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
			handler := NewCronJobHandler(k8sClient)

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
				var resp types.CronJobResponse
				if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
					t.Fatalf("failed to decode response: %v", err)
				}
				if resp.Namespace != "default" {
					t.Errorf("expected namespace %q, got %q", "default", resp.Namespace)
				}
				if resp.Schedule != "*/5 * * * *" {
					t.Errorf("expected schedule %q, got %q", "*/5 * * * *", resp.Schedule)
				}
				var created kubeadpv1alpha1.CronJob
				wantName := tt.wantName
				if wantName == "" {
					wantName = tt.body.Name
				}
				key := client.ObjectKey{Namespace: "default", Name: wantName}
				if err := k8sClient.Get(context.Background(), key, &created); err != nil {
					t.Fatalf("failed to read the created cron job: %v", err)
				}
				if got := created.Spec.JobTemplate.Spec.DisplayName; got != tt.body.DisplayName {
					t.Errorf("expected display name %q in the job template, got %q", tt.body.DisplayName, got)
				}
			}
		})
	}
}

func TestCronJobHandler_Suspend(t *testing.T) {
	tests := []struct {
		name       string
		ctName     string
		objects    []runtime.Object
		wantStatus int
	}{
		{
			name:   "suspends cronjob",
			ctName: "my-ct",
			objects: []runtime.Object{
				&kubeadpv1alpha1.CronJob{
					ObjectMeta: metav1.ObjectMeta{Name: "my-ct", Namespace: "default"},
					Spec: kubeadpv1alpha1.CronJobSpec{
						Schedule: "*/5 * * * *",
						JobTemplate: kubeadpv1alpha1.JobTemplateSpec{
							Spec: kubeadpv1alpha1.JobSpec{
								AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
							},
						},
					},
				},
			},
			wantStatus: http.StatusOK,
		},
		{
			name:       "handles not found",
			ctName:     "missing",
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
			handler := NewCronJobHandler(k8sClient)

			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			r.URL = &url.URL{Path: "/"}

			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("namespace", "default")
			rctx.URLParams.Add("name", tt.ctName)
			r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

			handler.Suspend(w, r)

			if w.Code != tt.wantStatus {
				t.Fatalf("expected status %d, got %d: %s", tt.wantStatus, w.Code, w.Body.String())
			}

			if tt.wantStatus == http.StatusOK {
				// Verify the cronjob spec was updated
				var ct kubeadpv1alpha1.CronJob
				if err := k8sClient.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: tt.ctName}, &ct); err != nil {
					t.Fatalf("failed to get cronjob: %v", err)
				}
				if ct.Spec.Suspend == nil || !*ct.Spec.Suspend {
					t.Error("expected cronjob.Spec.Suspend to be true")
				}

				var resp types.CronJobResponse
				if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
					t.Fatalf("failed to decode response: %v", err)
				}
				if !resp.Suspend {
					t.Error("expected response Suspend to be true")
				}
			}
		})
	}
}

func TestCronJobHandler_Resume(t *testing.T) {
	suspended := true
	scheme := newTestScheme()
	k8sClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithRuntimeObjects(
			&kubeadpv1alpha1.CronJob{
				ObjectMeta: metav1.ObjectMeta{Name: "my-ct", Namespace: "default"},
				Spec: kubeadpv1alpha1.CronJobSpec{
					Schedule: "*/5 * * * *",
					Suspend:  &suspended,
					JobTemplate: kubeadpv1alpha1.JobTemplateSpec{
						Spec: kubeadpv1alpha1.JobSpec{
							AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
						},
					},
				},
			},
		).
		Build()
	handler := NewCronJobHandler(k8sClient)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.URL = &url.URL{Path: "/"}

	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("namespace", "default")
	rctx.URLParams.Add("name", "my-ct")
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

	handler.Resume(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d: %s", http.StatusOK, w.Code, w.Body.String())
	}

	// Verify the cronjob spec was updated
	var ct kubeadpv1alpha1.CronJob
	if err := k8sClient.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "my-ct"}, &ct); err != nil {
		t.Fatalf("failed to get cronjob: %v", err)
	}
	if ct.Spec.Suspend == nil || *ct.Spec.Suspend {
		t.Error("expected cronjob.Spec.Suspend to be false")
	}

	var resp types.CronJobResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode response: %v", err)
	}
	if resp.Suspend {
		t.Error("expected response Suspend to be false")
	}
}

func TestCronJobHandler_Trigger(t *testing.T) {
	suspended := true
	one := int32(1)
	tests := []struct {
		name       string
		ctName     string
		objects    []runtime.Object
		wantStatus int
	}{
		{
			name:   "triggers cronjob",
			ctName: "my-ct",
			objects: []runtime.Object{
				&kubeadpv1alpha1.CronJob{
					ObjectMeta: metav1.ObjectMeta{Name: "my-ct", Namespace: "default"},
					Spec: kubeadpv1alpha1.CronJobSpec{
						Schedule: "*/5 * * * *",
						JobTemplate: kubeadpv1alpha1.JobTemplateSpec{
							Spec: kubeadpv1alpha1.JobSpec{
								AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
							},
						},
					},
				},
			},
			wantStatus: http.StatusOK,
		},
		{
			name:       "handles not found",
			ctName:     "missing",
			objects:    []runtime.Object{},
			wantStatus: http.StatusNotFound,
		},
		{
			name:   "suspended cronjob is 409",
			ctName: "my-ct",
			objects: []runtime.Object{
				&kubeadpv1alpha1.CronJob{
					ObjectMeta: metav1.ObjectMeta{Name: "my-ct", Namespace: "default"},
					Spec: kubeadpv1alpha1.CronJobSpec{
						Schedule: "*/5 * * * *",
						Suspend:  &suspended,
						JobTemplate: kubeadpv1alpha1.JobTemplateSpec{
							Spec: kubeadpv1alpha1.JobSpec{
								AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
							},
						},
					},
				},
			},
			wantStatus: http.StatusConflict,
		},
		{
			name:   "forbid with active child job is 409",
			ctName: "my-ct",
			objects: []runtime.Object{
				&kubeadpv1alpha1.CronJob{
					ObjectMeta: metav1.ObjectMeta{Name: "my-ct", Namespace: "default"},
					Spec: kubeadpv1alpha1.CronJobSpec{
						Schedule:          "*/5 * * * *",
						ConcurrencyPolicy: kubeadpv1alpha1.ForbidConcurrent,
						JobTemplate: kubeadpv1alpha1.JobTemplateSpec{
							Spec: kubeadpv1alpha1.JobSpec{
								AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
							},
						},
					},
				},
				&kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "my-ct-1",
						Namespace: "default",
						Labels:    map[string]string{kubeadpv1alpha1.CronJobLabelKey: "my-ct"},
					},
					Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning},
				},
			},
			wantStatus: http.StatusConflict,
		},
		{
			name:   "at retained limit is 409",
			ctName: "my-ct",
			objects: []runtime.Object{
				&kubeadpv1alpha1.CronJob{
					ObjectMeta: metav1.ObjectMeta{Name: "my-ct", Namespace: "default"},
					Spec: kubeadpv1alpha1.CronJobSpec{
						Schedule:        "*/5 * * * *",
						MaxRetainedJobs: &one,
						JobTemplate: kubeadpv1alpha1.JobTemplateSpec{
							Spec: kubeadpv1alpha1.JobSpec{
								AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
							},
						},
					},
				},
				&kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "my-ct-1",
						Namespace: "default",
						Labels:    map[string]string{kubeadpv1alpha1.CronJobLabelKey: "my-ct"},
					},
					Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseCompleted},
				},
			},
			wantStatus: http.StatusConflict,
		},
		{
			name:   "allow with active child job is 200",
			ctName: "my-ct",
			objects: []runtime.Object{
				&kubeadpv1alpha1.CronJob{
					ObjectMeta: metav1.ObjectMeta{Name: "my-ct", Namespace: "default"},
					Spec: kubeadpv1alpha1.CronJobSpec{
						Schedule:          "*/5 * * * *",
						ConcurrencyPolicy: kubeadpv1alpha1.AllowConcurrent,
						JobTemplate: kubeadpv1alpha1.JobTemplateSpec{
							Spec: kubeadpv1alpha1.JobSpec{
								AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
							},
						},
					},
				},
				&kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{
						Name:      "my-ct-1",
						Namespace: "default",
						Labels:    map[string]string{kubeadpv1alpha1.CronJobLabelKey: "my-ct"},
					},
					Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning},
				},
			},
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
			handler := NewCronJobHandler(k8sClient)

			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			r.URL = &url.URL{Path: "/"}

			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("namespace", "default")
			rctx.URLParams.Add("name", tt.ctName)
			r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

			handler.Trigger(w, r)

			if w.Code != tt.wantStatus {
				t.Fatalf("expected status %d, got %d: %s", tt.wantStatus, w.Code, w.Body.String())
			}

			if tt.wantStatus == http.StatusNotFound {
				return
			}

			// The trigger annotation is set in all cases: the controller
			// consumes it and records the outcome as a status condition.
			var ct kubeadpv1alpha1.CronJob
			if err := k8sClient.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: tt.ctName}, &ct); err != nil {
				t.Fatalf("failed to get cronjob: %v", err)
			}
			if ct.Annotations[kubeadpv1alpha1.CronJobTriggerAnnotation] != "true" {
				t.Errorf("expected trigger annotation to be set, got annotations: %v", ct.Annotations)
			}

			if tt.wantStatus == http.StatusConflict {
				var resp types.ErrorResponse
				if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
					t.Fatalf("failed to decode error response: %v", err)
				}
				if resp.Message == "" {
					t.Errorf("expected a non-empty skip message, got %q", resp.Error)
				}
			}
		})
	}
}

type concurrentUpdateClient struct {
	client.Client
	bumped bool
}

func (c *concurrentUpdateClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	if err := c.Client.Get(ctx, key, obj, opts...); err != nil {
		return err
	}
	// Simulate a concurrent controller write after Trigger reads the CronJob.
	if !c.bumped {
		if cj, ok := obj.(*kubeadpv1alpha1.CronJob); ok {
			c.bumped = true
			latest := cj.DeepCopy()
			latest.Status.Active = 1
			_ = c.Client.Status().Update(ctx, latest)
		}
	}
	return nil
}

func TestCronJobHandlerTriggerConcurrentUpdate(t *testing.T) {
	cj := &kubeadpv1alpha1.CronJob{
		ObjectMeta: metav1.ObjectMeta{Name: "my-ct", Namespace: "default"},
		Spec: kubeadpv1alpha1.CronJobSpec{
			Schedule:          "*/5 * * * *",
			ConcurrencyPolicy: kubeadpv1alpha1.AllowConcurrent,
			JobTemplate: kubeadpv1alpha1.JobTemplateSpec{
				Spec: kubeadpv1alpha1.JobSpec{
					AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
				},
			},
		},
	}
	baseClient := fake.NewClientBuilder().
		WithScheme(newTestScheme()).
		WithObjects(cj).
		WithStatusSubresource(cj).
		Build()
	wrapped := &concurrentUpdateClient{Client: baseClient}

	handler := NewCronJobHandler(wrapped)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("namespace", "default")
	rctx.URLParams.Add("name", "my-ct")
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

	handler.Trigger(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on concurrent update, got %d: %s", w.Code, w.Body.String())
	}
	var got kubeadpv1alpha1.CronJob
	if err := baseClient.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "my-ct"}, &got); err != nil {
		t.Fatalf("failed to get cronjob: %v", err)
	}
	if got.Annotations[kubeadpv1alpha1.CronJobTriggerAnnotation] != "true" {
		t.Errorf("expected trigger annotation to be set, got %v", got.Annotations)
	}
}

// TestCronJobHandler_Patch validates the project and repository of a patched
// job template against the referenced Agent, exactly like a create would.
func TestCronJobHandler_Patch(t *testing.T) {
	scheme := newTestScheme()
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Projects: []kubeadpv1alpha1.ProjectReference{{Name: "web"}},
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
	cj := &kubeadpv1alpha1.CronJob{
		ObjectMeta: metav1.ObjectMeta{Name: "my-ct", Namespace: "default"},
		Spec: kubeadpv1alpha1.CronJobSpec{
			Schedule: "*/5 * * * *",
			JobTemplate: kubeadpv1alpha1.JobTemplateSpec{
				Spec: kubeadpv1alpha1.JobSpec{
					AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
					Project:  "web",
				},
			},
		},
	}
	k8sClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, project, cj).
		Build()
	handler := NewCronJobHandler(k8sClient)

	// A change to a project the Agent is not attached to is refused with the
	// same error a create returns (project_not_attached, 400).
	bodyBytes, _ := json.Marshal(map[string]any{
		"spec": map[string]any{
			"jobTemplate": map[string]any{
				"spec": map[string]any{"project": "other", "repository": "api"},
			},
		},
	})
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPatch, "/", bytes.NewReader(bodyBytes))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("namespace", "default")
	rctx.URLParams.Add("name", "my-ct")
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))
	r.Header.Set("Content-Type", "application/json")

	handler.Patch(w, r)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for un-attached project, got %d: %s", w.Code, w.Body.String())
	}
	var resp types.ErrorResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("failed to decode error response: %v", err)
	}
	if resp.Code != "project_not_attached" {
		t.Errorf("expected code project_not_attached, got %q", resp.Code)
	}

	// A valid change (schedule only) is accepted.
	bodyBytes2, _ := json.Marshal(map[string]any{"spec": map[string]any{"schedule": "0 0 * * *"}})
	w2 := httptest.NewRecorder()
	r2 := httptest.NewRequest(http.MethodPatch, "/", bytes.NewReader(bodyBytes2))
	rctx2 := chi.NewRouteContext()
	rctx2.URLParams.Add("namespace", "default")
	rctx2.URLParams.Add("name", "my-ct")
	r2 = r2.WithContext(context.WithValue(r2.Context(), chi.RouteCtxKey, rctx2))
	r2.Header.Set("Content-Type", "application/json")

	handler.Patch(w2, r2)

	if w2.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid patch, got %d: %s", w2.Code, w2.Body.String())
	}
}
