// Copyright Contributors to the kubeadp project

package handlers

import (
	"compress/gzip"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	authzv1 "k8s.io/api/authorization/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/controller"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	fakekubeadp "github.com/cjblackout/kubeadp/internal/kubeadp/fake"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
	"github.com/cjblackout/kubeadp/internal/server/oidc"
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
	r.Get("/namespaces/{namespace}/jobs/{name}/job-log", handler.Log)
	r.Get("/namespaces/{namespace}/jobs/{name}/report", handler.Report)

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

	// 5. Transcript and report
	fw.SetLog("job-1", []byte("skipped\nhello\n"))
	fw.SetResult("job-1", &kubeadp.JobResult{JobID: "job-1", Status: "done", Response: "# All done"})
	for path, want := range map[string]string{
		"job-log?format=json&offset=8": `{"entries":[{"kind":"assistant","plane":"data","text":"hello"}],"has_more":false,"next_offset":14}`,
		"report":                       `{"report":"# All done","status":"done"}`,
	} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/namespaces/default/jobs/test-job/"+path, nil))
		if got := strings.TrimSpace(rec.Body.String()); rec.Code != http.StatusOK || got != want {
			t.Errorf("GET %s = %d %s, want %s", path, rec.Code, got, want)
		}
	}
}

// The report of a job that did not complete carries its terminal state and
// the recorded cause, so 'kubeadp-cli job result' can say why it failed.
func TestJobActionHandler_ReportCarriesTheCause(t *testing.T) {
	fw := fakekubeadp.New("token-123")
	defer fw.Close()

	fw.AddJob(&kubeadp.Job{
		JobID:  "job-1",
		Status: "failed",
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

	r := chi.NewRouter()
	r.Get("/namespaces/{namespace}/jobs/{name}/report", handler.Report)

	fw.SetResult("job-1", &kubeadp.JobResult{
		JobID:  "job-1",
		Status: "failed",
		Error:  "Model unavailable: provider/no-such-model",
		Reason: "Model unavailable: provider/no-such-model",
	})
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/namespaces/default/jobs/test-job/report", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from report, got %d: %s", rec.Code, rec.Body.String())
	}
	want := `{"error":"Model unavailable: provider/no-such-model","reason":"Model unavailable: provider/no-such-model","report":"","status":"failed"}`
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Errorf("GET report = %s, want %s", got, want)
	}

	// A done job carries the status but no error/reason keys.
	fw.SetResult("job-1", &kubeadp.JobResult{JobID: "job-1", Status: "done", Response: "ok"})
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/namespaces/default/jobs/test-job/report", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from report, got %d: %s", rec.Code, rec.Body.String())
	}
	want = `{"report":"ok","status":"done"}`
	if got := strings.TrimSpace(rec.Body.String()); got != want {
		t.Errorf("GET report = %s, want %s", got, want)
	}
}

