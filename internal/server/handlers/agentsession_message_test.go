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
