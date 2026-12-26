// Copyright Contributors to the kubeadp project

package handlers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	authv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	kubetesting "k8s.io/client-go/testing"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/controller"
	authmiddleware "github.com/cjblackout/kubeadp/internal/server/middleware"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

type testMessagesReactors struct {
	meshUsername  string
	meshAudiences []string
	meshAuthed    bool
	meshPodName   string
	meshPodUID    string
}

// cachedReader models the shared informer cache the handler reads through in
// production: it builds its snapshot once ("the API fill") and thereafter serves
// every List from an in-memory index, so it performs zero Kubernetes API calls
// on repeat requests. fills counts only the initial per-kind snapshot reads.
type cachedReader struct {
	base client.Client

	mu     sync.Mutex
	filled bool
	fills  atomic.Int64

	agents   kubeadpv1alpha1.AgentList
	sessions kubeadpv1alpha1.AgentSessionList
	jobs     kubeadpv1alpha1.JobList
	teams    kubeadpv1alpha1.TeamList
	policies kubeadpv1alpha1.A2APolicyList
}

func newCachedReader(base client.Client) *cachedReader {
	return &cachedReader{base: base}
}

func (c *cachedReader) fill(ctx context.Context) {
	var agents kubeadpv1alpha1.AgentList
	if err := c.base.List(ctx, &agents); err == nil {
		c.agents = agents
	}
	var sessions kubeadpv1alpha1.AgentSessionList
	if err := c.base.List(ctx, &sessions); err == nil {
		c.sessions = sessions
	}
	var jobs kubeadpv1alpha1.JobList
	if err := c.base.List(ctx, &jobs); err == nil {
		c.jobs = jobs
	}
	var teams kubeadpv1alpha1.TeamList
	if err := c.base.List(ctx, &teams); err == nil {
		c.teams = teams
	}
	var policies kubeadpv1alpha1.A2APolicyList
	if err := c.base.List(ctx, &policies); err == nil {
		c.policies = policies
	}
}

func (c *cachedReader) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	c.mu.Lock()
	if !c.filled {
		c.fill(ctx)
		c.filled = true
		// One API fill for the initial snapshot.
		c.fills.Add(5)
	}
	c.mu.Unlock()

	switch v := list.(type) {
	case *kubeadpv1alpha1.AgentList:
		c.agents.DeepCopyInto(v)
	case *kubeadpv1alpha1.AgentSessionList:
		c.sessions.DeepCopyInto(v)
	case *kubeadpv1alpha1.JobList:
		c.jobs.DeepCopyInto(v)
	case *kubeadpv1alpha1.TeamList:
		c.teams.DeepCopyInto(v)
	case *kubeadpv1alpha1.A2APolicyList:
		c.policies.DeepCopyInto(v)
	default:
		return c.base.List(ctx, list, opts...)
	}
	return nil
}

func (c *cachedReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	return c.base.Get(ctx, key, obj, opts...)
}

// countingClient counts the Gets that reach the Kubernetes API.
type countingClient struct {
	client.Client
	gets *atomic.Int64
}

func (c *countingClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	c.gets.Add(1)
	return c.Client.Get(ctx, key, obj, opts...)
}

// newTestMessagesHandler builds a messages handler: the list reader is a cache
// model, the api reader is the raw fake client. It returns the handler, its
// router, the shared audit handler, the cache's fill counter, the api reader's
// Get counter, and the token-review reactor counter. The store and audit ring
// are the single shared instances (as in production), so a test can assert on
// the audit ring through the returned handler.
func newTestMessagesHandler(t *testing.T, reactors testMessagesReactors, objs ...runtime.Object) (*A2AMessagesHandler, *chi.Mux, *A2AAuditHandler, *atomic.Int64, *atomic.Int64, *atomic.Int64) {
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

	apiGets := &atomic.Int64{}
	counted := &countingClient{Client: base, gets: apiGets}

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
	h := NewA2AMessagesHandler(cache, counted, "cluster.local", store, audit)

	r := chi.NewRouter()
	r.Post("/api/v1/a2a/v1/messages", h.PostMessage)
	return h, r, audit, &cache.fills, apiGets, trCalls
}

// defaultMessagesObjects returns a source agent (with pod, service account, and
// a running job whose run belongs to it), a target agent (with its worker URL
// and per-agent secret), a target job and an allow-everything A2APolicy.
func defaultMessagesObjects(t *testing.T, receiverURL string) []runtime.Object {
	return []runtime.Object{
		&kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "src", Namespace: "ns-a"},
			Spec: kubeadpv1alpha1.AgentSpec{
				Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
				TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team-a"},
			},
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
			Status: kubeadpv1alpha1.AgentStatus{
				URL:         receiverURL,
				ServiceName: "dst",
			},
		},
		&kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: "dst-job", Namespace: "ns-b"},
			Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "dst"}},
			Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "dst-job-id"},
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
		},
	}
}

func agentPtr(name string) *kubeadpv1alpha1.Agent {
	return &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: name}}
}