// A diff over the served limit answers 413 naming the limit and the way to
// see the changes, not a 502 from the client's body limit; a diff at the
// limit is served in full.
func TestJobActionHandler_DiffTooLarge(t *testing.T) {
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

	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret, job).Build()
	handler := NewJobActionHandler(cl, nil, "cluster.local")

	r := chi.NewRouter()
	r.Get("/namespaces/{namespace}/jobs/{name}/diff", handler.Diff)

	// Over the limit: 413, naming the limit and the way to see the changes.
	fw.SetDiff("job-1", strings.Repeat("x", diffServeLimit+1))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/namespaces/default/jobs/test-job/diff", nil))
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("diff over the limit: status %d %s, want 413", w.Code, w.Body.String())
	}
	if got := w.Body.String(); !strings.Contains(got, "16 MiB") || !strings.Contains(got, "kubeadp-cli job diff") {
		t.Errorf("the 413 must name the limit and kubeadp-cli job diff, got %s", got)
	}

	// At the limit: served in full.
	fw.SetDiff("job-1", strings.Repeat("x", diffServeLimit))
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/namespaces/default/jobs/test-job/diff", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("diff at the limit: status %d, want 200", w.Code)
	}
	if got := w.Body.Len(); got != diffServeLimit {
		t.Errorf("diff at the limit: served %d bytes, want %d", got, diffServeLimit)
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
		{"pause without a body", func(h *JobActionHandler) http.HandlerFunc { return h.Pause }, "pause", ``, "pause", nil},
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

// exportTestHarness builds the handler + route + fake worker used by the
// export tests. The k8s clientset is required: export with a commit message
// runs a SubjectAccessReview for jobs/commit. controller models the Job
// controller's execution of the commit the handler records as an
// JobActionRequest: it receives the server client and the fake worker and may
// mirror the commit onto the worker (fw.SetCommit) and record the result in
// status.actions, exactly like reconcileJobActions does on a real cluster.
func exportTestHarness(t *testing.T, commitAllowed bool, simulate func(cl client.Client, fw *fakekubeadp.Worker)) (client.Client, *fakekubeadp.Worker, *chi.Mux, *k8sfake.Clientset, func(verb, subresource string)) {
	t.Helper()
	fw := fakekubeadp.New("token-123")
	t.Cleanup(fw.Close)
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

	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).
		WithObjects(agent, secret, job).Build()

	cs := k8sfake.NewSimpleClientset()
	sar := sarAllowedFor(cs, "commit", commitAllowed)
	// Record the SARs the handler creates so a test can assert what was asked.
	var sars []authzv1.SubjectAccessReview
	sar.PrependReactor("create", "subjectaccessreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		sars = append(sars, *action.(k8stesting.CreateAction).GetObject().(*authzv1.SubjectAccessReview))
		return false, nil, nil
	})

	if simulate != nil {
		simulate(cl, fw)
	}

	handler := NewJobActionHandler(cl, cs, "cluster.local")
	r := chi.NewRouter()
	r.Get("/namespaces/{namespace}/jobs/{name}/export", handler.Export)

	return cl, fw, r, cs, func(verb, subresource string) {
		t.Helper()
		for _, s := range sars {
			ra := s.Spec.ResourceAttributes
			if ra != nil && ra.Subresource == subresource && ra.Verb == verb {
				return
			}
		}
		t.Fatalf("no SubjectAccessReview for %s on jobs/%s was created", verb, subresource)
	}
}

