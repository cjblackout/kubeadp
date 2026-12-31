// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	ctrlfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/a2a"
	"github.com/cjblackout/kubeadp/internal/server/types"
)

// canMessageObjects builds a small mesh: agents alpha and beta in team-a
// (ns-a, labels env=dev and env=prod), agent gamma in team-b (ns-b), one
// running session of alpha, a team rule allowing team-a members to message
// each other and a rule refusing messages to env=prod targets.
func canMessageObjects() []runtime.Object {
	return []runtime.Object{
		&kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "alpha", Namespace: "ns-a", Labels: map[string]string{"env": "dev"}},
			Spec: kubeadpv1alpha1.AgentSpec{
				Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
				TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team-a"},
			},
		},
		&kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "beta", Namespace: "ns-a", Labels: map[string]string{"env": "prod"}},
			Spec: kubeadpv1alpha1.AgentSpec{
				Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
				TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team-a"},
			},
		},
		&kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "gamma", Namespace: "ns-b"},
			Spec: kubeadpv1alpha1.AgentSpec{
				Hosts:   []kubeadpv1alpha1.AgentHost{kubeadpv1alpha1.AgentHostJobs},
				TeamRef: &kubeadpv1alpha1.TeamReference{Name: "team-b"},
			},
		},
		&kubeadpv1alpha1.AgentSession{
			ObjectMeta: metav1.ObjectMeta{Name: "alpha-s1", Namespace: "ns-a"},
			Spec:       kubeadpv1alpha1.AgentSessionSpec{AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "alpha"}},
		},
		&kubeadpv1alpha1.A2APolicy{
			ObjectMeta: metav1.ObjectMeta{Name: "team-team-a", Namespace: "ns-a"},
			Spec: kubeadpv1alpha1.A2APolicySpec{Rules: []kubeadpv1alpha1.A2APolicyRule{{
				Name:    "members",
				Effect:  kubeadpv1alpha1.A2APolicyEffectAllow,
				From:    &kubeadpv1alpha1.A2APrincipalSelector{Team: "team-a"},
				To:      &kubeadpv1alpha1.A2APrincipalSelector{Team: "team-a"},
				Actions: []kubeadpv1alpha1.A2APolicyAction{kubeadpv1alpha1.A2APolicyAction("send"), kubeadpv1alpha1.A2APolicyAction("reply")},
			}}},
		},
		&kubeadpv1alpha1.A2APolicy{
			ObjectMeta: metav1.ObjectMeta{Name: "guard", Namespace: "ns-a"},
			Spec: kubeadpv1alpha1.A2APolicySpec{Rules: []kubeadpv1alpha1.A2APolicyRule{{
				Name:    "no-prod",
				Effect:  kubeadpv1alpha1.A2APolicyEffectDeny,
				From:    &kubeadpv1alpha1.A2APrincipalSelector{Team: "team-a"},
				To:      &kubeadpv1alpha1.A2APrincipalSelector{Labels: map[string]string{"env": "prod"}},
				Actions: []kubeadpv1alpha1.A2APolicyAction{kubeadpv1alpha1.A2APolicyAction("send")},
			}}},
		},
	}
}

// newCanMessageHandler builds the handler over a fake cache with the given
// objects and registers the route as the server does.
func newCanMessageHandler(t *testing.T, objs ...runtime.Object) *chi.Mux {
	t.Helper()

	scheme := runtime.NewScheme()
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add scheme: %v", err)
	}
	base := ctrlfake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objs...).Build()
	cache := newCachedReader(base)
	store := a2a.NewBundleStore()
	h := NewA2ACanMessageHandler(cache, store)

	r := chi.NewRouter()
	r.Get("/api/v1/namespaces/{namespace}/a2a/can-message", h.Get)
	return r
}

func getCanMessage(t *testing.T, router *chi.Mux, query string) (int, types.A2ACanMessageResponse) {
	t.Helper()
	return getCanMessageIn(t, router, "ns-a", query)
}

func getCanMessageIn(t *testing.T, router *chi.Mux, namespace, query string) (int, types.A2ACanMessageResponse) {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/"+namespace+"/a2a/can-message"+query, nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	var resp types.A2ACanMessageResponse
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
	}
	return rec.Code, resp
}

func TestCanMessageAllowedByRule(t *testing.T) {
	router := newCanMessageHandler(t, canMessageObjects()...)
	code, resp := getCanMessage(t, router, "?from=alpha&to=alpha")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if !resp.Allowed || resp.Decision != "allowed" {
		t.Fatalf("decision = %q allowed = %v, want allowed", resp.Decision, resp.Allowed)
	}
	if resp.Rule != "ns-a/team-team-a/members" {
		t.Fatalf("rule = %q, want ns-a/team-team-a/members", resp.Rule)
	}
	if resp.Action != "send" {
		t.Fatalf("action = %q, want send", resp.Action)
	}
	if resp.From.Agent != "alpha" || resp.To.Agent != "alpha" {
		t.Fatalf("from = %+v to = %+v, want agent alpha on both", resp.From, resp.To)
	}
	if resp.Reason == "" {
		t.Fatal("reason is empty")
	}
}