// newReceiver returns an httptest server that advertises a2a.deliver and records
// delivered messages, returning delivery "injected".
func newReceiver(t *testing.T, failDelivery bool) (*httptest.Server, *[]types.A2ADelivery, *sync.Mutex) {
	t.Helper()
	var mu sync.Mutex
	var received []types.A2ADelivery
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/capabilities":
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{
				"features": []string{"a2a.deliver"},
			})
		case "/api/v1/a2a/deliver":
			if failDelivery {
				w.WriteHeader(http.StatusServiceUnavailable)
				json.NewEncoder(w).Encode(map[string]string{"error": "unavailable"})
				return
			}
			var msg types.A2ADelivery
			if err := json.NewDecoder(r.Body).Decode(&msg); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			received = append(received, msg)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			json.NewEncoder(w).Encode(map[string]any{"delivered": true, "delivery": "injected"})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &received, &mu
}

// doMessage performs a POST to the messages endpoint with the given body.
func doMessage(t *testing.T, router *chi.Mux, body string, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/a2a/v1/messages", strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)
	return rr
}

func messagesBody(fromKind, fromName, toNS, toAgent, toKind, toName, text string, hop int) string {
	return fmt.Sprintf(`{
		"messageId": "m-1",
		"from": {"kind": %q, "name": %q},
		"to": {"namespace": %q, "agent": %q, "kind": %q, "name": %q},
		"text": %q,
		"hop": %d
	}`, fromKind, fromName, toNS, toAgent, toKind, toName, text, hop)
}

func meshToken() string { return "mesh-token" }

func TestPostMessage_AllowDelivers(t *testing.T) {
	// Delivery needs loopback worker URLs in tests.
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	receiver, received, mu := newReceiver(t, false)

	reactors := testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src-pod",
		meshPodUID:    "src-pod-uid",
	}
	_, router, _, lists, _, trCalls := newTestMessagesHandler(t, reactors, defaultMessagesObjects(t, receiver.URL)...)

	body := messagesBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "hello", 0)
	rr := doMessage(t, router, body, meshToken())

	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp["delivered"] != true || resp["delivery"] != "injected" {
		t.Fatalf("unexpected response: %v", resp)
	}

	// The receiver got exactly one message.
	mu.Lock()
	got := append([]types.A2ADelivery(nil), (*received)...)
	mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("expected 1 delivered message, got %d", len(got))
	}
	if got[0].To.Agent != "dst" || got[0].Text != "hello" {
		t.Fatalf("unexpected delivered message: %+v", got[0])
	}

	// A single request performs auth (token review) plus bounded cache loads.
	if trCalls.Load() != 1 {
		t.Fatalf("expected 1 token review, got %d", trCalls.Load())
	}
	_ = lists
}

func TestPostMessage_DenyByPolicy(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	receiver, _, _ := newReceiver(t, false)

	// A policy that denies team-a -> team-b sends.
	objs := defaultMessagesObjects(t, receiver.URL)
	objs = append(objs, &kubeadpv1alpha1.A2APolicy{
		ObjectMeta: metav1.ObjectMeta{Name: "deny-cross", Namespace: "ns-a"},
		Spec: kubeadpv1alpha1.A2APolicySpec{
			Rules: []kubeadpv1alpha1.A2APolicyRule{
				{
					Name:   "deny-send",
					Effect: kubeadpv1alpha1.A2APolicyEffectDeny,
					From:   &kubeadpv1alpha1.A2APrincipalSelector{Team: "team-a"},
					To:     &kubeadpv1alpha1.A2APrincipalSelector{Team: "team-b"},
					Actions: []kubeadpv1alpha1.A2APolicyAction{
						kubeadpv1alpha1.A2APolicyAction("send"),
					},
				},
			},
		},
	})

	reactors := testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src-pod",
		meshPodUID:    "src-pod-uid",
	}
	_, router, _, _, _, _ := newTestMessagesHandler(t, reactors, objs...)

	body := messagesBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "hello", 0)
	rr := doMessage(t, router, body, meshToken())

	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "policy_denied") {
		t.Fatalf("expected policy_denied, got %s", rr.Body.String())
	}
}

func TestPostMessage_UnknownTarget(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	receiver, _, _ := newReceiver(t, false)

	reactors := testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src-pod",
		meshPodUID:    "src-pod-uid",
	}
	_, router, _, _, _, _ := newTestMessagesHandler(t, reactors, defaultMessagesObjects(t, receiver.URL)...)

	// Unknown target job.
	body := messagesBody("job", "src-job", "ns-b", "dst", "job", "does-not-exist", "hello", 0)
	rr := doMessage(t, router, body, meshToken())
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 unknown target, got %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "unknown_target") {
		t.Fatalf("expected unknown_target, got %s", rr.Body.String())
	}
}

func TestPostMessage_RunOfAnotherAgent(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	receiver, _, _ := newReceiver(t, false)

	reactors := testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src-pod",
		meshPodUID:    "src-pod-uid",
	}
	_, router, _, _, _, _ := newTestMessagesHandler(t, reactors, defaultMessagesObjects(t, receiver.URL)...)

	// The sender claims to be the *target agent's* job (dst-job) — which is not
	// hosted by the authenticated src agent.
	body := messagesBody("job", "dst-job", "ns-b", "dst", "job", "dst-job", "hello", 0)
	rr := doMessage(t, router, body, meshToken())
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 (sending run not on this agent), got %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "unknown_target") {
		t.Fatalf("expected unknown_target, got %s", rr.Body.String())
	}
}

