// Copyright Contributors to the kubeadp project

package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"
	authv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	kubetesting "k8s.io/client-go/testing"
	ctrlfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/controller"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// newTestReadHandler builds a read handler: the list reader is a cache model,
// the api reader is the raw fake client. It returns the handler, its router,
// the audit handler, and the token-review reactor counter.
func newTestReadHandler(t *testing.T, reactors testMessagesReactors, objs ...runtime.Object) (*A2AReadHandler, *chi.Mux, *A2AAuditHandler, *atomic.Int64) {
	t.Helper()

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add scheme: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add scheme: %v", err)
	}
	base := ctrlfake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objs...).Build()
	cache := newCachedReader(base)
	counted := &countingClient{Client: base, gets: &atomic.Int64{}}

	trCalls := &atomic.Int64{}
	cs := fake.NewSimpleClientset()
	cs.PrependReactor("create", "tokenreviews", func(action kubetesting.Action) (bool, runtime.Object, error) {
		trCalls.Add(1)
		tr := action.(kubetesting.CreateAction).GetObject().(*authv1.TokenReview).DeepCopy()
		extra := map[string]authv1.ExtraValue{}
		if reactors.meshPodName != "" {
			extra["authentication.kubernetes.io/pod-name"] = authv1.ExtraValue{reactors.meshPodName}
		}
		if reactors.meshPodUID != "" {
			extra["authentication.kubernetes.io/pod-uid"] = authv1.ExtraValue{reactors.meshPodUID}
		}
		tr.Status = authv1.TokenReviewStatus{
			Authenticated: reactors.meshAuthed,
			User:          authv1.UserInfo{Username: reactors.meshUsername, Extra: extra},
			Audiences:     reactors.meshAudiences,
		}
		return true, tr, nil
	})

	store := a2a.NewBundleStore()
	audit := NewA2AAuditHandler(counted, cs, authmiddleware.AuthConfig{Enabled: true, AllowAnonymous: false})
	h := NewA2AReadHandler(cache, counted, "cluster.local", store, audit)

	r := chi.NewRouter()
	r.Post("/api/v1/a2a/v1/read", h.PostRead)
	return h, r, audit, trCalls
}

// readObjects returns a source agent (with pod and running job), a target agent// on a reader worker, a target job and an allow-everything policy that permits
// sending, reading and replying. Both agents point at the reader worker URL.
func readObjects(t *testing.T, readerURL string) []runtime.Object {
	return []runtime.Object{
		&kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "src", Namespace: "ns-a"},
			Spec: kubeadpv1alpha1.AgentSpec{
				Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
				TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team-a"},
			},
			Status: kubeadpv1alpha1.AgentStatus{URL: readerURL, ServiceName: "src"},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "src-pod",
				Namespace: "ns-a",
				UID:       "src-pod-uid",
				Labels:    map[string]string{"kubeadp.io/agent": "src"},
			},
		},
		&kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: "src-job", Namespace: "ns-a"},
			Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "src"}},
			Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "src-job-id"},
		},
		&kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "dst", Namespace: "ns-b"},
			Spec: kubeadpv1alpha1.AgentSpec{
				Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
				TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team-b"},
			},
			Status: kubeadpv1alpha1.AgentStatus{URL: readerURL, ServiceName: "dst"},
		},
		&kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: "dst-job", Namespace: "ns-b"},
			Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "dst"}},
			Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "dst-job-id"},
		},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: controller.KubeadpSecretNameFor(agentPtr("src")), Namespace: "ns-a"},
			Data:       map[string][]byte{controller.KubeadpAPITokenKey: []byte("src-token")},
		},
		&corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: controller.KubeadpSecretNameFor(agentPtr("dst")), Namespace: "ns-b"},
			Data:       map[string][]byte{controller.KubeadpAPITokenKey: []byte("dst-token")},
		},
		&kubeadpv1alpha1.A2APolicy{
			ObjectMeta: metav1.ObjectMeta{Name: "allow-all", Namespace: "ns-a"},
			Spec: kubeadpv1alpha1.A2APolicySpec{
				Rules: []kubeadpv1alpha1.A2APolicyRule{
					{
						Name:   "allow-read",
						Effect: kubeadpv1alpha1.A2APolicyEffectAllow,
						From:   &kubeadpv1alpha1.A2APrincipalSelector{Team: "team-a"},
						To:     &kubeadpv1alpha1.A2APrincipalSelector{Team: "team-b"},
						Actions: []kubeadpv1alpha1.A2APolicyAction{
							kubeadpv1alpha1.A2APolicyAction("read-task"),
						},
					},
				},
			},
		},
	}
}

