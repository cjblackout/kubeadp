// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	fakekubeadp "github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

func TestJobActionHandler(t *testing.T) {
	fw := fakekubeadp.New("token-123")
	defer fw.Close()

	fw.AddJob(&kubeadp.Job{
		JobID:  "job-1",
		Status: "running",
		Engine: "opencode",
	})

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Status: kubeadpv1alpha1.AgentStatus{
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

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-job",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{
				Name: "test-agent",
			},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			JobID:  "job-1",
			Worker: &kubeadpv1alpha1.WorkerJobStatus{},
		},
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).WithObjects(agent, secret, job).Build()
	handler := NewJobActionHandler(cl, nil, "cluster.local")

	// 1. Retry
	r := chi.NewRouter()
	r.Post("/namespaces/{namespace}/jobs/{name}/retry", handler.Retry)
	r.Post("/namespaces/{namespace}/jobs/{name}/kill", handler.Kill)
	r.Get("/namespaces/{namespace}/jobs/{name}/todo", handler.Todo)
	r.Get("/namespaces/{namespace}/jobs/{name}/diff", handler.Diff)

	req := httptest.NewRequest(http.MethodPost, "/namespaces/default/jobs/test-job/retry", stringsReader(`{"prompt":"retry please"}`))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from retry, got %d: %s", w.Code, w.Body.String())
	}

	// Verify job actionRequests recorded
	var updatedJob kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "test-job"}, &updatedJob); err != nil {
		t.Fatalf("failed to get updated job: %v", err)
	}
	if len(updatedJob.Spec.ActionRequests) == 0 {
		t.Fatalf("expected actionRequests to be appended on job")
	}
	if updatedJob.Spec.ActionRequests[0].Type != "retry" {
		t.Errorf("expected actionRequests[0].type retry, got %s", updatedJob.Spec.ActionRequests[0].Type)
	}

	// 2. Kill
	reqKill := httptest.NewRequest(http.MethodPost, "/namespaces/default/jobs/test-job/kill", nil)
	wKill := httptest.NewRecorder()
	r.ServeHTTP(wKill, reqKill)
	if wKill.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from kill, got %d: %s", wKill.Code, wKill.Body.String())
	}

	// 3. Todo
	reqTodo := httptest.NewRequest(http.MethodGet, "/namespaces/default/jobs/test-job/todo", nil)
	wTodo := httptest.NewRecorder()
	r.ServeHTTP(wTodo, reqTodo)
	if wTodo.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from todo, got %d: %s", wTodo.Code, wTodo.Body.String())
	}

	// 4. Diff
	reqDiff := httptest.NewRequest(http.MethodGet, "/namespaces/default/jobs/test-job/diff?stat=true", nil)
	wDiff := httptest.NewRecorder()
	r.ServeHTTP(wDiff, reqDiff)
	if wDiff.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from diff, got %d: %s", wDiff.Code, wDiff.Body.String())
	}
}

func stringsReader(s string) *strings.Reader {
	return strings.NewReader(s)
}