// waitForJobActionRequest polls until the job carries an action request of the
// given type (the handler appends it), or the deadline passes.
func waitForJobActionRequest(cl client.Client, typ string) (kubeadpv1alpha1.Job, kubeadpv1alpha1.JobActionRequest, bool) {
	deadline := time.Now().Add(2 * time.Second)
	for {
		var j kubeadpv1alpha1.Job
		if err := cl.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "test-job"}, &j); err == nil {
			for i := range j.Spec.ActionRequests {
				if j.Spec.ActionRequests[i].Type == typ {
					return j, j.Spec.ActionRequests[i], true
				}
			}
		}
		if !time.Now().Before(deadline) {
			return j, kubeadpv1alpha1.JobActionRequest{}, false
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// exportCommitSimulate models the controller executing the commit the handler
// recorded: once the commit request appears, it commits the worktree on the
// fake worker, records the success in status.actions, and mirrors the commit
// into status.worker (as refreshFinishedWorkerStatus does for a finished job).
func exportCommitSimulate() func(cl client.Client, fw *fakekubeadp.Worker) {
	return func(cl client.Client, fw *fakekubeadp.Worker) {
		go func() {
			j, req, ok := waitForJobActionRequest(cl, "commit")
			if !ok {
				return
			}
			fw.SetCommit("job-1", "cafe123")
			j.Status.Actions = append(j.Status.Actions, kubeadpv1alpha1.JobAction{ID: req.ID, Type: "commit", By: req.By, Result: "committed"})
			if j.Status.Worker == nil {
				j.Status.Worker = &kubeadpv1alpha1.WorkerJobStatus{}
			}
			j.Status.Worker.Commit = "cafe123"
			_ = cl.Status().Update(context.Background(), &j)
		}()
	}
}

// exportCommitErrorSimulate models the controller executing a commit that the
// worker refuses: it records the failure in status.actions without committing
// the worktree, so the export must answer the error and stream nothing.
func exportCommitErrorSimulate(errMsg string) func(cl client.Client, fw *fakekubeadp.Worker) {
	return func(cl client.Client, _ *fakekubeadp.Worker) {
		go func() {
			j, req, ok := waitForJobActionRequest(cl, "commit")
			if !ok {
				return
			}
			j.Status.Actions = append(j.Status.Actions, kubeadpv1alpha1.JobAction{ID: req.ID, Type: "commit", By: req.By, Error: errMsg})
			_ = cl.Status().Update(context.Background(), &j)
		}()
	}
}

// exportHarnessWithCommit is the message-export variant of exportTestHarness:
// it lets the handler wait for the controller to execute the commit it records
// and models that controller (committing the worktree, recording the action,
// mirroring status.worker), exactly like reconcileJobActions on a real cluster.
func exportHarnessWithCommit(t *testing.T, commitAllowed bool) (client.Client, *fakekubeadp.Worker, *chi.Mux, *k8sfake.Clientset, func(verb, subresource string)) {
	t.Helper()
	restoreAction := setActionResultWait(3 * time.Second)
	t.Cleanup(restoreAction)
	// Export with a commit waits exportResultWait (separate, longer in
	// production) for the controller to run the commit; keep it short in tests.
	restoreExport := setExportResultWait(3 * time.Second)
	t.Cleanup(restoreExport)
	return exportTestHarness(t, commitAllowed, exportCommitSimulate())
}

func TestJobExportWithoutCommitMessage(t *testing.T) {
	_, fw, r, _, _ := exportTestHarness(t, true, nil)

	// The fake worker treats every freshly created job as dirty, so export
	// without a message answers export_uncommitted; the operator must pass
	// the worker's 4xx through to the client.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/namespaces/default/jobs/test-job/export", nil))

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 export_uncommitted pass-through, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "export_uncommitted") {
		t.Fatalf("expected export_uncommitted in body, got %s", w.Body.String())
	}

	reqs := fw.Requests()
	if len(reqs) == 0 || reqs[len(reqs)-1].Path != "/api/v1/jobs/job-1/export" {
		t.Fatalf("expected a worker export request, got %+v", reqs)
	}
}

// setActionResultWait lets a test control how long the handler waits for the
// controller to execute an action; init() sets it to 0 (no controller in unit
// tests). It returns a restore function.
func setActionResultWait(d time.Duration) func() {
	old := actionResultWait
	actionResultWait = d
	return func() { actionResultWait = old }
}

// setExportResultWait is the export-specific counterpart: it controls the
// longer wait an export with a commit message gives the controller before
// answering 503 with Retry-After instead of an archive.
func setExportResultWait(d time.Duration) func() {
	old := exportResultWait
	exportResultWait = d
	return func() { exportResultWait = old }
}

