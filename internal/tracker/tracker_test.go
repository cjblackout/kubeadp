// Copyright Contributors to the kubeadp project

package tracker

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

type fakeVikunjaServer struct {
	mu            sync.Mutex
	server        *httptest.Server
	tasks         map[int64]vikunjaTask
	labels        map[string]int64
	nextLabelID   int64
	comments      []recordedComment
	failComments  bool
	labelStatus   int // non-zero forces HTTP status on label PUT/DELETE
	commentStatus int // non-zero forces HTTP status on comment PUT
}

type recordedComment struct {
	TaskID string
	Body   string
	Token  string
}

func newFakeVikunjaServer(t *testing.T) *fakeVikunjaServer {
	t.Helper()
	f := &fakeVikunjaServer{
		tasks:       make(map[int64]vikunjaTask),
		labels:      make(map[string]int64),
		nextLabelID: 1,
	}
	f.server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.server.Close)
	return f
}

func (f *fakeVikunjaServer) handle(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()

	auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	path := r.URL.Path

	if strings.HasPrefix(path, "/api/v1/tasks/") {
		rest := strings.TrimPrefix(path, "/api/v1/tasks/")
		parts := strings.Split(rest, "/")
		var taskID int64
		for _, ch := range parts[0] {
			if ch < '0' || ch > '9' {
				http.NotFound(w, r)
				return
			}
			taskID = taskID*10 + int64(ch-'0')
		}
		if len(parts) == 1 && r.Method == http.MethodGet {
			if f.labelStatus != 0 {
				http.Error(w, "label error", f.labelStatus)
				return
			}
			task, ok := f.tasks[taskID]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(task)
			return
		}
		if len(parts) == 2 && parts[1] == "comments" && r.Method == http.MethodPut {
			if f.commentStatus != 0 {
				http.Error(w, "comment error", f.commentStatus)
				return
			}
			if f.failComments {
				http.Error(w, "tracker down", http.StatusServiceUnavailable)
				return
			}
			var body struct {
				Comment string `json:"comment"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			f.comments = append(f.comments, recordedComment{TaskID: parts[0], Body: body.Comment, Token: auth})
			w.WriteHeader(http.StatusCreated)
			return
		}
		if len(parts) == 2 && parts[1] == "labels" && r.Method == http.MethodPut {
			if f.labelStatus != 0 {
				http.Error(w, "label error", f.labelStatus)
				return
			}
			var body struct {
				LabelID int64 `json:"label_id"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			task := f.tasks[taskID]
			for title, id := range f.labels {
				if id == body.LabelID {
					task.Labels = append(task.Labels, vikunjaLabel{ID: id, Title: title})
					break
				}
			}
			f.tasks[taskID] = task
			w.WriteHeader(http.StatusCreated)
			return
		}
		if len(parts) == 3 && parts[1] == "labels" && r.Method == http.MethodDelete {
			if f.labelStatus != 0 {
				http.Error(w, "label error", f.labelStatus)
				return
			}
			var rmID int64
			for _, ch := range parts[2] {
				rmID = rmID*10 + int64(ch-'0')
			}
			task := f.tasks[taskID]
			kept := make([]vikunjaLabel, 0, len(task.Labels))
			for _, l := range task.Labels {
				if l.ID != rmID {
					kept = append(kept, l)
				}
			}
			task.Labels = kept
			f.tasks[taskID] = task
			w.WriteHeader(http.StatusOK)
			return
		}
	}

	if path == "/api/v1/labels" && r.Method == http.MethodGet {
		out := make([]vikunjaLabel, 0, len(f.labels))
		for title, id := range f.labels {
			out = append(out, vikunjaLabel{ID: id, Title: title})
		}
		_ = json.NewEncoder(w).Encode(out)
		return
	}
	if path == "/api/v1/labels" && r.Method == http.MethodPut {
		var body struct {
			Title string `json:"title"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		id := f.nextLabelID
		f.nextLabelID++
		f.labels[body.Title] = id
		_ = json.NewEncoder(w).Encode(vikunjaLabel{ID: id, Title: body.Title})
		return
	}

	http.NotFound(w, r)
}

func signBody(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}

func newTestScheme() *runtime.Scheme {
	s := runtime.NewScheme()
	_ = kubeadpv1alpha1.AddToScheme(s)
	return s
}

func newTestConfig(baseURL string) *Config {
	cfg := &Config{
		Tracker:           TrackerConfig{Type: "vikunja", URL: baseURL},
		AllowedAuthors:    []string{"alice"},
		Agents:            []AgentConfig{{User: "bot-worker", Namespace: "team-a", Agent: "worker-1", Project: "demo", Model: "m", TokenFile: "/unused", token: "tok-worker"}},
		Labels:            LabelsConfig{InProgress: "in-progress", Review: "review", Failed: "failed"},
		WebhookSecretFile: "/unused",
		webhookSecret:     "test-secret",
	}
	return cfg
}

func postWebhook(t *testing.T, handler http.Handler, secret string, payload []byte, sigOverride string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/webhook", bytes.NewReader(payload))
	if sigOverride != "" {
		req.Header.Set(VikunjaSignatureHeader, sigOverride)
	} else if secret != "" {
		req.Header.Set(VikunjaSignatureHeader, signBody(secret, payload))
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestParseConfigStrict(t *testing.T) {
	valid := []byte(`
tracker:
  type: vikunja
  url: https://tasks.example.com
allowedAuthors:
  - alice
agents:
  - user: bot-1
    namespace: default
    agent: worker
    model: m
    tokenFile: /etc/secrets/tok
webhookSecretFile: /etc/secrets/wh
`)
	if _, err := ParseConfig(valid, false); err != nil {
		t.Fatalf("expected valid config, got %v", err)
	}

	unknown := append(valid, []byte("extraField: nope\n")...)
	if _, err := ParseConfig(unknown, false); err == nil {
		t.Fatalf("expected error for unknown field")
	}

	badType := strings.ReplaceAll(string(valid), "vikunja", "jira")
	if _, err := ParseConfig([]byte(badType), false); err == nil {
		t.Fatalf("expected error for unsupported tracker type")
	}
}

func TestWebhookSignatureAndEvents(t *testing.T) {
	fv := newFakeVikunjaServer(t)
	cfg := newTestConfig(fv.server.URL)
	trk, err := NewVikunja(fv.server.URL, cfg.WebhookSecret(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	bridge := &Bridge{Client: fake.NewClientBuilder().WithScheme(newTestScheme()).Build(), Tracker: trk, Config: cfg}
	h := bridge.Handler()

	// Health/readiness are served only by the manager, not the webhook handler.
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on webhook handler /healthz, got %d", rec.Code)
	}

	// Bad signature -> 401
	rec = postWebhook(t, h, "", []byte(`{"event_name":"task.assignee.created"}`), "deadbeef")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad signature, got %d", rec.Code)
	}

	// Missing signature -> 401
	rec = postWebhook(t, h, "", []byte(`{"event_name":"task.assignee.created"}`), "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for missing signature, got %d", rec.Code)
	}

	// Unknown event -> 204
	unknownPayload := []byte(`{"event_name":"project.updated","data":{}}`)
	rec = postWebhook(t, h, "test-secret", unknownPayload, "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 for unknown event, got %d", rec.Code)
	}

	// Oversized body (> 1 MiB) -> 413
	big := bytes.Repeat([]byte("a"), MaxWebhookBodyBytes+10)
	rec = postWebhook(t, h, "test-secret", big, "")
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized body, got %d", rec.Code)
	}
}

func TestAssignmentAuthorBotFilterAndDuplicate(t *testing.T) {
	fv := newFakeVikunjaServer(t)
	fv.tasks[42] = vikunjaTask{ID: 42, Title: "Fix bug", Description: "<p>Check &amp; fix</p>"}

	cfg := newTestConfig(fv.server.URL)
	trk, err := NewVikunja(fv.server.URL, cfg.WebhookSecret(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	cl := fake.NewClientBuilder().WithScheme(newTestScheme()).Build()
	bridge := &Bridge{Client: cl, Tracker: trk, Config: cfg}
	h := bridge.Handler()

	// Disallowed author ignored
	payload := []byte(`{"event_name":"task.assignee.created","data":{"task":{"id":42},"doer":{"username":"mallory"},"assignee":{"username":"bot-worker"}}}`)
	if rec := postWebhook(t, h, "test-secret", payload, ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var list kubeadpv1alpha1.JobList
	if err := cl.List(context.Background(), &list, client.InNamespace("team-a")); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 0 {
		t.Fatalf("expected 0 jobs for disallowed author, got %d", len(list.Items))
	}

	// Bot author ignored (loop prevention)
	payload = []byte(`{"event_name":"task.assignee.created","data":{"task":{"id":42},"doer":{"username":"bot-worker"},"assignee":{"username":"bot-worker"}}}`)
	if rec := postWebhook(t, h, "test-secret", payload, ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if err := cl.List(context.Background(), &list, client.InNamespace("team-a")); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 0 {
		t.Fatalf("expected 0 jobs for bot author, got %d", len(list.Items))
	}

	// Allowed author creates Job once
	payload = []byte(`{"event_name":"task.assignee.created","data":{"task":{"id":42},"doer":{"username":"alice"},"assignee":{"username":"bot-worker"}}}`)
	if rec := postWebhook(t, h, "test-secret", payload, ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	// Duplicate webhook creates nothing twice
	if rec := postWebhook(t, h, "test-secret", payload, ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on duplicate, got %d", rec.Code)
	}

	if err := cl.List(context.Background(), &list, client.InNamespace("team-a")); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 1 {
		t.Fatalf("expected 1 job, got %d", len(list.Items))
	}
	job := list.Items[0]
	if job.Name != JobName("42", "worker-1") {
		t.Fatalf("unexpected job name %q", job.Name)
	}
	if job.Annotations[kubeadpv1alpha1.AnnotationTrackerTask] != "42" {
		t.Fatalf("missing tracker-task annotation")
	}
	if !strings.HasSuffix(job.Annotations[kubeadpv1alpha1.AnnotationTrackerURL], "/tasks/42") {
		t.Fatalf("unexpected tracker-url annotation %q", job.Annotations[kubeadpv1alpha1.AnnotationTrackerURL])
	}
	if job.Spec.Project != "demo" {
		t.Fatalf("expected project demo, got %q", job.Spec.Project)
	}
	if job.Spec.Description == nil || !strings.Contains(*job.Spec.Description, "Check & fix") || strings.Contains(*job.Spec.Description, "<p>") {
		t.Fatalf("expected plain text description, got %v", job.Spec.Description)
	}
}

func TestCommentMessageWhileRunningAndRetryWhenFinished(t *testing.T) {
	fv := newFakeVikunjaServer(t)
	cfg := newTestConfig(fv.server.URL)
	trk, err := NewVikunja(fv.server.URL, cfg.WebhookSecret(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        JobName("7", "worker-1"),
			Namespace:   "team-a",
			Annotations: map[string]string{kubeadpv1alpha1.AnnotationTrackerTask: "7"},
		},
		Spec:   kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "worker-1"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning},
	}
	cl := fake.NewClientBuilder().WithScheme(newTestScheme()).WithStatusSubresource(job).WithObjects(job).Build()
	bridge := &Bridge{Client: cl, Tracker: trk, Config: cfg}
	h := bridge.Handler()

	// Bot comment is dropped
	botComment := []byte(`{"event_name":"task.comment.created","data":{"task":{"id":7},"doer":{"username":"bot-worker"},"comment":{"id":99,"comment":"ignore me"}}}`)
	if rec := postWebhook(t, h, "test-secret", botComment, ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	// Comment while running -> message actionRequest (delivered once on duplicate)
	c1 := []byte(`{"event_name":"task.comment.created","data":{"task":{"id":7},"doer":{"username":"alice"},"comment":{"id":101,"comment":"Please add tests"}}}`)
	if rec := postWebhook(t, h, "test-secret", c1, ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if rec := postWebhook(t, h, "test-secret", c1, ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on duplicate, got %d", rec.Code)
	}

	var got kubeadpv1alpha1.Job
	key := types.NamespacedName{Namespace: "team-a", Name: job.Name}
	if err := cl.Get(context.Background(), key, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Spec.ActionRequests) != 1 {
		t.Fatalf("expected 1 actionRequest, got %d", len(got.Spec.ActionRequests))
	}
	if got.Spec.ActionRequests[0].Type != "message" || got.Spec.ActionRequests[0].ID != "tracker-comment-101" {
		t.Fatalf("unexpected actionRequest: %+v", got.Spec.ActionRequests[0])
	}

	// Mark finished -> next comment becomes retry
	got.Status.Phase = kubeadpv1alpha1.JobPhaseCompleted
	if err := cl.Status().Update(context.Background(), &got); err != nil {
		t.Fatal(err)
	}
	c2 := []byte(`{"event_name":"task.comment.created","data":{"task":{"id":7},"doer":{"username":"alice"},"comment":{"id":102,"comment":"Also update docs"}}}`)
	if rec := postWebhook(t, h, "test-secret", c2, ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if err := cl.Get(context.Background(), key, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Spec.ActionRequests) != 2 {
		t.Fatalf("expected 2 actionRequests, got %d", len(got.Spec.ActionRequests))
	}
	if got.Spec.ActionRequests[1].Type != "retry" || !strings.Contains(got.Spec.ActionRequests[1].Prompt, "Also update docs") {
		t.Fatalf("unexpected retry actionRequest: %+v", got.Spec.ActionRequests[1])
	}
}

func TestCommentLimitNotifiesOnceAndReturns200(t *testing.T) {
	fv := newFakeVikunjaServer(t)
	cfg := newTestConfig(fv.server.URL)
	trk, err := NewVikunja(fv.server.URL, cfg.WebhookSecret(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	reqs := make([]kubeadpv1alpha1.JobActionRequest, MaxActionRequests)
	for i := range reqs {
		reqs[i] = kubeadpv1alpha1.JobActionRequest{ID: fmt.Sprintf("existing-%d", i), Type: "message", Prompt: "msg"}
	}
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        JobName("8", "worker-1"),
			Namespace:   "team-a",
			Annotations: map[string]string{kubeadpv1alpha1.AnnotationTrackerTask: "8"},
		},
		Spec:   kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "worker-1"}, ActionRequests: reqs},
		Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning},
	}
	cl := fake.NewClientBuilder().WithScheme(newTestScheme()).WithStatusSubresource(job).WithObjects(job).Build()
	bridge := &Bridge{Client: cl, Tracker: trk, Config: cfg}
	h := bridge.Handler()

	c1 := []byte(`{"event_name":"task.comment.created","data":{"task":{"id":8},"doer":{"username":"alice"},"comment":{"id":201,"comment":"overflow 1"}}}`)
	c2 := []byte(`{"event_name":"task.comment.created","data":{"task":{"id":8},"doer":{"username":"alice"},"comment":{"id":202,"comment":"overflow 2"}}}`)
	if rec := postWebhook(t, h, "test-secret", c1, ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on full actionRequests, got %d", rec.Code)
	}
	if rec := postWebhook(t, h, "test-secret", c2, ""); rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on second full actionRequests, got %d", rec.Code)
	}

	fv.mu.Lock()
	defer fv.mu.Unlock()
	if len(fv.comments) != 1 || !strings.Contains(fv.comments[0].Body, "no more messages") {
		t.Fatalf("expected exactly 1 limit notice comment, got %+v", fv.comments)
	}
}

func TestJobReporterWriteBackLabelFirstNoDoubleReportAndTrackerDown(t *testing.T) {
	fv := newFakeVikunjaServer(t)
	fv.tasks[55] = vikunjaTask{ID: 55, Title: "Deploy"}
	cfg := newTestConfig(fv.server.URL)
	trk, err := NewVikunja(fv.server.URL, cfg.WebhookSecret(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        JobName("55", "worker-1"),
			Namespace:   "team-a",
			Annotations: map[string]string{kubeadpv1alpha1.AnnotationTrackerTask: "55"},
		},
		Spec:   kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "worker-1"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning},
	}
	cl := fake.NewClientBuilder().WithScheme(newTestScheme()).WithStatusSubresource(job).WithObjects(job).Build()
	reporter := &JobReporter{Client: cl, Tracker: trk, Config: cfg}
	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "team-a", Name: job.Name}}

	// Failing label (500) must return error BEFORE posting any comment.
	fv.mu.Lock()
	fv.labelStatus = http.StatusInternalServerError
	fv.mu.Unlock()
	if _, err := reporter.Reconcile(context.Background(), req); err == nil {
		t.Fatalf("expected error on label 500")
	}
	fv.mu.Lock()
	if len(fv.comments) != 0 {
		t.Fatalf("expected 0 comments when label fails with 500, got %d", len(fv.comments))
	}
	fv.labelStatus = 0
	fv.mu.Unlock()

	// Running -> label + comment
	if _, err := reporter.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile running: %v", err)
	}
	// Re-reconcile (restart) -> no duplicate comment
	if _, err := reporter.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile running repeat: %v", err)
	}
	fv.mu.Lock()
	if len(fv.comments) != 1 || fv.comments[0].Token != "tok-worker" {
		t.Fatalf("expected 1 comment with agent token, got %+v", fv.comments)
	}
	if len(fv.tasks[55].Labels) != 1 || fv.tasks[55].Labels[0].Title != "in-progress" {
		t.Fatalf("expected in-progress label, got %+v", fv.tasks[55].Labels)
	}
	fv.mu.Unlock()

	// Completed with oversized report (> 4 KiB) -> truncated comment + review label
	var got kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), req.NamespacedName, &got); err != nil {
		t.Fatal(err)
	}
	got.Status.Phase = kubeadpv1alpha1.JobPhaseCompleted
	got.Status.Worker = &kubeadpv1alpha1.WorkerJobStatus{Result: strings.Repeat("x", MaxReportBytes+500)}
	if err := cl.Status().Update(context.Background(), &got); err != nil {
		t.Fatal(err)
	}
	if _, err := reporter.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile completed: %v", err)
	}

	fv.mu.Lock()
	if len(fv.comments) != 2 {
		t.Fatalf("expected 2 comments, got %d", len(fv.comments))
	}
	reportPart := strings.SplitN(fv.comments[1].Body, "\n\n", 2)[1]
	if len(reportPart) != MaxReportBytes {
		t.Fatalf("expected report truncated to %d bytes, got %d", MaxReportBytes, len(reportPart))
	}
	if len(fv.tasks[55].Labels) != 1 || fv.tasks[55].Labels[0].Title != "review" {
		t.Fatalf("expected label swapped to review, got %+v", fv.tasks[55].Labels)
	}
	fv.mu.Unlock()

	// Tracker down returns error for retry backoff without updating annotation
	if err := cl.Get(context.Background(), req.NamespacedName, &got); err != nil {
		t.Fatal(err)
	}
	got.Status.Phase = kubeadpv1alpha1.JobPhaseFailed
	if err := cl.Status().Update(context.Background(), &got); err != nil {
		t.Fatal(err)
	}
	fv.mu.Lock()
	fv.failComments = true
	fv.mu.Unlock()

	if _, err := reporter.Reconcile(context.Background(), req); err == nil {
		t.Fatalf("expected error when tracker is down")
	}
	if err := cl.Get(context.Background(), req.NamespacedName, &got); err != nil {
		t.Fatal(err)
	}
	if got.Annotations[kubeadpv1alpha1.AnnotationTrackerReported] != "Completed" {
		t.Fatalf("expected reported annotation to remain Completed after tracker failure, got %q", got.Annotations[kubeadpv1alpha1.AnnotationTrackerReported])
	}
}

func TestJobReporterLabel403AndTask404(t *testing.T) {
	fv := newFakeVikunjaServer(t)
	fv.tasks[60] = vikunjaTask{ID: 60, Title: "Forbidden label"}
	cfg := newTestConfig(fv.server.URL)
	trk, err := NewVikunja(fv.server.URL, cfg.WebhookSecret(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}

	job403 := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        JobName("60", "worker-1"),
			Namespace:   "team-a",
			Annotations: map[string]string{kubeadpv1alpha1.AnnotationTrackerTask: "60"},
		},
		Spec:   kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "worker-1"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning},
	}
	job404 := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        JobName("61", "worker-1"),
			Namespace:   "team-a",
			Annotations: map[string]string{kubeadpv1alpha1.AnnotationTrackerTask: "61"},
		},
		Spec:   kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "worker-1"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseCompleted},
	}
	cl := fake.NewClientBuilder().WithScheme(newTestScheme()).WithStatusSubresource(job403, job404).WithObjects(job403, job404).Build()
	reporter := &JobReporter{Client: cl, Tracker: trk, Config: cfg}

	// 403 on label must still post the comment and record the state.
	fv.mu.Lock()
	fv.labelStatus = http.StatusForbidden
	fv.mu.Unlock()
	if _, err := reporter.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job403)}); err != nil {
		t.Fatalf("expected nil error on label 403, got %v", err)
	}
	fv.mu.Lock()
	if len(fv.comments) != 1 || fv.comments[0].TaskID != "60" {
		t.Fatalf("expected comment posted despite label 403, got %+v", fv.comments)
	}
	fv.labelStatus = 0
	fv.mu.Unlock()

	// 404 on deleted task records state and stops without error.
	if _, err := reporter.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job404)}); err != nil {
		t.Fatalf("expected nil error on task 404, got %v", err)
	}
	var got kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), client.ObjectKeyFromObject(job404), &got); err != nil {
		t.Fatal(err)
	}
	if got.Annotations[kubeadpv1alpha1.AnnotationTrackerReported] != "Completed" {
		t.Fatalf("expected reported annotation set on 404, got %q", got.Annotations[kubeadpv1alpha1.AnnotationTrackerReported])
	}
}

func TestPlainTextHTMLTokenizer(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "plain text with comparison",
			in:   "check a < b and c > d",
			want: "check a < b and c > d",
		},
		{
			name: "entities",
			in:   "<p>Tom &amp; Jerry &lt;3</p>",
			want: "Tom & Jerry <3",
		},
		{
			name: "script and style dropped",
			in:   "<style>.a{color:red}</style><p>Hello</p><script>alert(1)</script><p>World</p>",
			want: "Hello\nWorld",
		},
		{
			name: "nested lists",
			in:   "<ul><li>One<ul><li>Sub A</li><li>Sub B</li></ul></li><li>Two</li></ul>",
			want: "- One\n  - Sub A\n  - Sub B\n- Two",
		},
		{
			name: "code block preserves whitespace",
			in:   "<p>Example:</p><pre><code>if a < b:\n    return 1</code></pre>",
			want: "Example:\nif a < b:\n    return 1",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := plainText(tc.in)
			if got != tc.want {
				t.Fatalf("plainText(%q):\n got: %q\nwant: %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestVikunjaRefusesCrossHostRedirect(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer other.Close()

	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/api/v1/tasks/1", http.StatusFound)
	}))
	defer origin.Close()

	trk, err := NewVikunja(origin.URL, "secret", 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := trk.GetTask(context.Background(), "tok", "1"); err == nil || !strings.Contains(err.Error(), "different host") {
		t.Fatalf("expected cross-host redirect error, got %v", err)
	}
}