func TestJobActionHandlersAppendActionRequests(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	cases := []struct {
		name    string
		call    func(h *JobActionHandler) http.HandlerFunc
		path    string
		body    string
		want    string
		checkFn func(t *testing.T, r kubeadpv1alpha1.JobActionRequest)
	}{
		{"commit", func(h *JobActionHandler) http.HandlerFunc { return h.Commit }, "commit", `{"message":"m","only":["a"],"exclude":["b"]}`, "commit",
			func(t *testing.T, r kubeadpv1alpha1.JobActionRequest) {
				if r.Prompt != "m" || len(r.Only) != 1 || len(r.Exclude) != 1 {
					t.Fatalf("commit fields not carried: %+v", r)
				}
			}},
		{"discard", func(h *JobActionHandler) http.HandlerFunc { return h.Discard }, "discard", `{"files":["x","y"]}`, "discard",
			func(t *testing.T, r kubeadpv1alpha1.JobActionRequest) {
				if len(r.Files) != 2 {
					t.Fatalf("discard files not carried: %+v", r)
				}
			}},
		{"clean", func(h *JobActionHandler) http.HandlerFunc { return h.Clean }, "clean", `{"force":true,"purge_log":true}`, "clean",
			func(t *testing.T, r kubeadpv1alpha1.JobActionRequest) {
				if !r.Force || !r.PurgeLog {
					t.Fatalf("clean fields not carried: %+v", r)
				}
			}},
		{"retry", func(h *JobActionHandler) http.HandlerFunc { return h.Retry }, "retry", `{"prompt":"p","hindsight":"on","hindsight_query":"find x"}`, "retry",
			func(t *testing.T, r kubeadpv1alpha1.JobActionRequest) {
				if r.Prompt != "p" || r.Hindsight != "on" || r.HindsightQuery != "find x" {
					t.Fatalf("retry fields not carried: %+v", r)
				}
			}},
		{"review", func(h *JobActionHandler) http.HandlerFunc { return h.Review }, "review", `{"reviewer_model":"m1"}`, "review",
			func(t *testing.T, r kubeadpv1alpha1.JobActionRequest) {
				if r.Model != "m1" {
					t.Fatalf("review model not carried: %+v", r)
				}
			}},
		{"message", func(h *JobActionHandler) http.HandlerFunc { return h.Message }, "message", `{"text":"hi"}`, "message",
			func(t *testing.T, r kubeadpv1alpha1.JobActionRequest) {
				if r.Prompt != "hi" {
					t.Fatalf("message text not carried: %+v", r)
				}
			}},
		{"interrupt", func(h *JobActionHandler) http.HandlerFunc { return h.Interrupt }, "interrupt", ``, "interrupt", nil},
		{"pause", func(h *JobActionHandler) http.HandlerFunc { return h.Pause }, "pause", `{"paused":true}`, "pause", nil},
		{"unpause", func(h *JobActionHandler) http.HandlerFunc { return h.Pause }, "pause", `{"paused":false}`, "resume", nil},
		{"resume", func(h *JobActionHandler) http.HandlerFunc { return h.Resume }, "resume", `{"prompt":"go"}`, "resume", nil},
		{"fork", func(h *JobActionHandler) http.HandlerFunc { return h.Fork }, "fork", ``, "fork", nil},
		{"compact", func(h *JobActionHandler) http.HandlerFunc { return h.Compact }, "compact", ``, "compact", nil},
		{"revert", func(h *JobActionHandler) http.HandlerFunc { return h.Revert }, "revert", `{"commit":"abc"}`, "revert",
			func(t *testing.T, r kubeadpv1alpha1.JobActionRequest) {
				if r.Commit != "abc" {
					t.Fatalf("revert commit not carried: %+v", r)
				}
			}},
		{"unrevert", func(h *JobActionHandler) http.HandlerFunc { return h.Unrevert }, "unrevert", ``, "unrevert", nil},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			job := &kubeadpv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{Name: "t", Namespace: "default"},
				Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
			}
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(job).Build()
			h := NewJobActionHandler(cl, nil, "cluster.local")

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

			var got kubeadpv1alpha1.Job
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

func TestJobActionHandlersRejectEmptyInput(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	for name, call := range map[string]func(h *JobActionHandler) http.HandlerFunc{
		"discard": func(h *JobActionHandler) http.HandlerFunc { return h.Discard },
		"message": func(h *JobActionHandler) http.HandlerFunc { return h.Message },
	} {
		t.Run(name, func(t *testing.T) {
			job := &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "t", Namespace: "default"}}
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(job).Build()
			h := NewJobActionHandler(cl, nil, "cluster.local")
			req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{}`))
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("namespace", "default")
			rctx.URLParams.Add("name", "t")
			req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
			w := httptest.NewRecorder()
			call(h)(w, req)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status %d, want 400", w.Code)
			}
		})
	}
}

// Read-only roles cannot read the Agent's worker-token Secret; the server must read it with its own
// identity (the caller is authorized per route), or diff/files/events/worker info answer 401.
func TestWorkerTokenIsReadWithServerIdentity(t *testing.T) {
	fw := fakekubeadp.New("token-123")
	defer fw.Close()
	fw.AddJob(&kubeadp.Job{JobID: "job-1", Status: "done", Engine: "opencode"})

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: controller.KubeadpSecretName("test-agent"), Namespace: "default"},
		Data:       map[string][]byte{controller.KubeadpAPITokenKey: []byte("token-123")},
	}
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "test-job", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"}},
		Status:     kubeadpv1alpha1.JobExecutionStatus{JobID: "job-1", Worker: &kubeadpv1alpha1.WorkerJobStatus{}},
	}
	server := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret, job).Build()
	// The caller's (impersonated) client sees the Job and Agent but not the Secret.
	caller := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent.DeepCopy(), job.DeepCopy()).Build()

	h := NewJobActionHandler(server, nil, "cluster.local")
	r := chi.NewRouter()
	r.Get("/namespaces/{namespace}/jobs/{name}/diff", h.Diff)
	req := httptest.NewRequest(http.MethodGet, "/namespaces/default/jobs/test-job/diff?stat=true", nil)
	req = req.WithContext(context.WithValue(req.Context(), ClientContextKey{}, client.Client(caller)))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("diff with a caller that cannot read Secrets: %d %s", w.Code, w.Body.String())
	}
}

// A refused action must come back as an error, not as 200 "retried".
func TestActionAnswerCarriesTheControllersResult(t *testing.T) {
	old := actionResultWait
	actionResultWait = 3 * time.Second
	defer func() { actionResultWait = old }()

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "t", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).WithObjects(job).Build()
	h := NewJobActionHandler(cl, nil, "cluster.local")

	call := func(result, errMsg string) *httptest.ResponseRecorder {
		// the "controller": records the result of the newest request shortly after it is appended
		go func() {
			time.Sleep(300 * time.Millisecond)
			var j kubeadpv1alpha1.Job
			if err := cl.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "t"}, &j); err != nil {
				return
			}
			last := j.Spec.ActionRequests[len(j.Spec.ActionRequests)-1]
			j.Status.Actions = append(j.Status.Actions, kubeadpv1alpha1.JobAction{ID: last.ID, Type: last.Type, Result: result, Error: errMsg})
			_ = cl.Status().Update(context.Background(), &j)
		}()
		req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{}`))
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("namespace", "default")
		rctx.URLParams.Add("name", "t")
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
		w := httptest.NewRecorder()
		h.Retry(w, req)
		return w
	}

	if w := call("retried", "kubeadp api error (status 400, code retry_already_completed): job has already completed successfully"); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "retry_already_completed") {
		t.Fatalf("a refused retry must be 409 with the worker's message, got %d %s", w.Code, w.Body.String())
	}
	if w := call("retried", ""); w.Code != http.StatusOK {
		t.Fatalf("a successful retry must be 200, got %d %s", w.Code, w.Body.String())
	}

	actionResultWait = 300 * time.Millisecond
	req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(`{}`))
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("namespace", "default")
	rctx.URLParams.Add("name", "t")
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
	w := httptest.NewRecorder()
	h.Retry(w, req)
	if w.Code != http.StatusAccepted {
		t.Fatalf("an action nobody executed in time must be 202 queued, got %d %s", w.Code, w.Body.String())
	}
}