func TestJobExportWithCommitMessage(t *testing.T) {
	// The export records the commit as an action request and waits for the
	// controller to execute it before streaming the now-clean worktree.
	cl, fw, r, _, assertSAR := exportHarnessWithCommit(t, true)

	req := httptest.NewRequest(http.MethodGet,
		"/namespaces/default/jobs/test-job/export?message="+url.QueryEscape("wip: export me"), nil)
	req = req.WithContext(context.WithValue(req.Context(), authmiddleware.UserInfoKey,
		&authmiddleware.UserInfo{Username: "alice", Groups: []string{"viewers"}}))
	req.Header.Set(oidc.RefreshHeader, "kubeadp")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	// The operator gzips the worker's raw tar stream.
	gzr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatalf("expected a gzipped response body, got %q: %v", w.Body.String(), err)
	}
	uncompressed, err := io.ReadAll(gzr)
	if err != nil {
		t.Fatalf("decompressing response: %v", err)
	}
	if string(uncompressed) != "fake-tar-export-content" {
		t.Fatalf("unexpected decompressed export body %q", string(uncompressed))
	}
	if got := w.Header().Get("Content-Disposition"); !strings.Contains(got, "test-job-job-1.tar.gz") {
		t.Fatalf("unexpected Content-Disposition %q", got)
	}
	if got := w.Header().Get("Content-Type"); got != "application/gzip" {
		t.Fatalf("unexpected Content-Type %q", got)
	}

	assertSAR("update", "commit")

	// The commit is recorded as an action request and mirrored into the job's
	// worker status, exactly like an explicit commit (J1-09).
	var got kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "test-job"}, &got); err != nil {
		t.Fatalf("re-read job: %v", err)
	}
	committed := false
	for i := range got.Spec.ActionRequests {
		ar := &got.Spec.ActionRequests[i]
		if ar.Type == "commit" && ar.Prompt == "wip: export me" {
			committed = true
		}
	}
	if !committed {
		t.Fatalf("expected a recorded commit action request, got %+v", got.Spec.ActionRequests)
	}
	if got.Status.Worker == nil || got.Status.Worker.Commit != "cafe123" {
		t.Fatalf("expected status.worker.commit mirrored by the controller, got %+v", got.Status.Worker)
	}

	reqs := fw.Requests()
	if len(reqs) == 0 {
		t.Fatal("expected a worker export request")
	}
	last := reqs[len(reqs)-1]
	if got := last.Query.Get("format"); got != "tar" {
		t.Fatalf("format not forwarded as tar, got %q", got)
	}
	if got := last.Query.Get("message"); got != "" {
		t.Fatalf("commit message must not be re-sent to the worker, got %q", got)
	}
}

func TestJobExportPatchPassthrough(t *testing.T) {
	_, fw, r, _, assertSAR := exportHarnessWithCommit(t, true)

	req := httptest.NewRequest(http.MethodGet,
		"/namespaces/default/jobs/test-job/export?format=patch&message="+url.QueryEscape("wip: patch export"), nil)
	req = req.WithContext(context.WithValue(req.Context(), authmiddleware.UserInfoKey,
		&authmiddleware.UserInfo{Username: "alice", Groups: []string{"viewers"}}))
	req.Header.Set(oidc.RefreshHeader, "kubeadp")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	// A patch is streamed through unchanged: not gzipped, exact body.
	if w.Body.String() != "fake-patch-content" {
		t.Fatalf("unexpected patch body %q", w.Body.String())
	}
	if got := w.Header().Get("Content-Disposition"); !strings.Contains(got, "test-job-job-1.patch") {
		t.Fatalf("unexpected Content-Disposition %q", got)
	}
	if got := w.Header().Get("Content-Type"); !strings.Contains(got, "text/x-patch") {
		t.Fatalf("unexpected Content-Type %q", got)
	}

	assertSAR("update", "commit")

	reqs := fw.Requests()
	if len(reqs) == 0 {
		t.Fatal("expected a worker export request")
	}
	last := reqs[len(reqs)-1]
	if got := last.Query.Get("format"); got != "patch" {
		t.Fatalf("format not forwarded as patch, got %q", got)
	}
	if got := last.Query.Get("message"); got != "" {
		t.Fatalf("commit message must not be re-sent to the worker, got %q", got)
	}
}

func TestJobExportInvalidFormatRejected(t *testing.T) {
	_, fw, r, _, _ := exportTestHarness(t, true, nil)

	// Unknown formats are rejected by the operator before any worker call.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet,
		"/namespaces/default/jobs/test-job/export?format=bogus", nil))

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for an unknown format, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "invalid_export_format") {
		t.Fatalf("expected invalid_export_format in body, got %s", w.Body.String())
	}
	if reqs := fw.Requests(); len(reqs) != 0 {
		t.Fatalf("expected no worker request for an invalid format, got %+v", reqs)
	}
}

