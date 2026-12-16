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

func TestAgentHandler_ListAll(t *testing.T) {
	tests := []struct {
		name       string
		objects    []runtime.Object
		wantTotal  int
		wantStatus int
	}{
		{
			name: "returns agents across namespaces",
			objects: []runtime.Object{
				&kubeadpv1alpha1.Agent{
					ObjectMeta: metav1.ObjectMeta{Name: "agent-1", Namespace: "default"},
					Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
				},
				&kubeadpv1alpha1.Agent{
					ObjectMeta: metav1.ObjectMeta{Name: "agent-2", Namespace: "production"},
					Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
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
			handler := NewAgentHandler(k8sClient)

			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/api/v1/agents", nil)
			r.URL = &url.URL{Path: "/api/v1/agents"}

			handler.ListAll(w, r)

			if w.Code != tt.wantStatus {
				t.Fatalf("expected status %d, got %d: %s", tt.wantStatus, w.Code, w.Body.String())
			}

			var resp types.AgentListResponse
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

func TestAgentHandler_Get(t *testing.T) {
	tests := []struct {
		name       string
		namespace  string
		agentName  string
		objects    []runtime.Object
		wantStatus int
	}{
		{
			name:      "returns agent",
			namespace: "default",
			agentName: "my-agent",
			objects: []runtime.Object{
				&kubeadpv1alpha1.Agent{
					ObjectMeta: metav1.ObjectMeta{Name: "my-agent", Namespace: "default"},
					Spec: kubeadpv1alpha1.AgentSpec{
						WorkspaceDir:       "/workspace",
						ServiceAccountName: "sa",
					},
				},
			},
			wantStatus: http.StatusOK,
		},
		{
			name:      "returns orchestrator status",
			namespace: "default",
			agentName: "orch-agent",
			objects: []runtime.Object{
				&kubeadpv1alpha1.Agent{
					ObjectMeta: metav1.ObjectMeta{Name: "orch-agent", Namespace: "default"},
					Spec: kubeadpv1alpha1.AgentSpec{
						WorkspaceDir: "/workspace",
						Role:         kubeadpv1alpha1.AgentRoleOrchestrator,
					},
					Status: kubeadpv1alpha1.AgentStatus{
						Orchestrator: &kubeadpv1alpha1.OrchestratorStatus{
							DeploymentReady: true,
							Services:        []string{"orch-agent"},
							PVCs:            []string{"orch-agent-server-sessions"},
						},
					},
				},
			},
			wantStatus: http.StatusOK,
		},
		{
			name:       "handles not found",
			namespace:  "default",
			agentName:  "missing",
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
			handler := NewAgentHandler(k8sClient)

			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.URL = &url.URL{Path: "/"}

			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("namespace", tt.namespace)
			rctx.URLParams.Add("name", tt.agentName)
			r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

			handler.Get(w, r)

			if w.Code != tt.wantStatus {
				t.Fatalf("expected status %d, got %d: %s", tt.wantStatus, w.Code, w.Body.String())
			}

			if tt.wantStatus == http.StatusOK {
				var resp types.AgentResponse
				if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
					t.Fatalf("failed to decode response: %v", err)
				}
				if resp.Name != tt.agentName {
					t.Errorf("expected name %q, got %q", tt.agentName, resp.Name)
				}
				if resp.Namespace != tt.namespace {
					t.Errorf("expected namespace %q, got %q", tt.namespace, resp.Namespace)
				}
				if resp.WorkspaceDir != "/workspace" {
					t.Errorf("expected workspaceDir %q, got %q", "/workspace", resp.WorkspaceDir)
				}
				if tt.agentName == "orch-agent" {
					if resp.OrchestratorStatus == nil {
						t.Fatal("expected orchestratorStatus in response")
					}
					if !resp.OrchestratorStatus.DeploymentReady {
						t.Errorf("expected deploymentReady true, got %v", resp.OrchestratorStatus.DeploymentReady)
					}
					if len(resp.OrchestratorStatus.Services) != 1 || resp.OrchestratorStatus.Services[0] != "orch-agent" {
						t.Errorf("expected services [orch-agent], got %v", resp.OrchestratorStatus.Services)
					}
				} else if resp.OrchestratorStatus != nil {
					t.Errorf("expected no orchestratorStatus for a non-orchestrator agent")
				}
			}
		})
	}
}

func TestAgentHandler_Create(t *testing.T) {
	tests := []struct {
		name       string
		body       interface{}
		wantStatus int
	}{
		{
			name: "creates agent",
			body: types.CreateAgentRequest{
				Name:               "new-agent",
				TeamRef:            &kubeadpv1alpha1.TeamReference{Name: "default"},
				WorkspaceDir:       "/workspace",
				ServiceAccountName: "sa",
			},
			wantStatus: http.StatusCreated,
		},
		{
			name: "creates agent with templateRef (no workspaceDir/sa required)",
			body: types.CreateAgentRequest{
				Name:        "tmpl-agent",
				TeamRef:     &kubeadpv1alpha1.TeamReference{Name: "default"},
				TemplateRef: &types.AgentReference{Name: "my-template"},
			},
			wantStatus: http.StatusCreated,
		},
		{
			name: "validates name required",
			body: types.CreateAgentRequest{
				WorkspaceDir:       "/workspace",
				ServiceAccountName: "sa",
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "validates workspaceDir required without template",
			body: types.CreateAgentRequest{
				Name:               "no-ws",
				ServiceAccountName: "sa",
			},
			wantStatus: http.StatusBadRequest,
		},
		{
			name: "validates serviceAccountName required without template",
			body: types.CreateAgentRequest{
				Name:         "no-sa",
				WorkspaceDir: "/workspace",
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
			handler := NewAgentHandler(k8sClient)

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
				var resp types.AgentResponse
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

func TestAgentHandler_Suspend(t *testing.T) {
	tests := []struct {
		name       string
		agentName  string
		objects    []runtime.Object
		wantStatus int
	}{
		{
			name:      "suspends agent",
			agentName: "my-agent",
			objects: []runtime.Object{
				&kubeadpv1alpha1.Agent{
					ObjectMeta: metav1.ObjectMeta{Name: "my-agent", Namespace: "default"},
					Spec: kubeadpv1alpha1.AgentSpec{
						WorkspaceDir: "/workspace",
						Suspend:      false,
					},
				},
			},
			wantStatus: http.StatusOK,
		},
		{
			name:       "handles not found",
			agentName:  "missing",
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
			handler := NewAgentHandler(k8sClient)

			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			r.URL = &url.URL{Path: "/"}

			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("namespace", "default")
			rctx.URLParams.Add("name", tt.agentName)
			r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

			handler.Suspend(w, r)

			if w.Code != tt.wantStatus {
				t.Fatalf("expected status %d, got %d: %s", tt.wantStatus, w.Code, w.Body.String())
			}

			if tt.wantStatus == http.StatusOK {
				// Verify the agent spec was updated
				var agent kubeadpv1alpha1.Agent
				if err := k8sClient.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: tt.agentName}, &agent); err != nil {
					t.Fatalf("failed to get agent: %v", err)
				}
				if !agent.Spec.Suspend {
					t.Error("expected agent.Spec.Suspend to be true")
				}

				// Verify response reflects suspended state
				var resp types.AgentResponse
				if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
					t.Fatalf("failed to decode response: %v", err)
				}
				if resp.ServerStatus == nil {
					t.Fatal("expected non-nil ServerStatus")
				}
				if !resp.ServerStatus.Suspended {
					t.Error("expected response ServerStatus.Suspended to be true")
				}
			}
		})
	}
}

func TestAgentHandler_Resume(t *testing.T) {
	tests := []struct {
		name       string
		agentName  string
		objects    []runtime.Object
		wantStatus int
	}{
		{
			name:      "resumes agent",
			agentName: "my-agent",
			objects: []runtime.Object{
				&kubeadpv1alpha1.Agent{
					ObjectMeta: metav1.ObjectMeta{Name: "my-agent", Namespace: "default"},
					Spec: kubeadpv1alpha1.AgentSpec{
						WorkspaceDir: "/workspace",
						Suspend:      true,
					},
					Status: kubeadpv1alpha1.AgentStatus{
						Suspended: true,
					},
				},
			},
			wantStatus: http.StatusOK,
		},
		{
			name:       "handles not found",
			agentName:  "missing",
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
				WithStatusSubresource(&kubeadpv1alpha1.Agent{}).
				Build()
			handler := NewAgentHandler(k8sClient)

			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/", nil)
			r.URL = &url.URL{Path: "/"}

			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("namespace", "default")
			rctx.URLParams.Add("name", tt.agentName)
			r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

			handler.Resume(w, r)

			if w.Code != tt.wantStatus {
				t.Fatalf("expected status %d, got %d: %s", tt.wantStatus, w.Code, w.Body.String())
			}

			if tt.wantStatus == http.StatusOK {
				// Verify the agent spec was updated
				var agent kubeadpv1alpha1.Agent
				if err := k8sClient.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: tt.agentName}, &agent); err != nil {
					t.Fatalf("failed to get agent: %v", err)
				}
				if agent.Spec.Suspend {
					t.Error("expected agent.Spec.Suspend to be false")
				}

				// Verify response reflects resumed state
				var resp types.AgentResponse
				if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
					t.Fatalf("failed to decode response: %v", err)
				}
				if resp.ServerStatus == nil {
					t.Fatal("expected non-nil ServerStatus")
				}
				if resp.ServerStatus.Suspended {
					t.Error("expected response ServerStatus.Suspended to be false")
				}
			}
		})
	}
}