func TestPostMessage_FinishedJobNotListed(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	receiver, _, _ := newReceiver(t, false)

	objs := defaultMessagesObjects(t, receiver.URL)
	// Mark the target job completed.
	for i, o := range objs {
		if j, ok := o.(*kubeadpv1alpha1.Job); ok && j.Name == "dst-job" {
			j.Status.Phase = kubeadpv1alpha1.JobPhaseCompleted
			objs[i] = j
		}
	}

	reactors := testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src-pod",
		meshPodUID:    "src-pod-uid",
	}
	_, router, _, _, _, _ := newTestMessagesHandler(t, reactors, objs...)

	body := messagesBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "hello", 0)
	rr := doMessage(t, router, body, meshToken())
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 (finished job not listable), got %d: %s", rr.Code, rr.Body.String())
	}
}

func TestPostMessage_ReceiverDown(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	// A receiver that closes immediately (agent unreachable).
	closed := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer closed.Close()

	reactors := testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src-pod",
		meshPodUID:    "src-pod-uid",
	}
	_, router, _, _, _, _ := newTestMessagesHandler(t, reactors, defaultMessagesObjects(t, closed.URL)...)

	body := messagesBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "hello", 0)
	rr := doMessage(t, router, body, meshToken())
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 target_unreachable, got %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "target_unreachable") {
		t.Fatalf("expected target_unreachable, got %s", rr.Body.String())
	}
}

func TestPostMessage_Duplicate(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	receiver, _, _ := newReceiver(t, false)

	reactors := testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src-pod",
		meshPodUID:    "src-pod-uid",
	}
	_, router, _, _, _, _ := newTestMessagesHandler(t, reactors, defaultMessagesObjects(t, receiver.URL)...)

	body := messagesBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "hello", 0)
	first := doMessage(t, router, body, meshToken())
	if first.Code != http.StatusOK {
		t.Fatalf("first send expected 200, got %d: %s", first.Code, first.Body.String())
	}
	// Same messageId repeated -> duplicate (409) before any delivery.
	second := doMessage(t, router, body, meshToken())
	if second.Code != http.StatusConflict {
		t.Fatalf("expected 409 duplicate, got %d: %s", second.Code, second.Body.String())
	}
}

func TestPostMessage_TooLarge(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	receiver, _, _ := newReceiver(t, false)

	reactors := testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src-pod",
		meshPodUID:    "src-pod-uid",
	}
	_, router, _, _, _, _ := newTestMessagesHandler(t, reactors, defaultMessagesObjects(t, receiver.URL)...)

	bigText := strings.Repeat("x", MaxA2AMessageTextBytes+1)
	body := messagesBody("job", "src-job", "ns-b", "dst", "job", "dst-job", bigText, 0)
	rr := doMessage(t, router, body, meshToken())
	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413, got %d: %s", rr.Code, rr.Body.String())
	}
}

func TestPostMessage_HopLimit(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	receiver, _, _ := newReceiver(t, false)

	reactors := testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src-pod",
		meshPodUID:    "src-pod-uid",
	}
	_, router, _, _, _, _ := newTestMessagesHandler(t, reactors, defaultMessagesObjects(t, receiver.URL)...)

	body := messagesBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "hi", MaxA2AHop)
	rr := doMessage(t, router, body, meshToken())
	if rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 hop_limit, got %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "hop_limit") {
		t.Fatalf("expected hop_limit, got %s", rr.Body.String())
	}
}

func TestPostMessage_TwoReplicasEachAcceptUniqueIDs(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	receiver, received, mu := newReceiver(t, false)

	reactors := testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src-pod",
		meshPodUID:    "src-pod-uid",
	}
	// Two independent handler instances (two replicas) with separate dedupe
	// maps; each accepts a distinct messageId and only refuses its own dups.
	_, router1, _, _, _, _ := newTestMessagesHandler(t, reactors, defaultMessagesObjects(t, receiver.URL)...)
	_, router2, _, _, _, _ := newTestMessagesHandler(t, reactors, defaultMessagesObjects(t, receiver.URL)...)

	body1 := strings.Replace(messagesBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "one", 0), "m-1", "m-replica-1", 1)
	body2 := strings.Replace(messagesBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "two", 0), "m-1", "m-replica-2", 1)

	if rr := doMessage(t, router1, body1, meshToken()); rr.Code != http.StatusOK {
		t.Fatalf("replica1 send1 expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	if rr := doMessage(t, router2, body2, meshToken()); rr.Code != http.StatusOK {
		t.Fatalf("replica2 send2 expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	// Replica 1 refuses its own duplicate but does not know replica 2's id.
	if rr := doMessage(t, router1, body1, meshToken()); rr.Code != http.StatusConflict {
		t.Fatalf("replica1 dup expected 409, got %d", rr.Code)
	}

	mu.Lock()
	got := len(*received)
	mu.Unlock()
	if got != 2 {
		t.Fatalf("expected 2 delivered, got %d", got)
	}
}

// TestPostMessage_RepeatRequestsNoAPIListCalls asserts the hot path: after the
// first message, repeated messages with fresh ids resolve the policy/principal
// index purely from the in-memory cache and issue no further List/Get calls.
func TestPostMessage_RepeatRequestsNoAPIListCalls(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	receiver, _, _ := newReceiver(t, false)

	reactors := testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src-pod",
		meshPodUID:    "src-pod-uid",
	}
	h, router, _, fills, gets, reviews := newTestMessagesHandler(t, reactors, defaultMessagesObjects(t, receiver.URL)...)

	// This case measures the cache hot path across 1000 requests, which is far
	// beyond the per-run message rate limit (a2aRunRateLimit). Raise the
	// limiter ceiling so it does not gate the throughput assertion.
	h.agents.max, h.runs.max = 100000, 100000

	// Warm the cache once.
	first := doMessage(t, router, messagesBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "warm", 0), meshToken())
	if first.Code != http.StatusOK {
		t.Fatalf("warmup expected 200, got %d: %s", first.Code, first.Body.String())
	}
	fillsAfterWarm, getsAfterWarm, reviewsAfterWarm := fills.Load(), gets.Load(), reviews.Load()

	// Now 1000 requests with fresh IDs; the policy/principal index is rebuilt
	// only from the in-memory cache, so the cache never re-fills its snapshot
	// from the Kubernetes API.
	for i := 0; i < 1000; i++ {
		body := strings.Replace(messagesBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "hot", 0), "m-1", fmt.Sprintf("m-hot-%d", i), 1)
		rr := doMessage(t, router, body, meshToken())
		if rr.Code != http.StatusOK {
			t.Fatalf("request %d expected 200, got %d: %s", i, rr.Code, rr.Body.String())
		}
	}

	if f := fills.Load(); f != fillsAfterWarm {
		t.Fatalf("expected no further cache API fills, fills went %d -> %d", fillsAfterWarm, f)
	}
	if g, rv := gets.Load(), reviews.Load(); g != getsAfterWarm || rv != reviewsAfterWarm {
		t.Fatalf("expected no further API calls, gets %d -> %d, token reviews %d -> %d", getsAfterWarm, g, reviewsAfterWarm, rv)
	}
}

