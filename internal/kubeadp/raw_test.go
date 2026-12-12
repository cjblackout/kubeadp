// Copyright Contributors to the kubeadp project

package kubeadp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestClient_DoRaw(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/jobs" {
			t.Fatalf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"j1"}`))
	}))
	defer srv.Close()

	c, err := New(srv.URL, "")
	if err != nil {
		t.Fatalf("New error: %v", err)
	}
	status, body, err := c.DoRaw(context.Background(), http.MethodPost, "/api/v1/jobs", map[string]string{"project": "p"})
	if err != nil {
		t.Fatalf("DoRaw error: %v", err)
	}
	if status != http.StatusCreated || string(body) != `{"id":"j1"}` {
		t.Fatalf("unexpected response: %d %s", status, string(body))
	}
}