// newReaderServer returns an httptest server that serves job worktree reads
// (files, cat, archive) for the reader worker. When refusePath is non-empty the
// files/cat routes answer a path_escape error for that path.
func newReaderServer(t *testing.T, refusePath string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case strings.HasPrefix(path, "/api/v1/jobs/") && strings.HasSuffix(path, "/files"):
			if refusePath != "" && r.URL.Query().Get("path") == refusePath {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "path_escape", "message": "the path escapes the worktree"}})
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"path":    ".",
				"entries": []map[string]any{{"name": "README.md", "type": "f", "size": 12}},
			}})
		case strings.HasPrefix(path, "/api/v1/jobs/") && strings.HasSuffix(path, "/cat"):
			if refusePath != "" && r.URL.Query().Get("path") == refusePath {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "path_escape", "message": "the path escapes the worktree"}})
				return
			}
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"path": ".", "content": "hello"}})
		case strings.HasPrefix(path, "/api/v1/jobs/") && strings.HasSuffix(path, "/archive"):
			w.Header().Set("Content-Type", "application/x-tar")
			w.Header().Set("x-archive-masked", "secret.txt")
			w.Write([]byte("tar-bytes"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// doRead performs a POST to the read endpoint with the given body.
func doRead(t *testing.T, router *chi.Mux, body string, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/a2a/v1/read", strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	return rr
}

func readBody(fromKind, fromName, targetNS, targetAgent, targetKind, targetName, operation, path string) string {
	if path == "" {
		return fmt.Sprintf(`{
			"from": {"kind": %q, "name": %q},
			"target": {"namespace": %q, "agent": %q, "kind": %q, "name": %q},
			"operation": %q
		}`, fromKind, fromName, targetNS, targetAgent, targetKind, targetName, operation)
	}
	return fmt.Sprintf(`{
		"from": {"kind": %q, "name": %q},
		"target": {"namespace": %q, "agent": %q, "kind": %q, "name": %q},
		"operation": %q,
		"path": %q
	}`, fromKind, fromName, targetNS, targetAgent, targetKind, targetName, operation, path)
}

func readReactors() testMessagesReactors {
	return testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src-pod",
		meshPodUID:    "src-pod-uid",
	}
}

func TestPostRead_OwnWorktreeNoRule(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	reader := newReaderServer(t, "")
	_, router, _, _ := newTestReadHandler(t, readReactors(), readObjects(t, reader.URL)...)

	// A run reads its own worktree: no policy rule is required. The source and
	// target resolve to the same principal.
	rr := doRead(t, router, readBody("job", "src-job", "ns-a", "src", "job", "src-job", "files", ""), meshToken())
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var resp types.A2AReadResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	content, ok := resp.Content.(map[string]any)
	if !ok {
		t.Fatalf("unexpected content: %v", resp.Content)
	}
	entries, ok := content["entries"].([]any)
	if !ok || len(entries) != 1 {
		t.Fatalf("unexpected content: %v", content)
	}
}

func TestPostRead_AllowCrossAgent(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	reader := newReaderServer(t, "")
	_, router, _, _ := newTestReadHandler(t, readReactors(), readObjects(t, reader.URL)...)

	// Cross-agent read allowed by the allow read-task rule on team-a -> team-b.
	rr := doRead(t, router, readBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "files", ""), meshToken())
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var resp types.A2AReadResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if _, ok := resp.Content.(map[string]any); !ok {
		t.Fatalf("unexpected content: %v", resp.Content)
	}
}

