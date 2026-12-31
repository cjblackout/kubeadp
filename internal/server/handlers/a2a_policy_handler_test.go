// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-logr/logr"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/logging"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
)

// countingSink is a logr sink that counts lines whose message is one of the
// given messages (at any level) and discards the rest, so a test can assert
// on how often a line is logged.
type countingSink struct {
	counts map[string]*atomic.Int64
}

func (h *countingSink) Init(logr.RuntimeInfo) {}
func (h *countingSink) Enabled(int) bool      { return true }
func (h *countingSink) Info(level int, msg string, _ ...any) {
	if c, ok := h.counts[msg]; ok {
		c.Add(1)
	}
}
func (h *countingSink) Error(error, string, ...any)    {}
func (h *countingSink) WithValues(...any) logr.LogSink { return h }
func (h *countingSink) WithName(string) logr.LogSink   { return h }

// useCountingLog installs a logger that counts the named messages and
// restores the previous logger on cleanup.
func useCountingLog(t *testing.T, counts map[string]*atomic.Int64) {
	t.Helper()
	old := logging.Base()
	t.Cleanup(func() { logging.SetBase(old) })
	logging.SetBase(logr.New(&countingSink{counts: counts}))
}

// agentWithUnknownTeam returns an Agent whose teamRef names a team that does not
// exist, so the compiled bundle carries a compile problem.
func agentWithUnknownTeam(ns, name, team string) *kubeadpv1alpha1.Agent {
	return &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec: kubeadpv1alpha1.AgentSpec{
			Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
			TeamRef: &kubeadpv1alpha1.TeamReference{Name: team},
		},
	}
}

// newTestPolicyHandler builds a policy handler whose auth is disabled (no token
// needed) and whose bundle is compiled from the given reader. It returns the
// router and the handler (so a test can drive the handler's clock).
func newTestPolicyHandler(t *testing.T, reader client.Reader, store *a2a.BundleStore) (*chi.Mux, *A2APolicyHandler) {
	t.Helper()
	k8sClient := ctrlfake.NewClientBuilder().WithScheme(newTestScheme()).Build()
	clientset := k8sfake.NewSimpleClientset()
	h := NewA2APolicyHandler(reader, k8sClient, clientset, authmiddleware.AuthConfig{Enabled: false}, store)
	r := chi.NewRouter()
	r.Get("/api/v1/a2a/v1/policy", h.GetPolicy)
	return r, h
}

func doGetPolicy(t *testing.T, router *chi.Mux, path string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)
	return w
}

// TestA2APolicyHandler_ServesStampedBody verifies the endpoint answers 200 with
// the stamped bundle, 304 for the current revision, and the correct headers.
func TestA2APolicyHandler_ServesStampedBody(t *testing.T) {
	reader := ctrlfake.NewClientBuilder().WithScheme(newTestScheme()).
		WithObjects(agentWithUnknownTeam("ns", "a", "team")).Build()
	router, _ := newTestPolicyHandler(t, reader, a2a.NewBundleStore())

	w := doGetPolicy(t, router, "/api/v1/a2a/v1/policy")
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json", ct)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
	raw, _ := io.ReadAll(w.Body)
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		t.Fatalf("served body must end with a newline, got %q", string(raw))
	}
	var pb a2a.PolicyBundle
	if err := json.Unmarshal(raw, &pb); err != nil {
		t.Fatalf("served body is not valid JSON: %v", err)
	}
	if pb.SHA256 == "" {
		t.Fatal("served bundle must carry its sha256 content hash")
	}

	// The current revision answers 304 with an empty body.
	w = doGetPolicy(t, router, fmt.Sprintf("/api/v1/a2a/v1/policy?since=%d", pb.Revision))
	if w.Code != http.StatusNotModified {
		t.Fatalf("since=current status = %d, want 304", w.Code)
	}
	if w.Body.Len() != 0 {
		t.Fatalf("304 must have an empty body, got %q", w.Body.String())
	}
}

