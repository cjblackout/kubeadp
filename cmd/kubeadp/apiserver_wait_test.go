// Copyright Contributors to the kubeadp project

package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/rest"
)

func fastBackoff(t *testing.T) {
	t.Helper()
	old := apiServerBackoff
	apiServerBackoff = wait.Backoff{Duration: time.Millisecond, Factor: 1, Steps: 1}
	t.Cleanup(func() { apiServerBackoff = old })
}

func TestWaitForAPIServerRetriesUntilItAnswers(t *testing.T) {
	fastBackoff(t)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) < 4 {
			http.Error(w, "starting", http.StatusBadGateway)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"major":"1","minor":"34"}`))
	}))
	defer srv.Close()

	if err := waitForAPIServer(context.Background(), &rest.Config{Host: srv.URL}, "0"); err != nil {
		t.Fatalf("waitForAPIServer: %v", err)
	}
	if got := calls.Load(); got != 4 {
		t.Fatalf("calls = %d, want 4", got)
	}
}

func TestWaitForAPIServerAcceptsARefusedCaller(t *testing.T) {
	fastBackoff(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "no", http.StatusForbidden)
	}))
	defer srv.Close()
	if err := waitForAPIServer(context.Background(), &rest.Config{Host: srv.URL}, "0"); err != nil {
		t.Fatalf("a server that answers is reachable, got %v", err)
	}
}

func TestWaitForAPIServerStopsWithTheContext(t *testing.T) {
	fastBackoff(t)
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := waitForAPIServer(ctx, &rest.Config{Host: srv.URL}, "0"); err == nil {
		t.Fatal("expected an error for an unreachable server")
	}
}

func TestWaitingProbesAreAliveButNotReady(t *testing.T) {
	for path, want := range map[string]int{"/healthz": http.StatusOK, "/readyz": http.StatusServiceUnavailable} {
		rec := httptest.NewRecorder()
		waitingProbes().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		if rec.Code != want {
			t.Errorf("%s = %d, want %d", path, rec.Code, want)
		}
	}
}