func TestJobExportTarIsDefault(t *testing.T) {
	_, fw, r, _, _ := exportHarnessWithCommit(t, true)
	// A commit message makes the fresh job exportable; default format is tar.
	req := httptest.NewRequest(http.MethodGet,
		"/namespaces/default/jobs/test-job/export?message=default+format", nil)
	req = req.WithContext(context.WithValue(req.Context(), authmiddleware.UserInfoKey,
		&authmiddleware.UserInfo{Username: "alice"}))
	req.Header.Set(oidc.RefreshHeader, "kubeadp")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Content-Type"); got != "application/gzip" {
		t.Fatalf("expected application/gzip for the default format, got %q", got)
	}
	if got := w.Header().Get("Content-Disposition"); !strings.Contains(got, ".tar.gz") {
		t.Fatalf("expected .tar.gz download for the default format, got %q", got)
	}
	if reqs := fw.Requests(); len(reqs) == 0 || reqs[len(reqs)-1].Query.Get("format") != "tar" {
		t.Fatalf("expected the worker asked for format=tar, got %+v", reqs)
	}
}

func TestJobExportWithoutAuthSkipsCommitCheckWithoutFormat(t *testing.T) {
	// Regression guard: a user who explicitly requests format=tar without a
	// message still gets a gzip tar but the worker refuses the dirty worktree,
	// and that 4xx is passed through.
	_, fw, r, _, _ := exportTestHarness(t, true, nil)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet,
		"/namespaces/default/jobs/test-job/export?format=tar", nil))

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 from the dirty worktree, got %d: %s", w.Code, w.Body.String())
	}
	if reqs := fw.Requests(); len(reqs) == 0 || reqs[len(reqs)-1].Query.Get("format") != "tar" {
		t.Fatalf("expected worker asked for format=tar, got %+v", reqs)
	}
}

func TestJobExportWithCommitMessageRequiresCommitPermission(t *testing.T) {
	_, _, r, _, _ := exportTestHarness(t, false, nil)

	// A user holding get on jobs/export but not update on jobs/commit must be
	// refused before any write reaches the worker.
	req := httptest.NewRequest(http.MethodGet,
		"/namespaces/default/jobs/test-job/export?message=wip", nil)
	req = req.WithContext(context.WithValue(req.Context(), authmiddleware.UserInfoKey,
		&authmiddleware.UserInfo{Username: "viewer"}))
	req.Header.Set(oidc.RefreshHeader, "kubeadp")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for caller without jobs/commit, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "jobs/commit") {
		t.Fatalf("expected jobs/commit in the 403 message, got %s", w.Body.String())
	}
}

func TestJobExportWithoutAuthSkipsCommitCheck(t *testing.T) {
	_, fw, r, _, _ := exportHarnessWithCommit(t, false)

	// With auth disabled there is no UserInfo; the SAR check is skipped and the
	// commit is still recorded as an action request (the controller executes it).
	// The caller still needs the CSRF header because the request carries no
	// Authorization header.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet,
		"/namespaces/default/jobs/test-job/export?message=wip", nil)
	req.Header.Set(oidc.RefreshHeader, "kubeadp")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for anonymous (auth disabled), got %d: %s", w.Code, w.Body.String())
	}
	reqs := fw.Requests()
	if len(reqs) == 0 {
		t.Fatal("expected a worker export request")
	}
	if got := reqs[len(reqs)-1].Query.Get("message"); got != "" {
		t.Fatalf("commit message must not be re-sent to the worker, got %q", got)
	}
}