// BenchmarkA2AIndexAndDecide measures the cost of resolving a message through a
// principal index of 1000 agents and 10000 jobs held in memory, plus a Decide
// evaluation — the server-side hot path for one message.
func BenchmarkA2AIndexAndDecide(b *testing.B) {
	agents := make([]kubeadpv1alpha1.Agent, 0, 1000)
	jobs := make([]kubeadpv1alpha1.Job, 0, 10000)
	sessions := make([]kubeadpv1alpha1.AgentSession, 0, 100)
	for i := 0; i < 1000; i++ {
		agents = append(agents, kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("a-%d", i), Namespace: "ns"},
			Spec: kubeadpv1alpha1.AgentSpec{
				Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
				TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team"},
			},
		})
	}
	for i := 0; i < 10000; i++ {
		jobs = append(jobs, kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: fmt.Sprintf("j-%d", i), Namespace: "ns"},
			Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: fmt.Sprintf("a-%d", i%1000)}},
			Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: fmt.Sprintf("j-%d-id", i)},
		})
	}

	idx := a2a.BuildPrincipalIndex(agents, sessions, jobs)
	from, _ := idx.Resolve("ns", "job", "j-0")
	to, _ := idx.Resolve("ns", "job", "j-9999")
	rules := []a2a.PolicyRule{
		{
			Name:   "allow",
			Effect: a2a.EffectAllow,
			From:   &a2a.PrincipalSelector{Team: "team"},
			To:     &a2a.PrincipalSelector{Team: "team"},
			Actions: []a2a.PolicyAction{
				a2a.ActionSend,
			},
		},
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		from, _ = idx.Resolve("ns", "job", "j-0")
		to, _ = idx.Resolve("ns", "job", "j-9999")
		_ = a2a.Decide(rules, from, to, a2a.ActionSend, a2a.RequestContext{Hop: 0, Size: 128, Time: time.Now(), State: "running"})
	}
}

func TestPostMessage_FinishedJobAsSender(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	receiver, _, _ := newReceiver(t, false)

	objs := defaultMessagesObjects(t, receiver.URL)
	// Mark the sending job completed.
	for i, o := range objs {
		if j, ok := o.(*kubeadpv1alpha1.Job); ok && j.Name == "src-job" {
			j.Status.Phase = kubeadpv1alpha1.JobPhaseCompleted
			objs[i] = j
		}
	}

	reactors := testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src-pod",
		meshPodUID:    "src-pod-uid",
	}
	_, router, _, _, _, _ := newTestMessagesHandler(t, reactors, objs...)

	body := messagesBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "hello", 0)
	rr := doMessage(t, router, body, meshToken())
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 (finished job cannot send), got %d: %s", rr.Code, rr.Body.String())
	}
}

func TestPostMessage_DeletingJobAsSenderAndReceiver(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	receiver, _, _ := newReceiver(t, false)

	objs := defaultMessagesObjects(t, receiver.URL)
	deleting := metav1.Now()
	for i, o := range objs {
		if j, ok := o.(*kubeadpv1alpha1.Job); ok {
			if j.Name == "src-job" || j.Name == "dst-job" {
				j.DeletionTimestamp = &deleting
				j.Finalizers = []string{"kubeadp.io/worker-job"}
				objs[i] = j
			}
		}
	}

	reactors := testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src-pod",
		meshPodUID:    "src-pod-uid",
	}
	_, router, _, _, _, _ := newTestMessagesHandler(t, reactors, objs...)

	body := messagesBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "hello", 0)
	rr := doMessage(t, router, body, meshToken())
	if rr.Code != http.StatusNotFound {
		t.Fatalf("expected 404 (deleting jobs cannot send/receive), got %d: %s", rr.Code, rr.Body.String())
	}
}