// TestA2APolicyHandler_LogsProblemsOnceUntilChanged verifies a compile problem
// is logged once and stays logged until it changes: repeated requests and
// unchanged bundle revisions do not repeat it, a different problem logs once
// more, and a problem that disappears from the bundle closes its episode with
// a closing line.
func TestA2APolicyHandler_LogsProblemsOnceUntilChanged(t *testing.T) {
	var warns, closings atomic.Int64
	useCountingLog(t, map[string]*atomic.Int64{
		"a2a policy compile problem":                &warns,
		"failure ended: a2a policy compile problem": &closings,
	})

	// Unique names: the repetition control is process-wide and keyed by the
	// problem text, which names the object.
	base := ctrlfake.NewClientBuilder().WithScheme(newTestScheme()).
		WithObjects(agentWithUnknownTeam("log-ns", "log-a", "log-team")).Build()
	store := a2a.NewBundleStore()
	router, h := newTestPolicyHandler(t, base, store)

	// Drive the handler's clock so a rebuild (and a new revision) is forced by
	// advancing past the one-second rebuild interval, not by sleeping.
	now := time.Unix(1_700_000_000, 0)
	h.nowFunc = func() time.Time { return now }

	// Three requests of one revision log the problem once, not per request.
	for i := 0; i < 3; i++ {
		w := doGetPolicy(t, router, "/api/v1/a2a/v1/policy")
		if w.Code != http.StatusOK {
			t.Fatalf("request %d status = %d, want 200", i, w.Code)
		}
	}
	if got := warns.Load(); got != 1 {
		t.Fatalf("problem logged %d times for three requests, want 1", got)
	}

	// An unchanged problem in a new revision does not repeat the line.
	store.MarkDirty()
	now = now.Add(2 * time.Second)
	w := doGetPolicy(t, router, "/api/v1/a2a/v1/policy")
	if w.Code != http.StatusOK {
		t.Fatalf("post-change status = %d, want 200", w.Code)
	}
	if got := warns.Load(); got != 1 {
		t.Fatalf("unchanged problem logged %d times across revisions, want 1", got)
	}

	// A different problem logs once more.
	if err := base.Create(context.Background(), agentWithUnknownTeam("log-ns", "log-b", "log-team2")); err != nil {
		t.Fatal(err)
	}
	store.MarkDirty()
	now = now.Add(2 * time.Second)
	w = doGetPolicy(t, router, "/api/v1/a2a/v1/policy")
	if w.Code != http.StatusOK {
		t.Fatalf("second problem status = %d, want 200", w.Code)
	}
	if got := warns.Load(); got != 2 {
		t.Fatalf("two problems logged %d times, want 2", got)
	}

	// Both problems disappear: each episode closes with one line, without
	// repeating the warn.
	if err := base.Delete(context.Background(), agentWithUnknownTeam("log-ns", "log-a", "log-team")); err != nil {
		t.Fatal(err)
	}
	if err := base.Delete(context.Background(), agentWithUnknownTeam("log-ns", "log-b", "log-team2")); err != nil {
		t.Fatal(err)
	}
	store.MarkDirty()
	now = now.Add(2 * time.Second)
	w = doGetPolicy(t, router, "/api/v1/a2a/v1/policy")
	if w.Code != http.StatusOK {
		t.Fatalf("clean bundle status = %d, want 200", w.Code)
	}
	if got := warns.Load(); got != 2 {
		t.Fatalf("warns after the problems disappeared = %d, want 2", got)
	}
	if got := closings.Load(); got != 2 {
		t.Fatalf("closing lines = %d, want 2", got)
	}
}

// abortingReader makes every List fail with context.Canceled, modelling a request
// the caller aborted mid-flight.
type abortingReader struct{}

func (abortingReader) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return context.Canceled
}
func (abortingReader) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return context.Canceled
}

// TestA2APolicyHandler_CallerAbortIsNotAnError verifies a request aborted by the
// caller (context canceled) is not answered 500 and writes no body.
func TestA2APolicyHandler_CallerAbortIsNotAnError(t *testing.T) {
	router, _ := newTestPolicyHandler(t, abortingReader{}, a2a.NewBundleStore())
	w := doGetPolicy(t, router, "/api/v1/a2a/v1/policy")
	if w.Code == http.StatusInternalServerError {
		t.Fatalf("an aborted request must not be answered 500, got body %q", w.Body.String())
	}
	if w.Body.Len() != 0 {
		t.Fatalf("an aborted request must write no body, got %q", strings.TrimSpace(w.Body.String()))
	}
}