func TestJobExportWithoutAuthAndWithoutCSRFIsRefused(t *testing.T) {
	// Even with no authenticated user the commit-on-export write is gated on the
	// CSRF header when no Authorization header is present: a cross-site link
	// could otherwise lean on an AllowAnonymous setup to commit changes.
	_, fw, r, _, _ := exportTestHarness(t, true, nil)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet,
		"/namespaces/default/jobs/test-job/export?message=wip", nil))

	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for a message export without CSRF header, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), oidc.RefreshHeader) {
		t.Fatalf("expected the CSRF header name in the 403 message, got %s", w.Body.String())
	}
	if reqs := fw.Requests(); len(reqs) != 0 {
		t.Fatalf("expected no worker call for a refused CSRF export, got %+v", reqs)
	}
}

func TestJobExportCookieStyleWithoutCSRFIsRefused(t *testing.T) {
	// A signed-in browser request sends the session cookie but no Authorization
	// header. A message-bearing export from such a request must be refused
	// without the CSRF header: it would otherwise commit the job's uncommitted
	// changes when a cross-site page simply links to the export URL.
	_, fw, r, _, _ := exportTestHarness(t, true, nil)

	req := httptest.NewRequest(http.MethodGet,
		"/namespaces/default/jobs/test-job/export?message=wip", nil)
	req = req.WithContext(context.WithValue(req.Context(), authmiddleware.UserInfoKey,
		&authmiddleware.UserInfo{Username: "alice"}))
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for a cookie-style message export without CSRF header, got %d: %s", w.Code, w.Body.String())
	}
	if reqs := fw.Requests(); len(reqs) != 0 {
		t.Fatalf("expected no worker call, got %+v", reqs)
	}
}

func TestJobExportCookieStyleWithCSRFIsAllowed(t *testing.T) {
	// The dashboard sends the CSRF header on every API request, so a real
	// cookie-authenticated export with a commit message goes through. The
	// commit itself is recorded as a JobActionRequest and executed by the
	// controller (simulated here), so the worker export carries no message.
	_, fw, r, _, _ := exportHarnessWithCommit(t, true)

	req := httptest.NewRequest(http.MethodGet,
		"/namespaces/default/jobs/test-job/export?message=wip", nil)
	req = req.WithContext(context.WithValue(req.Context(), authmiddleware.UserInfoKey,
		&authmiddleware.UserInfo{Username: "alice"}))
	req.Header.Set(oidc.RefreshHeader, "kubeadp")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if reqs := fw.Requests(); len(reqs) == 0 || reqs[len(reqs)-1].Query.Get("message") != "" {
		t.Fatalf("expected no message forwarded to worker (commit goes through the action queue), got %+v", reqs)
	}
}

func TestJobExportBearerWithoutCSRFIsAllowed(t *testing.T) {
	// Bearer-token callers (CLI, service accounts) carry no session cookie and
	// are not browser-driven; they need no CSRF header. The commit is recorded
	// as a JobActionRequest executed by the controller (simulated here), so the
	// worker export carries no message.
	_, fw, r, _, _ := exportHarnessWithCommit(t, true)

	req := httptest.NewRequest(http.MethodGet,
		"/namespaces/default/jobs/test-job/export?message=wip", nil)
	req = req.WithContext(context.WithValue(req.Context(), authmiddleware.UserInfoKey,
		&authmiddleware.UserInfo{Username: "svc"}))
	req.Header.Set("Authorization", "Bearer token-123")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for a bearer caller without CSRF header, got %d: %s", w.Code, w.Body.String())
	}
	if reqs := fw.Requests(); len(reqs) == 0 || reqs[len(reqs)-1].Query.Get("message") != "" {
		t.Fatalf("expected no message forwarded to worker (commit goes through the action queue), got %+v", reqs)
	}
}