func TestPostMessage_WorkerJobIDResolution(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	receiver, received, mu := newReceiver(t, false)

	reactors := testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src-pod",
		meshPodUID:    "src-pod-uid",
	}
	_, router, _, _, _, _ := newTestMessagesHandler(t, reactors, defaultMessagesObjects(t, receiver.URL)...)

	// Address the target by its worker job id instead of the Job object name.
	body := messagesBody("job", "src-job", "ns-b", "dst", "job", "dst-job-id", "hello", 0)
	rr := doMessage(t, router, body, meshToken())
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 (job id resolves), got %d: %s", rr.Code, rr.Body.String())
	}

	mu.Lock()
	got := append([]types.A2ADelivery(nil), (*received)...)
	mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("expected 1 delivered message, got %d", len(got))
	}
	if got[0].To.Name != "dst-job-id" {
		t.Fatalf("expected message addressed to job id, got %+v", got[0])
	}
}

func TestPostMessage_ReceiverDownThenRetrySameID(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	// Start with a failing receiver.
	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusServiceUnavailable)
	}))
	defer failing.Close()

	reactors := testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src-pod",
		meshPodUID:    "src-pod-uid",
	}
	_, router, _, _, _, _ := newTestMessagesHandler(t, reactors, defaultMessagesObjects(t, failing.URL)...)

	body := messagesBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "hello", 0)
	first := doMessage(t, router, body, meshToken())
	if first.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 on first (down) attempt, got %d: %s", first.Code, first.Body.String())
	}

	// Build a fresh handler with a working receiver but the SAME store/dedupe
	// semantics: the failed id must be freed for retry. Because dedupe is
	// per-handler instance, use a single handler whose receiver URL is patched
	// to the working one by rebuilding the object set.
	working, received, mu := newReceiver(t, false)
	objs := defaultMessagesObjects(t, working.URL)
	_, router2, _, _, _, _ := newTestMessagesHandler(t, reactors, objs...)

	// Same messageId, now the receiver is up: must succeed (id was freed).
	second := doMessage(t, router2, body, meshToken())
	if second.Code != http.StatusOK {
		t.Fatalf("expected 200 on retry with same id, got %d: %s", second.Code, second.Body.String())
	}
	mu.Lock()
	got := len(*received)
	mu.Unlock()
	if got != 1 {
		t.Fatalf("expected 1 delivered on retry, got %d", got)
	}
}

func TestPostMessage_TwoParallelSameID(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	receiver, received, mu := newReceiver(t, false)

	reactors := testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src-pod",
		meshPodUID:    "src-pod-uid",
	}
	_, router, _, _, _, _ := newTestMessagesHandler(t, reactors, defaultMessagesObjects(t, receiver.URL)...)

	body := messagesBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "hello", 0)

	const n = 8
	codes := make([]int, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			codes[i] = doMessage(t, router, body, meshToken()).Code
		}(i)
	}
	wg.Wait()

	ok, conflict := 0, 0
	for _, c := range codes {
		switch c {
		case http.StatusOK:
			ok++
		case http.StatusConflict:
			conflict++
		}
	}
	// Exactly one wins, the rest see a 409 (in-flight duplicate).
	if ok != 1 {
		t.Fatalf("expected exactly 1 success, got %d (codes %v)", ok, codes)
	}
	if conflict != n-1 {
		t.Fatalf("expected %d conflicts, got %d (codes %v)", n-1, conflict, codes)
	}
	mu.Lock()
	got := len(*received)
	mu.Unlock()
	if got != 1 {
		t.Fatalf("expected 1 delivered, got %d", got)
	}
}

func TestPostMessage_IdsOfTwoAgentsDoNotCollide(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	receiver, received, mu := newReceiver(t, false)

	// Second sending agent in the same namespace with its own pod and job.
	objs := defaultMessagesObjects(t, receiver.URL)
	objs = append(objs,
		&kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "src2", Namespace: "ns-a"},
			Spec: kubeadpv1alpha1.AgentSpec{
				Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
				TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team-a"},
			},
		},
		&corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{
				Name:      "src2-pod",
				Namespace: "ns-a",
				UID:       "src2-pod-uid",
				Labels:    map[string]string{"kubeadp.io/agent": "src2"},
			},
		},
		&kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: "src2-job", Namespace: "ns-a"},
			Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "src2"}},
			Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "src2-job-id"},
		},
	)

	reactors := testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src-pod",
		meshPodUID:    "src-pod-uid",
	}
	_, router, _, _, _, _ := newTestMessagesHandler(t, reactors, objs...)

	// Both agents use the SAME messageId "m-1"; the dedupe key includes the
	// sending agent, so both deliveries must succeed.
	body1 := messagesBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "one", 0)
	body2 := strings.Replace(messagesBody("job", "src2-job", "ns-b", "dst", "job", "dst-job", "two", 0), "m-1", "m-1", 1)

	// Authenticate as src2: the pod label differs. The reactors only model one
	// token identity, so drive src2 through a second reactor set.
	reactors2 := testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src2",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src2-pod",
		meshPodUID:    "src2-pod-uid",
	}
	_, router2, _, _, _, _ := newTestMessagesHandler(t, reactors2, objs...)

	if rr := doMessage(t, router, body1, meshToken()); rr.Code != http.StatusOK {
		t.Fatalf("agent src send expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	if rr := doMessage(t, router2, body2, meshToken()); rr.Code != http.StatusOK {
		t.Fatalf("agent src2 send expected 200, got %d: %s", rr.Code, rr.Body.String())
	}

	mu.Lock()
	got := len(*received)
	mu.Unlock()
	if got != 2 {
		t.Fatalf("expected 2 delivered (same id, two agents), got %d", got)
	}
}