func TestAgentHandler_Suspend_RejectsWithActiveJobs(t *testing.T) {
	scheme := newTestScheme()
	agentName := "busy-agent"

	k8sClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithRuntimeObjects(
			&kubeadpv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{Name: agentName, Namespace: "default"},
				Spec: kubeadpv1alpha1.AgentSpec{
					WorkspaceDir: "/workspace",
				},
			},
			&kubeadpv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "running-job",
					Namespace: "default",
					Labels:    map[string]string{"kubeadp.io/agent": agentName},
				},
				Spec: kubeadpv1alpha1.JobSpec{
					AgentRef: &kubeadpv1alpha1.AgentReference{Name: agentName},
				},
				Status: kubeadpv1alpha1.JobExecutionStatus{
					Phase: kubeadpv1alpha1.JobPhaseRunning,
				},
			},
		).
		WithStatusSubresource(&kubeadpv1alpha1.Job{}).
		Build()

	handler := NewAgentHandler(k8sClient)

	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/", nil)
	r.URL = &url.URL{Path: "/"}

	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("namespace", "default")
	rctx.URLParams.Add("name", agentName)
	r = r.WithContext(context.WithValue(r.Context(), chi.RouteCtxKey, rctx))

	handler.Suspend(w, r)

	if w.Code != http.StatusConflict {
		t.Fatalf("expected status %d, got %d: %s", http.StatusConflict, w.Code, w.Body.String())
	}
}

