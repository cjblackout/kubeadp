// Copyright Contributors to the kubeadp project

package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"k8s.io/client-go/kubernetes/fake"
	crfake "sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// A malformed or empty session message is the caller's mistake: 400, never 500.
func TestSessionMessageRejectsBadBodiesWith400(t *testing.T) {
	h := NewAgentSessionHandler(crfake.NewClientBuilder().WithScheme(newTestScheme()).Build(), fake.NewSimpleClientset(), "cluster.local")
	for name, body := range map[string]string{
		"not json":   `{"text":`,
		"empty text": `{}`,
		"blank text": `{"text":"   "}`,
		"wrong key":  `{"message":"hi"}`,
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(body))
			rctx := chi.NewRouteContext()
			rctx.URLParams.Add("namespace", "default")
			rctx.URLParams.Add("name", "s")
			req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
			w := httptest.NewRecorder()
			h.Message(w, req)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status %d, want 400: %s", w.Code, w.Body.String())
			}
		})
	}
}

// A session that was created a moment ago is unknown to its agent: a start or
// stop is stored in its spec instead of being answered "not found".
func TestSessionActionBeforeTheAgentKnowsTheSession(t *testing.T) {
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"code":"session_not_found","error":"session not found"}`))
	}))
	defer daemon.Close()
	session, agent, secret := newTestObjects("orch", "s1")
	agent.Status.URL = daemon.URL
	c := crfake.NewClientBuilder().WithScheme(newTestScheme()).WithObjects(session, agent, secret).Build()
	h := NewAgentSessionHandler(c, fake.NewSimpleClientset(), "cluster.local")

	for _, step := range []struct {
		action    http.HandlerFunc
		name      string
		want      int
		suspended bool
	}{
		{h.Stop, session.Name, http.StatusOK, true},
		{h.Start, session.Name, http.StatusOK, false},
		{h.Start, "unknown", http.StatusNotFound, false},
	} {
		req := httptest.NewRequest(http.MethodPost, "/x", nil)
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("namespace", session.Namespace)
		rctx.URLParams.Add("name", step.name)
		w := httptest.NewRecorder()
		step.action(w, req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx)))
		if w.Code != step.want {
			t.Fatalf("status %d, want %d: %s", w.Code, step.want, w.Body.String())
		}
		var got kubeadpv1alpha1.AgentSession
		if err := c.Get(context.Background(), clientKey(session.Namespace, session.Name), &got); err != nil {
			t.Fatal(err)
		}
		if got.Spec.Suspended != step.suspended {
			t.Errorf("suspended = %v, want %v", got.Spec.Suspended, step.suspended)
		}
	}
}
