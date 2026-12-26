// Copyright Contributors to the kubeadp project

package oidc

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// slowDiscovery serves a discovery document that takes `delay` to answer, and counts how many
// times it was fetched. The jwks endpoint is not hit by ensure (RemoteKeySet fetches lazily on
// the first Verify), so only the discovery path needs to be present.
func slowDiscovery(t *testing.T, delay time.Duration) (*httptest.Server, *atomic.Int32, *atomic.Bool) {
	t.Helper()
	var hits atomic.Int32
	var started atomic.Bool
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/openid-configuration" {
			http.NotFound(w, r)
			return
		}
		hits.Add(1)
		started.Store(true)
		time.Sleep(delay)
		w.Header().Set("Content-Type", "application/json")
		doc := fmt.Sprintf(`{"issuer":%q,"authorization_endpoint":%q,"token_endpoint":%q,"jwks_uri":%q,`+
			`"id_token_signing_alg_values_supported":["RS256"],"end_session_endpoint":%q}`,
			srv.URL, srv.URL+"/authorize", srv.URL+"/token", srv.URL+"/jwks", srv.URL+"/logout")
		_, _ = w.Write([]byte(doc))
	}))
	t.Cleanup(srv.Close)
	return srv, &hits, &started
}

func providerFor(t *testing.T, url string) *Provider {
	t.Helper()
	p, err := New(Config{
		Issuer: url, ClientID: "kubeadp", RedirectURL: "https://dash.example.com/auth/callback",
		UsernamePrefix: "oidc:", GroupsPrefix: "oidc:",
		CookieSecrets: [][]byte{[]byte(strings.Repeat("k", 32))},
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// Concurrent ensure calls must collapse into a single discovery: one caller does the HTTP work and
// the rest share the in-flight result instead of each issuing their own request.
func TestEnsureDiscoveryRunsOnce(t *testing.T) {
	srv, hits, _ := slowDiscovery(t, 150*time.Millisecond)
	p := providerFor(t, srv.URL)
	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			errs[i] = p.ensure(context.Background())
		}(i)
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("goroutine %d: ensure = %v", i, err)
		}
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("discovery hit %d times, want 1", got)
	}
}

// A caller that arrives while a slow discovery is in flight must not wait the whole time for it:
// it bails as soon as its own context is done, while the in-flight discovery still completes for
// the caller that started it.
func TestEnsureRespectsCallerContext(t *testing.T) {
	srv, hits, started := slowDiscovery(t, 300*time.Millisecond)
	p := providerFor(t, srv.URL)

	longCtx, cancelLong := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelLong()
	done := make(chan error, 1)
	go func() { done <- p.ensure(longCtx) }()

	// Wait until the in-flight discovery has actually sent its request, so the next caller is
	// guaranteed to attach to the running flight rather than finding a finished provider.
	by := time.Now().Add(2 * time.Second)
	for !started.Load() {
		if time.Now().After(by) {
			t.Fatal("in-flight discovery did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}

	shortCtx, cancelShort := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancelShort()
	start := time.Now()
	if err := p.ensure(shortCtx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("bailing caller err = %v, want context.DeadlineExceeded", err)
	}
	if waited := time.Since(start); waited >= 100*time.Millisecond {
		t.Fatalf("bailing caller waited %v behind the slow discovery", waited)
	}

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("first caller ensure = %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("first caller did not complete the in-flight discovery")
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("discovery hit %d times, want 1", got)
	}
}

// The discovery runs independent of the caller that started it: if that
// caller's context is cancelled (a browser closes), the shared discovery must
// keep running so a later caller can still succeed, instead of failing every
// waiting login and blocking the next 5 seconds.
func TestEnsureSurvivesFirstCallerCancel(t *testing.T) {
	srv, hits, started := slowDiscovery(t, 300*time.Millisecond)
	p := providerFor(t, srv.URL)

	firstCtx, cancelFirst := context.WithCancel(context.Background())
	doneFirst := make(chan error, 1)
	go func() { doneFirst <- p.ensure(firstCtx) }()

	// Wait until the in-flight discovery has actually sent its request.
	by := time.Now().Add(2 * time.Second)
	for !started.Load() {
		if time.Now().After(by) {
			t.Fatal("in-flight discovery did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}

	// The caller that started the discovery gives up.
	cancelFirst()
	select {
	case err := <-doneFirst:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled caller err = %v, want context.Canceled", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled caller did not return")
	}

	// A later caller must still succeed: the discovery it attaches to is still
	// running (its context was cancelled, not the shared discovery's).
	if err := p.ensure(context.Background()); err != nil {
		t.Fatalf("second caller ensure = %v, want nil", err)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("discovery hit %d times, want 1", got)
	}
}