func TestAgentToResponse_EffectiveEngine(t *testing.T) {
	claude := kubeadpv1alpha1.AgentEngineClaudeCode

	t.Run("spec.engine sets engineSource=spec", func(t *testing.T) {
		a := &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "default"},
			Spec:       kubeadpv1alpha1.AgentSpec{Engine: &claude},
			Status:     kubeadpv1alpha1.AgentStatus{Engine: kubeadpv1alpha1.AgentEngineClaudeCode},
		}
		resp := agentToResponse(a)
		if resp.Engine == nil || *resp.Engine != kubeadpv1alpha1.AgentEngineClaudeCode {
			t.Fatalf("Engine = %v, want claude-code", resp.Engine)
		}
		if resp.EngineSource != "spec" {
			t.Fatalf("EngineSource = %q, want spec", resp.EngineSource)
		}
	})

	t.Run("status.engine without spec.engine sets engineSource=default", func(t *testing.T) {
		a := &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "a2", Namespace: "default"},
			Status:     kubeadpv1alpha1.AgentStatus{Engine: kubeadpv1alpha1.AgentEngineAntigravity},
		}
		resp := agentToResponse(a)
		if resp.Engine == nil || *resp.Engine != kubeadpv1alpha1.AgentEngineAntigravity {
			t.Fatalf("Engine = %v, want antigravity", resp.Engine)
		}
		if resp.EngineSource != "default" {
			t.Fatalf("EngineSource = %q, want default", resp.EngineSource)
		}
	})

	t.Run("neither spec nor status engine falls back to opencode default", func(t *testing.T) {
		a := &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "a3", Namespace: "default"},
		}
		resp := agentToResponse(a)
		if resp.Engine == nil || *resp.Engine != kubeadpv1alpha1.AgentEngineOpenCode {
			t.Fatalf("Engine = %v, want opencode", resp.Engine)
		}
		if resp.EngineSource != "default" {
			t.Fatalf("EngineSource = %q, want default", resp.EngineSource)
		}
	})
}