func TestCanMessageDeniedByRule(t *testing.T) {
	router := newCanMessageHandler(t, canMessageObjects()...)
	// alpha (env=dev) may message team members per the team rule, but the
	// no-prod rule refuses messages to env=prod (beta): a Deny always wins.
	code, resp := getCanMessage(t, router, "?from=alpha&to=beta")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if resp.Allowed || resp.Decision != "denied_by_rule" {
		t.Fatalf("decision = %q allowed = %v, want denied_by_rule", resp.Decision, resp.Allowed)
	}
	if resp.Rule != "ns-a/guard/no-prod" {
		t.Fatalf("rule = %q, want ns-a/guard/no-prod", resp.Rule)
	}
}

func TestCanMessageDeniedByDefault(t *testing.T) {
	router := newCanMessageHandler(t, canMessageObjects()...)
	// team-b has no rule at all: no rule allows, so the default refusal wins.
	code, resp := getCanMessageIn(t, router, "ns-b", "?from=gamma&to=alpha&toNamespace=ns-a&fromNamespace=ns-a")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if resp.Allowed || resp.Decision != "denied_by_default" {
		t.Fatalf("decision = %q allowed = %v, want denied_by_default", resp.Decision, resp.Allowed)
	}
	if resp.Rule != "" {
		t.Fatalf("rule = %q, want empty", resp.Rule)
	}
	if resp.From.Namespace != "ns-b" || resp.From.Agent != "gamma" {
		t.Fatalf("from = %+v, want gamma in ns-b", resp.From)
	}
}

func TestCanMessageUnknownSenderAndReceiver(t *testing.T) {
	router := newCanMessageHandler(t, canMessageObjects()...)

	code, resp := getCanMessage(t, router, "?from=ghost&to=alpha")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if resp.Allowed || resp.Decision != "unknown_sender" {
		t.Fatalf("decision = %q, want unknown_sender", resp.Decision)
	}

	// A suspended agent is not running and resolves as unknown, like the
	// messages path would refuse it.
	suspended := canMessageObjects()
	suspended[1].(*kubeadpv1alpha1.Agent).Spec.Suspend = true
	router2 := newCanMessageHandler(t, suspended...)
	code, resp = getCanMessage(t, router2, "?from=alpha&to=beta")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if resp.Allowed || resp.Decision != "unknown_receiver" {
		t.Fatalf("decision = %q, want unknown_receiver", resp.Decision)
	}
}

func TestCanMessageSessionRun(t *testing.T) {
	router := newCanMessageHandler(t, canMessageObjects()...)
	// A session of alpha inherits the agent's team, so the team rule allows it
	// to message alpha (beta would hit the no-prod deny rule).
	code, resp := getCanMessage(t, router, "?from=alpha-s1&fromKind=session&to=alpha")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if !resp.Allowed || resp.Decision != "allowed" {
		t.Fatalf("decision = %q allowed = %v, want allowed", resp.Decision, resp.Allowed)
	}
	if resp.From.Agent != "alpha" || resp.From.Kind != "session" {
		t.Fatalf("from = %+v, want session of alpha", resp.From)
	}
}

func TestCanMessageOtherAction(t *testing.T) {
	router := newCanMessageHandler(t, canMessageObjects()...)
	// The team rule allows only send and reply: read-task falls through to the
	// default refusal.
	code, resp := getCanMessage(t, router, "?from=alpha&to=alpha&action=read-task")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if resp.Allowed || resp.Decision != "denied_by_default" {
		t.Fatalf("decision = %q, want denied_by_default", resp.Decision)
	}
	if resp.Action != "read-task" {
		t.Fatalf("action = %q, want read-task", resp.Action)
	}
}

func TestCanMessageInvalidRequests(t *testing.T) {
	router := newCanMessageHandler(t, canMessageObjects()...)

	for name, query := range map[string]string{
		"missing from":   "?to=alpha",
		"missing to":     "?from=alpha",
		"bad fromKind":   "?from=alpha&to=alpha&fromKind=peer",
		"bad toKind":     "?from=alpha&to=alpha&toKind=peer",
		"unknown action": "?from=alpha&to=alpha&action=own",
	} {
		code, _ := getCanMessage(t, router, query)
		if code != http.StatusBadRequest {
			t.Fatalf("%s: status = %d, want 400", name, code)
		}
	}
}

func TestCanMessageEmptyActionDefaultsToSend(t *testing.T) {
	router := newCanMessageHandler(t, canMessageObjects()...)
	code, resp := getCanMessage(t, router, "?from=alpha&to=alpha&action=")
	if code != http.StatusOK {
		t.Fatalf("status = %d, want 200", code)
	}
	if resp.Action != "send" {
		t.Fatalf("action = %q, want send", resp.Action)
	}
}

func TestCanMessageSnapshotError(t *testing.T) {
	// A cache whose List fails makes the snapshot fail; the endpoint answers
	// with the k8s error mapping, not a misleading answer.
	h := NewA2ACanMessageHandler(failingListReader{}, a2a.NewBundleStore())
	r := chi.NewRouter()
	r.Get("/api/v1/namespaces/{namespace}/a2a/can-message", h.Get)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/ns-a/a2a/can-message?from=alpha&to=alpha", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code == http.StatusOK {
		t.Fatalf("status = %d, want an error", rec.Code)
	}
}

// failingListReader fails every List, modelling a broken cache.
type failingListReader struct{}

func (f failingListReader) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	return context.DeadlineExceeded
}

func (f failingListReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	return context.DeadlineExceeded
}