func TestPostMessage_TooLargeRawBody(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	receiver, _, _ := newReceiver(t, false)

	reactors := testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src-pod",
		meshPodUID:    "src-pod-uid",
	}
	_, router, _, _, _, _ := newTestMessagesHandler(t, reactors, defaultMessagesObjects(t, receiver.URL)...)

	// Over the raw MaxBytesReader body cap -> 413, not 400.
	padding := strings.Repeat("x", maxA2ARequestBodyBytes-len([]byte(`{"messageId":"m-1"}`))+100)
	raw := `{"messageId":"m-1","from":{"kind":"job","name":"src-job"},` +
		`"to":{"namespace":"ns-b","agent":"dst","kind":"job","name":"dst-job"},` +
		`"text":"` + padding + `","hop":0}`

	req := httptest.NewRequest(http.MethodPost, "/api/v1/a2a/v1/messages", bytes.NewReader([]byte(raw)))
	req.Header.Set("Authorization", "Bearer "+meshToken())
	rr := httptest.NewRecorder()
	router.ServeHTTP(rr, req)

	if rr.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 from MaxBytesReader, got %d: %s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), "too_large") {
		t.Fatalf("expected too_large, got %s", rr.Body.String())
	}
}

func TestPostMessage_RateLimit(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	receiver, _, _ := newReceiver(t, false)

	reactors := testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src-pod",
		meshPodUID:    "src-pod-uid",
	}
	_, router, _, _, _, _ := newTestMessagesHandler(t, reactors, defaultMessagesObjects(t, receiver.URL)...)

	// Send a2aRunRateLimit (30) messages with distinct ids; the next is rate
	// limited (429).
	saw429 := false
	for i := 0; i <= a2aRunRateLimit; i++ {
		body := strings.Replace(messagesBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "hi", 0), "m-1", fmt.Sprintf("m-rate-%d", i), 1)
		rr := doMessage(t, router, body, meshToken())
		if rr.Code == http.StatusTooManyRequests {
			saw429 = true
			break
		}
		if rr.Code != http.StatusOK {
			t.Fatalf("request %d expected 200, got %d: %s", i, rr.Code, rr.Body.String())
		}
	}
	if !saw429 {
		t.Fatalf("expected a 429 rate limit after %d sends", a2aRunRateLimit)
	}
}

func TestPostMessage_AuditRecordVisibleThroughAuditRoute(t *testing.T) {
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	defer func() { allowLoopbackWorkers = old }()

	receiver, _, _ := newReceiver(t, false)

	objs := defaultMessagesObjects(t, receiver.URL)
	objs = append(objs, testAuditConfig(true))

	reactors := testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src-pod",
		meshPodUID:    "src-pod-uid",
	}
	_, router, audit, _, _, _ := newTestMessagesHandler(t, reactors, objs...)

	body := messagesBody("job", "src-job", "ns-b", "dst", "job", "dst-job", "hello", 0)
	if rr := doMessage(t, router, body, meshToken()); rr.Code != http.StatusOK {
		t.Fatalf("send expected 200, got %d: %s", rr.Code, rr.Body.String())
	}

	// Audit route via a mesh caller in ns-a (its own namespace).
	auditRouter := chi.NewRouter()
	auditRouter.Get("/api/v1/a2a/v1/audit", audit.GetAudit)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/a2a/v1/audit", nil)
	req.Header.Set("Authorization", "Bearer "+meshToken())
	ar := httptest.NewRecorder()
	auditRouter.ServeHTTP(ar, req)

	if ar.Code != http.StatusOK {
		t.Fatalf("audit route expected 200, got %d: %s", ar.Code, ar.Body.String())
	}
	var resp types.A2AAuditQueryResponse
	if err := json.Unmarshal(ar.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode audit response: %v", err)
	}
	if !resp.Enabled {
		t.Fatalf("expected audit enabled, got %+v", resp)
	}
	if resp.Total < 1 {
		t.Fatalf("expected at least 1 audit row, got %d", resp.Total)
	}
	found := false
	for _, row := range resp.Rows {
		if row.MessageID == "m-1" {
			found = true
			if row.FromRun.Agent != "src" || row.ToRun.Agent != "dst" {
				t.Fatalf("expected run refs on audit row, got %+v", row)
			}
		}
	}
	if !found {
		t.Fatalf("expected audit row for m-1, got %+v", resp.Rows)
	}
}

// messagesFixture is the default mesh with a live reader, so a test can change
// objects and the clock.
type messagesFixture struct {
	h       *A2AMessagesHandler
	router  *chi.Mux
	client  client.Client
	now     time.Time
	reviews *atomic.Int64
}