func TestQuotaOverride(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "held-job",
			Namespace: "default",
			Labels:    map[string]string{"kubeadp.io/quota-warning": "weekly"},
		},
		Spec: kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).WithObjects(job).Build()
	h := NewJobActionHandler(cl, nil, "cluster.local")

	r := chi.NewRouter()
	r.Post("/namespaces/{namespace}/jobs/{name}/quota-override", h.QuotaOverride)

	req := httptest.NewRequest(http.MethodPost, "/namespaces/default/jobs/held-job/quota-override", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"overridden":true`) {
		t.Fatalf("expected overridden:true in body, got %s", w.Body.String())
	}

	var updated kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "held-job"}, &updated); err != nil {
		t.Fatalf("failed to re-get job: %v", err)
	}
	if got := updated.Annotations["kubeadp.io/quota-override"]; got != "true" {
		t.Fatalf("expected quota-override annotation set to true, got %q", got)
	}
}

func TestQuotaOverrideNotFound(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).Build()
	h := NewJobActionHandler(cl, nil, "cluster.local")

	r := chi.NewRouter()
	r.Post("/namespaces/{namespace}/jobs/{name}/quota-override", h.QuotaOverride)

	req := httptest.NewRequest(http.MethodPost, "/namespaces/default/jobs/absent/quota-override", nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for a missing job, got %d %s", w.Code, w.Body.String())
	}
}
