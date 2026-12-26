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
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestResolveJobSessionURL(t *testing.T) {
	const clusterDomain = "cluster.local"

	tests := []struct {
		name          string
		namespace     string
		jobName       string
		objects       []runtime.Object
		wantErr       string
		wantSessionID string
	}{
		{
			name:      "job not found",
			namespace: "default",
			jobName:   "missing",
			objects:   []runtime.Object{},
			wantErr:   "job not found",
		},
		{
			name:      "job has no session info",
			namespace: "default",
			jobName:   "my-job",
			objects: []runtime.Object{
				&kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "my-job", Namespace: "default"},
					Spec: kubeadpv1alpha1.JobSpec{
						AgentRef: &kubeadpv1alpha1.AgentReference{Name: "my-agent"},
					},
					Status: kubeadpv1alpha1.JobExecutionStatus{
						Phase: kubeadpv1alpha1.JobPhaseRunning,
						// No Session field
					},
				},
			},
			wantErr: "has no worker job yet",
		},
		{
			name:      "job has no agent reference",
			namespace: "default",
			jobName:   "my-job",
			objects: []runtime.Object{
				&kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "my-job", Namespace: "default"},
					Spec:       kubeadpv1alpha1.JobSpec{},
					Status: kubeadpv1alpha1.JobExecutionStatus{
						Phase: kubeadpv1alpha1.JobPhaseCompleted,
						Session: &kubeadpv1alpha1.SessionInfo{
							ID: "session-123",
						},
						// No AgentRef in status
					},
				},
			},
			wantErr: "has no agent reference",
		},
		{
			name:      "agent not found",
			namespace: "default",
			jobName:   "my-job",
			objects: []runtime.Object{
				&kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "my-job", Namespace: "default"},
					Spec: kubeadpv1alpha1.JobSpec{
						AgentRef: &kubeadpv1alpha1.AgentReference{Name: "my-agent"},
					},
					Status: kubeadpv1alpha1.JobExecutionStatus{
						Phase: kubeadpv1alpha1.JobPhaseCompleted,
						Session: &kubeadpv1alpha1.SessionInfo{
							ID: "session-123",
						},
						AgentRef: &kubeadpv1alpha1.AgentReference{Name: "my-agent"},
					},
				},
			},
			wantErr: "agent not found",
		},
		{
			name:      "agent has no URL",
			namespace: "default",
			jobName:   "my-job",
			objects: []runtime.Object{
				&kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "my-job", Namespace: "default"},
					Spec: kubeadpv1alpha1.JobSpec{
						AgentRef: &kubeadpv1alpha1.AgentReference{Name: "my-agent"},
					},
					Status: kubeadpv1alpha1.JobExecutionStatus{
						Phase: kubeadpv1alpha1.JobPhaseCompleted,
						Session: &kubeadpv1alpha1.SessionInfo{
							ID: "session-123",
						},
						AgentRef: &kubeadpv1alpha1.AgentReference{Name: "my-agent"},
					},
				},
				&kubeadpv1alpha1.Agent{
					ObjectMeta: metav1.ObjectMeta{Name: "my-agent", Namespace: "default"},
					Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
					Status: kubeadpv1alpha1.AgentStatus{
						Ready: true,
						URL:   "", // No URL
					},
				},
			},
			wantErr: "has no server URL",
		},
		{
			name:      "bound by status.jobId with the agent from the spec (no status.session, no status.agentRef)",
			namespace: "default",
			jobName:   "my-job",
			objects: []runtime.Object{
				&kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "my-job", Namespace: "default"},
					Spec: kubeadpv1alpha1.JobSpec{
						AgentRef: &kubeadpv1alpha1.AgentReference{Name: "my-agent"},
					},
					Status: kubeadpv1alpha1.JobExecutionStatus{
						Phase: kubeadpv1alpha1.JobPhaseCompleted,
						JobID: "abcd1234",
					},
				},
				&kubeadpv1alpha1.Agent{
					ObjectMeta: metav1.ObjectMeta{Name: "my-agent", Namespace: "default"},
					Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
					Status: kubeadpv1alpha1.AgentStatus{
						Ready: true,
						URL:   "http://my-agent-server.default.svc.cluster.local:4096",
					},
				},
			},
			wantSessionID: "abcd1234",
		},
		{
			name:      "successful resolution",
			namespace: "default",
			jobName:   "my-job",
			objects: []runtime.Object{
				&kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "my-job", Namespace: "default"},
					Spec: kubeadpv1alpha1.JobSpec{
						AgentRef: &kubeadpv1alpha1.AgentReference{Name: "my-agent"},
					},
					Status: kubeadpv1alpha1.JobExecutionStatus{
						Phase: kubeadpv1alpha1.JobPhaseCompleted,
						Session: &kubeadpv1alpha1.SessionInfo{
							ID: "session-456",
						},
						AgentRef: &kubeadpv1alpha1.AgentReference{Name: "my-agent"},
					},
				},
				&kubeadpv1alpha1.Agent{
					ObjectMeta: metav1.ObjectMeta{Name: "my-agent", Namespace: "default"},
					Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
					Status: kubeadpv1alpha1.AgentStatus{
						Ready: true,
						URL:   "http://my-agent-server.default.svc.cluster.local:4096",
					},
				},
			},
			wantSessionID: "session-456",
		},
		{
			name:      "works with suspended agent (read-only access)",
			namespace: "default",
			jobName:   "my-job",
			objects: []runtime.Object{
				&kubeadpv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{Name: "my-job", Namespace: "default"},
					Spec: kubeadpv1alpha1.JobSpec{
						AgentRef: &kubeadpv1alpha1.AgentReference{Name: "my-agent"},
					},
					Status: kubeadpv1alpha1.JobExecutionStatus{
						Phase: kubeadpv1alpha1.JobPhaseCompleted,
						Session: &kubeadpv1alpha1.SessionInfo{
							ID: "session-789",
						},
						AgentRef: &kubeadpv1alpha1.AgentReference{Name: "my-agent"},
					},
				},
				&kubeadpv1alpha1.Agent{
					ObjectMeta: metav1.ObjectMeta{Name: "my-agent", Namespace: "default"},
					Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace", Suspend: true},
					Status: kubeadpv1alpha1.AgentStatus{
						Ready:     false,
						Suspended: true,
						URL:       "http://my-agent-server.default.svc.cluster.local:4096",
					},
				},
			},
			wantSessionID: "session-789",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			scheme := newTestScheme()
			k8sClient := fake.NewClientBuilder().
				WithScheme(scheme).
				WithRuntimeObjects(tt.objects...).
				WithStatusSubresource(&kubeadpv1alpha1.Job{}, &kubeadpv1alpha1.Agent{}).
				Build()

			handler := NewJobSessionHandler(k8sClient, clusterDomain)
			_, sessionID, _, err := handler.resolveJobSessionURL(context.Background(), tt.namespace, tt.jobName)

			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("expected error containing %q, got nil", tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Errorf("expected error containing %q, got %q", tt.wantErr, err.Error())
				}
				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if sessionID != tt.wantSessionID {
				t.Errorf("sessionID = %q, want %q", sessionID, tt.wantSessionID)
			}
		})
	}
}