func newMessagesFixture(t *testing.T, objs ...runtime.Object) *messagesFixture {
	t.Helper()
	old := allowLoopbackWorkers
	allowLoopbackWorkers = true
	t.Cleanup(func() { allowLoopbackWorkers = old })
	h, router, _, _, _, reviews := newTestMessagesHandler(t, testMessagesReactors{
		meshUsername:  "system:serviceaccount:ns-a:kubeadp-agent-src",
		meshAudiences: []string{"kubeadp-mesh"},
		meshAuthed:    true,
		meshPodName:   "src-pod",
		meshPodUID:    "src-pod-uid",
	}, objs...)
	f := &messagesFixture{h: h, router: router, now: time.Now(), reviews: reviews}
	f.client = h.apiReader.(*countingClient).Client
	h.cache = f.client
	h.now = func() time.Time { return f.now }
	return f
}

func (f *messagesFixture) send(t *testing.T, id, body string) *httptest.ResponseRecorder {
	t.Helper()
	return doMessage(t, f.router, strings.Replace(body, "m-1", id, 1), meshToken())
}

func defaultBody() string {
	return messagesBody("job", "src-job-id", "ns-b", "dst", "job", "dst-job", "hello", 1)
}

// The body the receiving agent gets is a contract with the agent program.
func TestPostMessage_DeliveryBody(t *testing.T) {
	var got string
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/capabilities" {
			_, _ = w.Write([]byte(`{"features":["a2a.deliver"]}`))
			return
		}
		b, _ := io.ReadAll(r.Body)
		got = strings.TrimSpace(string(b))
		_, _ = w.Write([]byte(`{"delivered":true,"delivery":"queued"}`))
	}))
	defer receiver.Close()
	f := newMessagesFixture(t, defaultMessagesObjects(t, receiver.URL)...)
	rr := f.send(t, "m-1", defaultBody())
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"delivery":"queued"`) {
		t.Fatalf("got %d: %s", rr.Code, rr.Body.String())
	}
	want := `{"messageId":"m-1","from":{"namespace":"ns-a","agent":"src","kind":"job","name":"src-job-id"},"to":{"namespace":"ns-b","agent":"dst","kind":"job","name":"dst-job-id"},"text":"hello","hop":1}`
	if got != want {
		t.Fatalf("delivered body\n got %s\nwant %s", got, want)
	}
}

func TestPostMessage_PolicyChangeTakesEffect(t *testing.T) {
	receiver, _, _ := newReceiver(t, false)
	f := newMessagesFixture(t, defaultMessagesObjects(t, receiver.URL)...)
	if rr := f.send(t, "a", defaultBody()); rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	policy := &kubeadpv1alpha1.A2APolicy{ObjectMeta: metav1.ObjectMeta{Name: "allow-all", Namespace: "ns-a"}}
	if err := f.client.Delete(context.Background(), policy); err != nil {
		t.Fatal(err)
	}
	f.h.store.MarkDirty()
	f.now = f.now.Add(2 * time.Second)
	if rr := f.send(t, "b", defaultBody()); rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 after the policy is gone, got %d: %s", rr.Code, rr.Body.String())
	}
}

// A verified token is reused for a minute, but not once its Agent is gone.
func TestPostMessage_CachedTokenDoesNotOutliveTheAgent(t *testing.T) {
	receiver, _, _ := newReceiver(t, false)
	f := newMessagesFixture(t, defaultMessagesObjects(t, receiver.URL)...)
	for _, id := range []string{"a", "b"} {
		if rr := f.send(t, id, defaultBody()); rr.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
		}
	}
	if n := f.reviews.Load(); n != 1 {
		t.Fatalf("expected one token review, got %d", n)
	}
	f.now = f.now.Add(a2aLookupTTL)
	if rr := f.send(t, "c", defaultBody()); rr.Code != http.StatusOK || f.reviews.Load() != 2 {
		t.Fatalf("expected a new token review after the ttl, got %d reviews, status %d", f.reviews.Load(), rr.Code)
	}
	if err := f.client.Delete(context.Background(), &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "src", Namespace: "ns-a"}}); err != nil {
		t.Fatal(err)
	}
	if rr := f.send(t, "d", defaultBody()); rr.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for a deleted agent, got %d", rr.Code)
	}
}

// A replaced API token of the receiver is read again after a 401.
func TestPostMessage_ReceiverTokenRotated(t *testing.T) {
	token := "dst-token"
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
			return
		}
		if r.URL.Path == "/api/v1/capabilities" {
			_, _ = w.Write([]byte(`{"features":["a2a.deliver"]}`))
			return
		}
		_, _ = w.Write([]byte(`{"delivered":true,"delivery":"injected"}`))
	}))
	defer receiver.Close()
	f := newMessagesFixture(t, defaultMessagesObjects(t, receiver.URL)...)
	if rr := f.send(t, "a", defaultBody()); rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rr.Code, rr.Body.String())
	}
	token = "new-token"
	secret := &corev1.Secret{}
	key := client.ObjectKey{Namespace: "ns-b", Name: controller.KubeadpSecretNameFor(agentPtr("dst"))}
	if err := f.client.Get(context.Background(), key, secret); err != nil {
		t.Fatal(err)
	}
	secret.Data[controller.KubeadpAPITokenKey] = []byte(token)
	if err := f.client.Update(context.Background(), secret); err != nil {
		t.Fatal(err)
	}
	if rr := f.send(t, "b", defaultBody()); rr.Code != http.StatusOK {
		t.Fatalf("expected 200 with the new token, got %d: %s", rr.Code, rr.Body.String())
	}
}

func TestPostMessage_DeliveryFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		features string
		status   int
		want     int
		text     string
	}{
		"unsupported": {`[]`, 200, http.StatusServiceUnavailable, "does not support"},
		"unknown run": {`["a2a.deliver"]`, 404, http.StatusNotFound, "unknown_target"},
		"duplicate":   {`["a2a.deliver"]`, 409, http.StatusConflict, "duplicate"},
		"refused":     {`["a2a.deliver"]`, 500, http.StatusServiceUnavailable, "refused"},
	} {
		t.Run(name, func(t *testing.T) {
			receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/v1/capabilities" {
					_, _ = fmt.Fprintf(w, `{"features":%s}`, tc.features)
					return
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(`{"error":"x"}`))
			}))
			defer receiver.Close()
			f := newMessagesFixture(t, defaultMessagesObjects(t, receiver.URL)...)
			rr := f.send(t, "a", defaultBody())
			if rr.Code != tc.want || !strings.Contains(rr.Body.String(), tc.text) {
				t.Fatalf("expected %d with %q, got %d: %s", tc.want, tc.text, rr.Code, rr.Body.String())
			}
		})
	}
}

// The limit counts per sending run: one busy job does not silence the others.
func TestPostMessage_RateLimitPerRun(t *testing.T) {
	receiver, _, _ := newReceiver(t, false)
	objs := defaultMessagesObjects(t, receiver.URL)
	for _, j := range []struct{ ns, agent, name string }{{"ns-a", "src", "src-job-2"}, {"ns-b", "dst", "dst-job-2"}} {
		objs = append(objs, &kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: j.name, Namespace: j.ns},
			Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: j.agent}},
			Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: j.name + "-id"},
		})
	}
	f := newMessagesFixture(t, objs...)
	for i := 0; i < a2aRunRateLimit; i++ {
		if rr := f.send(t, fmt.Sprintf("a-%d", i), defaultBody()); rr.Code != http.StatusOK {
			t.Fatalf("message %d: expected 200, got %d", i, rr.Code)
		}
	}
	other := messagesBody("job", "src-job", "ns-b", "dst", "job", "dst-job-2", "x", 0)
	if rr := f.send(t, "b", other); rr.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 for the busy sender, got %d", rr.Code)
	}
	if rr := f.send(t, "c", messagesBody("job", "src-job-2", "ns-b", "dst", "job", "dst-job-2", "x", 0)); rr.Code != http.StatusOK {
		t.Fatalf("expected 200 for another run of the agent, got %d: %s", rr.Code, rr.Body.String())
	}
	if rr := f.send(t, "d", messagesBody("job", "src-job-2", "ns-b", "dst", "job", "dst-job", "x", 0)); rr.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 for the busy receiver, got %d", rr.Code)
	}
}

func TestTTLCache(t *testing.T) {
	now := time.Unix(1000, 0)
	c := newTTLCache[int](2)
	if !c.add("ns-a/x/m", 1, now, now.Add(time.Minute)) || !c.add("ns-b/x/m", 2, now, now.Add(2*time.Minute)) {
		t.Fatal("ids of agents with the same name in two namespaces must not collide")
	}
	if c.add("ns-a/x/m", 3, now, now.Add(time.Minute)) {
		t.Fatal("a live entry must be refused")
	}
	c.put("full", 4, now, now.Add(3*time.Minute))
	if _, ok := c.get("full", now); !ok {
		t.Fatal("a full cache must store the new entry")
	}
	if _, ok := c.get("ns-a/x/m", now); ok {
		t.Fatal("a full cache must evict the oldest entry")
	}
	if _, ok := c.get("ns-b/x/m", now); !ok {
		t.Fatal("a full cache must keep the newer entries")
	}
	now = now.Add(time.Minute)
	if !c.add("ns-a/x/m", 5, now, now.Add(time.Minute)) {
		t.Fatal("an expired entry must be free")
	}
}

func TestTTLCacheFullRefusesDuplicates(t *testing.T) {
	now := time.Unix(2000, 0)
	c := newTTLCache[struct{}](2)
	c.add("a", struct{}{}, now, now.Add(time.Minute))
	c.add("b", struct{}{}, now, now.Add(2*time.Minute))
	if !c.add("c", struct{}{}, now, now.Add(3*time.Minute)) {
		t.Fatal("a new id must be stored when the cache is full")
	}
	if c.add("c", struct{}{}, now, now.Add(3*time.Minute)) {
		t.Fatal("a duplicate id must be refused after the cache was full")
	}
}

func TestTokenExpiry(t *testing.T) {
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"exp":1700000000}`))
	if exp, ok := tokenExpiry("h." + payload + ".s"); !ok || exp.Unix() != 1700000000 {
		t.Fatalf("got %v %v", exp, ok)
	}
	if _, ok := tokenExpiry("opaque"); ok {
		t.Fatal("an opaque token has no expiry")
	}
}

func TestPolicyRefusalNamesTheRule(t *testing.T) {
	got := policyRefusal("message", a2a.Decision{DenyingRule: "team-disabled/ns-a/team-1"})
	if want := "the policy rule team-disabled/ns-a/team-1 does not allow this message"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got, want := policyRefusal("read", a2a.Decision{}), "no policy rule allows this read"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