func TestPostRead_CatAndFetch(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	reader := newReaderServer(t, "")
	_, router, _, _ := newTestReadHandler(t, readReactors(), readObjects(t, reader.URL)...)

	rr := doRead(t, router, readBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "cat", "README.md"), meshToken())
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 for cat, got %d: %s", rr.Code, rr.Body.String())
	}
	var catResp types.A2AReadResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &catResp); err != nil {
		t.Fatalf("decode cat: %v", err)
	}

	rr = doRead(t, router, readBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "fetch", ""), meshToken())
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 for fetch, got %d: %s", rr.Code, rr.Body.String())
	}
	var fetchResp types.A2AReadResponse
	if err := json.Unmarshal(rr.Body.Bytes(), &fetchResp); err != nil {
		t.Fatalf("decode fetch: %v", err)
	}
	content, ok := fetchResp.Content.(map[string]any)
	if !ok {
		t.Fatalf("unexpected fetch content: %v", fetchResp.Content)
	}
	if content["archive"] != "dGFyLWJ5dGVz" {
		t.Fatalf("unexpected archive base64: %v", content["archive"])
	}
}

func TestPostRead_DenyByPolicy(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	reader := newReaderServer(t, "")
	objs := readObjects(t, reader.URL)
	// Replace the allow rule with a rule for send only (no read-task).
	objs = append(objs[:len(objs)-1], &kubeadpv1alpha1.A2APolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "allow-send", Namespace: "ns-a"},
		Spec: kubeadpv1alpha1.A2APolicySpec{
			Rules: []kubeadpv1alpha1.A2APolicyRule{
				{
					Name:   "allow-send",
					Effect: kubeadpv1alpha1.A2APolicyEffectAllow,
					From:   &kubeadpv1alpha1.A2APrincipalSelector{Team: "team-a"},
					To:     &kubeadpv1alpha1.A2APrincipalSelector{Team: "team-b"},
					Actions: []kubeadpv1alpha1.A2APolicyAction{
						kubeadpv1alpha1.A2APolicyAction("send"),
					},
				},
			},
		},
	})
	_, router, _, _ := newTestReadHandler(t, readReactors(), objs...)

	rr := doRead(t, router, readBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "files", ""), meshToken())
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "policy_denied") {
		t.Fatalf("expected policy_denied, got: %s", rr.Body.String())
	}
}

func TestPostRead_UnknownJob(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	reader := newReaderServer(t, "")
	_, router, _, _ := newTestReadHandler(t, readReactors(), readObjects(t, reader.URL)...)

	rr := doRead(t, router, readBody("job", "src-job", "ns-b", "dst", "job", "missing-job", "files", ""), meshToken())
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "unknown_target") {
		t.Fatalf("expected unknown_target, got: %s", rr.Body.String())
	}
}

func TestPostRead_RefusedByWorker(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	// The worker refuses a path escape; the handler keeps the worker's code.
	reader := newReaderServer(t, "../escape")
	_, router, _, _ := newTestReadHandler(t, readReactors(), readObjects(t, reader.URL)...)

	rr := doRead(t, router, readBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "cat", "../escape"), meshToken())
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "path_escape") {
		t.Fatalf("expected path_escape code, got: %s", rr.Body.String())
	}
}

func TestPostRead_ForbiddenSender(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	reader := newReaderServer(t, "")
	reactors := readReactors()
	reactors.meshAuthed = false
	reactors.meshUsername = ""
	reactors.meshPodName = ""
	reactors.meshPodUID = ""
	_, router, _, _ := newTestReadHandler(t, reactors, readObjects(t, reader.URL)...)

	rr := doRead(t, router, readBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "files", ""), meshToken())
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "a valid agent token is required") {
		t.Fatalf("unexpected body: %s", rr.Body.String())
	}
}