func TestJobExportWithCommitMessageAnswers503WhenControllerIsSlow(t *testing.T) {
	// When the controller has not executed the commit the export recorded
	// within exportResultWait, the worktree is still dirty and there is no
	// archive to serve. A download endpoint must never answer a success status
	// without the file, so the operator answers 503 with Retry-After and a
	// plain message, and makes no worker call at all.
	cl, fw, r, _, _ := exportTestHarness(t, true, nil)
	restore := setExportResultWait(200 * time.Millisecond)
	t.Cleanup(restore)

	req := httptest.NewRequest(http.MethodGet,
		"/namespaces/default/jobs/test-job/export?message=wip", nil)
	req = req.WithContext(context.WithValue(req.Context(), authmiddleware.UserInfoKey,
		&authmiddleware.UserInfo{Username: "alice"}))
	req.Header.Set(oidc.RefreshHeader, "kubeadp")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 for a still-queued commit, got %d: %s", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Retry-After"); got == "" {
		t.Fatalf("expected a Retry-After header, got none (headers %+v)", w.Header())
	}
	body := w.Body.String()
	if !strings.Contains(body, "queued") || !strings.Contains(body, "Try again") {
		t.Fatalf("expected a plain queued/retry message in the body, got %s", body)
	}
	if reqs := fw.Requests(); len(reqs) != 0 {
		t.Fatalf("expected no worker call for a queued export, got %+v", reqs)
	}
	var got kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "test-job"}, &got); err != nil {
		t.Fatalf("re-read job: %v", err)
	}
	if len(got.Spec.ActionRequests) != 1 || got.Spec.ActionRequests[0].Type != "commit" || got.Spec.ActionRequests[0].Prompt != "wip" {
		t.Fatalf("expected a recorded commit action request, got %+v", got.Spec.ActionRequests)
	}
}

func TestJobExportWithPendingCommitDoesNotRecordSecond(t *testing.T) {
	// A retry of an export whose first commit is still pending must wait for
	// that commit instead of appending a second one: once the first commit
	// runs, the worktree is clean and a second commit would fail, aborting the
	// download. No controller simulation here: the commit request stays
	// pending, and a separate goroutine plays the controller a moment later.
	cl, fw, r, _, _ := exportTestHarness(t, true, nil)
	restore := setExportResultWait(3 * time.Second)
	t.Cleanup(restore)

	newReq := func() *http.Request {
		req := httptest.NewRequest(http.MethodGet,
			"/namespaces/default/jobs/test-job/export?message=wip", nil)
		req = req.WithContext(context.WithValue(req.Context(), authmiddleware.UserInfoKey,
			&authmiddleware.UserInfo{Username: "alice"}))
		req.Header.Set(oidc.RefreshHeader, "kubeadp")
		return req
	}

	// First export: records the commit request, but with a short export wait
	// and no controller running it answers 503 and leaves the request pending.
	setExportResultWait(150 * time.Millisecond)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, newReq())
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("first export: expected 503 for a still-queued commit, got %d: %s", w.Code, w.Body.String())
	}
	setExportResultWait(3 * time.Second)

	// The controller now runs the pending commit a moment later. The retry
	// below starts before it is recorded, so it must find the pending commit
	// request and wait for it instead of appending a second one.
	commitDone := make(chan struct{})
	go func() {
		defer close(commitDone)
		time.Sleep(300 * time.Millisecond)
		fw.SetCommit("job-1", "cafe123")
		var j kubeadpv1alpha1.Job
		if err := cl.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "test-job"}, &j); err != nil {
			return
		}
		for _, ar := range j.Spec.ActionRequests {
			if ar.Type == "commit" {
				j.Status.Actions = append(j.Status.Actions, kubeadpv1alpha1.JobAction{ID: ar.ID, Type: "commit", By: ar.By, Result: "committed"})
			}
		}
		if j.Status.Worker == nil {
			j.Status.Worker = &kubeadpv1alpha1.WorkerJobStatus{}
		}
		j.Status.Worker.Commit = "cafe123"
		_ = cl.Status().Update(context.Background(), &j)
	}()

	// Retry while the first commit is still pending: it waits for it (the
	// export wait is 3s again) and streams the now-clean worktree.
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, newReq())
	if w2.Code != http.StatusOK {
		t.Fatalf("retry: expected 200 after the commit landed, got %d: %s", w2.Code, w2.Body.String())
	}
	gzr, err := gzip.NewReader(w2.Body)
	if err != nil {
		t.Fatalf("retry: expected a gzipped body, got %q: %v", w2.Body.String(), err)
	}
	if _, err := io.Copy(io.Discard, gzr); err != nil {
		t.Fatalf("retry: reading body: %v", err)
	}

	var got kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "test-job"}, &got); err != nil {
		t.Fatalf("re-read job: %v", err)
	}
	commitRequests := 0
	for _, ar := range got.Spec.ActionRequests {
		if ar.Type == "commit" {
			commitRequests++
		}
	}
	if commitRequests != 1 {
		t.Fatalf("expected exactly one recorded commit action request after the retry, got %d: %+v", commitRequests, got.Spec.ActionRequests)
	}
}

