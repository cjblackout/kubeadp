// Copyright Contributors to the KubeOpenCode project

package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTimeoutUnlessStreaming(t *testing.T) {
	mw := timeoutUnlessStreaming(50 * time.Millisecond)

	t.Run("streaming SSE paths are not cancelled by timeout", func(t *testing.T) {
		for _, path := range []string{
			"/api/v1/namespaces/default/jobs/j1/logs",
			"/api/v1/namespaces/default/jobs/j1/events",
			"/api/v1/namespaces/default/jobs/j1/export",
		} {
			var ctxErr error
			h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				time.Sleep(80 * time.Millisecond)
				ctxErr = r.Context().Err()
				w.WriteHeader(http.StatusOK)
			}))
			req := httptest.NewRequest(http.MethodGet, path, nil)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, req)
			if ctxErr != nil {
				t.Errorf("path %s: expected nil context error, got %v", path, ctxErr)
			}
		}
	})

	t.Run("regular paths are cancelled after timeout", func(t *testing.T) {
		var ctxErr error
		h := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
			ctxErr = r.Context().Err()
		}))
		req := httptest.NewRequest(http.MethodGet, "/api/v1/namespaces/default/jobs/j1", nil)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if ctxErr == nil {
			t.Fatal("expected regular path context to be cancelled by timeout")
		}
	})
}
