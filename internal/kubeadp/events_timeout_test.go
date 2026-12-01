// Copyright Contributors to the KubeOpenCode project

package kubeadp

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestEventsStreamNotKilledByClientTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "streaming unsupported", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "event: log\ndata: {\"text\":\"first\"}\n\n")
		flusher.Flush()

		time.Sleep(120 * time.Millisecond)
		_, _ = fmt.Fprint(w, "event: log\ndata: {\"text\":\"second\"}\n\n")
		flusher.Flush()
	}))
	defer srv.Close()

	c, err := New(srv.URL, "tok", WithHTTPClient(&http.Client{Timeout: 50 * time.Millisecond}))
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	ch, err := c.Events(ctx, "job-1")
	if err != nil {
		t.Fatalf("Events failed: %v", err)
	}

	var received []string
	for ev := range ch {
		received = append(received, ev.Text)
	}
	if len(received) != 2 || received[0] != "first" || received[1] != "second" {
		t.Fatalf("expected [first second], got %v", received)
	}
}