func TestJobExportWithCommitMessageRefusedByWorker(t *testing.T) {
	// When the controller's commit execution fails, the export must surface the
	// worker's error (mapped to a 4xx) and stream nothing: the worktree is still
	// uncommitted, so there is nothing valid to export.
	cl, fw, r, _, _ := exportTestHarness(t, true,
		exportCommitErrorSimulate("kubeadp api error (status 400, code export_uncommitted): nothing to commit"))
	restore := setExportResultWait(3 * time.Second)
	t.Cleanup(restore)

	req := httptest.NewRequest(http.MethodGet,
		"/namespaces/default/jobs/test-job/export?message=wip", nil)
	req = req.WithContext(context.WithValue(req.Context(), authmiddleware.UserInfoKey,
		&authmiddleware.UserInfo{Username: "alice"}))
	req.Header.Set(oidc.RefreshHeader, "kubeadp")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for a refused commit, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "export_uncommitted") {
		t.Fatalf("expected export_uncommitted in body, got %s", w.Body.String())
	}
	if reqs := fw.Requests(); len(reqs) != 0 {
		t.Fatalf("expected no worker call for a refused-commit export, got %+v", reqs)
	}
	var got kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), client.ObjectKey{Namespace: "default", Name: "test-job"}, &got); err != nil {
		t.Fatalf("re-read job: %v", err)
	}
	if len(got.Status.Actions) != 1 || got.Status.Actions[0].Type != "commit" || got.Status.Actions[0].Error == "" {
		t.Fatalf("expected a recorded failed commit action, got %+v", got.Status.Actions)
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

// actionErrorStatus maps a recorded action error text to the HTTP status the action
// fails with. The table uses the real worker API error texts so that changes to that
// wording or to the mapping are caught.
func TestActionErrorStatus(t *testing.T) {
	tests := []struct {
		name    string
		errText string
		want    int
	}{
		{
			name:    "not found",
			errText: "kubeadp api error (status 404, code session_not_found): the session does not exist",
			want:    http.StatusNotFound,
		},
		{
			name:    "already completed retry maps to conflict",
			errText: "kubeadp api error (status 400, code retry_already_completed): job has already completed successfully",
			want:    http.StatusConflict,
		},
		{
			name:    "conflict",
			errText: "kubeadp api error (status 409, code conflict): the job is already running",
			want:    http.StatusConflict,
		},
		{
			name:    "invalid request",
			errText: "kubeadp api error (status 400, code invalid_body): bad request body",
			want:    http.StatusBadRequest,
		},
		{
			name:    "validation",
			errText: "kubeadp api error (status 400, code validation_failed): validation failed",
			want:    http.StatusBadRequest,
		},
		{
			name:    "controller generated message defaults to conflict",
			errText: "the referenced Agent no longer exists",
			want:    http.StatusConflict,
		},
		{
			name:    "cancelled",
			errText: "cancelled: the Job is stopped",
			want:    http.StatusConflict,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := actionErrorStatus(tt.errText); got != tt.want {
				t.Errorf("actionErrorStatus(%q) = %d, want %d", tt.errText, got, tt.want)
			}
		})
	}
}
