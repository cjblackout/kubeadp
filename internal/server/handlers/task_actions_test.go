// Copyright Contributors to the KubeOpenCode project

package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
	"github.com/kubeopencode/kubeopencode/internal/controller"
	"github.com/kubeopencode/kubeopencode/internal/kubeadp"
	fakekubeadp "github.com/kubeopencode/kubeopencode/internal/kubeadp/fake"
)

func TestTaskActionHandler(t *testing.T) {
	fw := fakekubeadp.New("token-123")
	defer fw.Close()

	fw.AddJob(&kubeadp.Job{
		JobID:  "job-1",
		Status: "running",
		Engine: "opencode",
	})

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeopenv1alpha1.AddToScheme(scheme)

	agent := &kubeopenv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Status: kubeopenv1alpha1.AgentStatus{
			URL:   fw.URL(),
			Ready: true,
		},
	}

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      controller.KubeadpSecretName("test-agent"),
			Namespace: "default",
		},
		Data: map[string][]byte{
			controller.KubeadpAPITokenKey: []byte("token-123"),
		},
	}

	task := &kubeopenv1alpha1.Task{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-task",
			Namespace: "default",
		},
		Spec: kubeopenv1alpha1.TaskSpec{
			AgentRef: &kubeopenv1alpha1.AgentReference{
				Name: "test-agent",
			},
		},
		Status: kubeopenv1alpha1.TaskExecutionStatus{
			Job: &kubeopenv1alpha1.JobStatus{
				ID: "job-1",
			},
		},
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeopenv1alpha1.Task{}).WithObjects(agent, secret, task).Build()
	handler := NewTaskActionHandler(cl, nil, "cluster.local")

	// 1. Retry
	r := chi.NewRouter()
	r.Post("/namespaces/{namespace}/tasks/{name}/retry", handler.Retry)
	r.Post("/namespaces/{namespace}/tasks/{name}/kill", handler.Kill)
	r.Get("/namespaces/{namespace}/tasks/{name}/todo", handler.Todo)
	r.Get("/namespaces/{namespace}/tasks/{name}/diff", handler.Diff)

	req := httptest.NewRequest(http.MethodPost, "/namespaces/default/tasks/test-task/retry", stringsReader(`{"prompt":"retry please"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from retry, got %d: %s", w.Code, w.Body.String())
	}

	// Verify task actionRequests recorded
	var updatedTask kubeopenv1alpha1.Task
	if err := cl.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "test-task"}, &updatedTask); err != nil {
		t.Fatalf("failed to get updated task: %v", err)
	}
	if len(updatedTask.Spec.ActionRequests) == 0 {
		t.Fatalf("expected actionRequests to be appended on task")
	}
	if updatedTask.Spec.ActionRequests[0].Type != "retry" {
		t.Errorf("expected actionRequests[0].type retry, got %s", updatedTask.Spec.ActionRequests[0].Type)
	}

	// 2. Kill
	reqKill := httptest.NewRequest(http.MethodPost, "/namespaces/default/tasks/test-task/kill", nil)
	wKill := httptest.NewRecorder()
	r.ServeHTTP(wKill, reqKill)
	if wKill.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from kill, got %d: %s", wKill.Code, wKill.Body.String())
	}

	// 3. Todo
	reqTodo := httptest.NewRequest(http.MethodGet, "/namespaces/default/tasks/test-task/todo", nil)
	wTodo := httptest.NewRecorder()
	r.ServeHTTP(wTodo, reqTodo)
	if wTodo.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from todo, got %d: %s", wTodo.Code, wTodo.Body.String())
	}

	// 4. Diff
	reqDiff := httptest.NewRequest(http.MethodGet, "/namespaces/default/tasks/test-task/diff?stat=true", nil)
	wDiff := httptest.NewRecorder()
	r.ServeHTTP(wDiff, reqDiff)
	if wDiff.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from diff, got %d: %s", wDiff.Code, wDiff.Body.String())
	}
}

func stringsReader(s string) *strings.Reader {
	return strings.NewReader(s)
}

func TestTaskActionHandlersAppendActionRequests(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeopenv1alpha1.AddToScheme(scheme)

	cases := []struct {
		name    string
		call    func(h *TaskActionHandler) http.HandlerFunc
		path    string
		body    string
		want    string
		checkFn func(t *testing.T, r kubeopenv1alpha1.TaskActionRequest)
	}{
		{"commit", func(h *TaskActionHandler) http.HandlerFunc { return h.Commit }, "commit", `{"message":"m","only":["a"],"exclude":["b"]}`, "commit",
			func(t *testing.T, r kubeopenv1alpha1.TaskActionRequest) {
				if r.Prompt != "m" || len(r.Only) != 1 || len(r.Exclude) != 1 {
					t.Fatalf("commit fields not carried: %+v", r)
				}
			}},
		{"discard", func(h *TaskActionHandler) http.HandlerFunc { return h.Discard }, "discard", `{"files":["x","y"]}`, "discard",
			func(t *testing.T, r kubeopenv1alpha1.TaskActionRequest) {
				if len(r.Files) != 2 {
					t.Fatalf("discard files not carried: %+v", r)
				}
			}},
		{"clean", func(h *TaskActionHandler) http.HandlerFunc { return h.Clean }, "clean", `{}`, "clean", nil},
		{"review", func(h *TaskActionHandler) http.HandlerFunc { return h.Review }, "review", `{"reviewer_model":"m1"}`, "review",
			func(t *testing.T, r kubeopenv1alpha1.TaskActionRequest) {
				if r.Model != "m1" {
					t.Fatalf("review model not carried: %+v", r)
				}
			}},
		{"message", func(h *TaskActionHandler) http.HandlerFunc { return h.Message }, "message", `{"text":"hi"}`, "message",
			func(t *testing.T, r kubeopenv1alpha1.TaskActionRequest) {
				if r.Prompt != "hi" {
					t.Fatalf("message text not carried: %+v", r)
				}
			}},
		{"interrupt", func(h *TaskActionHandler) http.HandlerFunc { return h.Interrupt }, "interrupt", ``, "interrupt", nil},
		{"pause", func(h *TaskActionHandler) http.HandlerFunc { return h.Pause }, "pause", `{"paused":true}`, "pause", nil},
		{"unpause", func(h *TaskActionHandler) http.HandlerFunc { return h.Pause }, "pause", `{"paused":false}`, "resume", nil},
		{"resume", func(h *TaskActionHandler) http.HandlerFunc { return h.Resume }, "resume", `{"prompt":"go"}`, "resume", nil},
		{"compact", func(h *TaskActionHandler) http.HandlerFunc { return h.Compact }, "compact", ``, "compact", nil},
		{"revert", func(h *TaskActionHandler) http.HandlerFunc { return h.Revert }, "revert", `{"commit":"abc"}`, "revert",
			func(t *testing.T, r kubeopenv1alpha1.TaskActionRequest) {
				if r.Prompt != "abc" {
					t.Fatalf("revert commit not carried: %+v", r)
				}
			}},
		{"unrevert", func(h *TaskActionHandler) http.HandlerFunc { return h.Unrevert }, "unrevert", ``, "unrevert", nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			task := &kubeopenv1alpha1.Task{
				ObjectMeta: metav1.ObjectMeta{Name: "t", Namespace: "default"},
				Spec:       kubeopenv1alpha1.TaskSpec{AgentRef: &kubeopenv1alpha1.AgentReference{Name: "a"}},
			}
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(task).Build()
			h := NewTaskActionHandler(cl, nil, "cluster.local")

			req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(tc.body))
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("namespace", "default")
			rctx.URLParams.Add("name", "t")
			req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
			w := httptest.NewRecorder()
			tc.call(h)(w, req)
			if w.Code != http.StatusOK {
				t.Fatalf("status %d: %s", w.Code, w.Body.String())
			}

			var got kubeopenv1alpha1.Task
			if err := cl.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "t"}, &got); err != nil {
				t.Fatal(err)
			}
			if len(got.Spec.ActionRequests) != 1 {
				t.Fatalf("want 1 actionRequest, got %d", len(got.Spec.ActionRequests))
			}
			r := got.Spec.ActionRequests[0]
			if r.Type != tc.want || r.ID == "" || r.By != "anonymous" {
				t.Fatalf("unexpected request %+v (want type %s, anonymous caller)", r, tc.want)
			}
			if tc.checkFn != nil {
				tc.checkFn(t, r)
			}
		})
	}
}