func TestJobSessionHandler_RelaysWorkerErrors(t *testing.T) {
	prevLoopback := allowLoopbackWorkers
	allowLoopbackWorkers = true
	t.Cleanup(func() { allowLoopbackWorkers = prevLoopback })

	workerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":"job not found","code":"not_found"}`))
	}))
	defer workerSrv.Close()

	scheme := newTestScheme()
	k8sClient := fake.NewClientBuilder().
		WithScheme(scheme).
		WithRuntimeObjects(
			&kubeadpv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{Name: "my-job", Namespace: "default"},
				Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "my-agent"}},
				Status:     kubeadpv1alpha1.JobExecutionStatus{JobID: "job-404"},
			},
			&kubeadpv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{Name: "my-agent", Namespace: "default"},
				Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
				Status:     kubeadpv1alpha1.AgentStatus{Ready: true, URL: workerSrv.URL},
			},
		).
		WithStatusSubresource(&kubeadpv1alpha1.Job{}, &kubeadpv1alpha1.Agent{}).
		Build()

	handler := NewJobSessionHandler(k8sClient, "cluster.local")

	for _, tc := range []struct {
		name string
		fn   http.HandlerFunc
	}{
		{name: "GetSession", fn: handler.GetSession},
		{name: "GetSessionMessages", fn: handler.GetSessionMessages},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/default/jobs/my-job/session", nil)
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("namespace", "default")
			rctx.URLParams.Add("name", "my-job")
			req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))

			rec := httptest.NewRecorder()
			tc.fn(rec, req)
			if rec.Code != http.StatusNotFound {
				t.Errorf("%s status = %d, want %d (body: %s)", tc.name, rec.Code, http.StatusNotFound, rec.Body.String())
			}
		})
	}
}
