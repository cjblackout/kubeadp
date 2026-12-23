// Copyright Contributors to the kubeadp project

package oidc

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// tokenFake is an identity provider whose discovery always succeeds and whose
// token endpoint behaves per the test: it can answer a fixed status/body, block
// (a timeout), or be pointed at a dead address (a refused connection).
type tokenFake struct {
	srv *httptest.Server
	// docTokenURL, when set, is the token_endpoint advertised in the discovery
	// document. Pointing it at a dead address simulates a refused connection.
	docTokenURL string
	// tokenStatus/tokenBody is what the local token endpoint answers.
	tokenStatus int
	tokenBody   string
	// tokenBlock makes the token endpoint block until the request is done, so a
	// bounded caller context turns it into a timeout.
	tokenBlock bool
	// discoveryFail makes the discovery endpoint answer 500 (a downed provider).
	discoveryFail bool
	// discoveryHits counts discovery document fetches.
	discoveryHits int32
	// jwksFail makes the signing-key endpoint answer 500 (a downed provider), so
	// a refresh cannot fetch the keys to verify the returned ID token.
	jwksFail bool
}

func newTokenFake(t *testing.T) *tokenFake {
	t.Helper()
	f := &tokenFake{tokenStatus: http.StatusOK}
	mux := http.NewServeMux()
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&f.discoveryHits, 1)
		if f.discoveryFail {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		tokenURL := f.srv.URL + "/token"
		if f.docTokenURL != "" {
			tokenURL = f.docTokenURL
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": f.srv.URL, "authorization_endpoint": f.srv.URL + "/authorize",
			"token_endpoint": tokenURL, "jwks_uri": f.srv.URL + "/jwks",
			"id_token_signing_alg_values_supported": []string{"RS256"}, "end_session_endpoint": f.srv.URL + "/logout",
		})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		if f.tokenBlock {
			// Simulate a provider slower than the caller's deadline. Bound the
			// block so a client that aborts without the server noticing cannot
			// leak this handler and hang the server's Close (which would take
			// down the whole test binary).
			select {
			case <-r.Context().Done():
			case <-time.After(2 * time.Second):
			}
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(f.tokenStatus)
		_, _ = w.Write([]byte(f.tokenBody))
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if f.jwksFail {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("down"))
			return
		}
		_, _ = w.Write([]byte(`{"keys":[]}`))
	})
	return f
}

// refreshProvider builds a Provider in front of the fake, with discovery already
// performed so the refresh reaches the token request.
func refreshProvider(t *testing.T, f *tokenFake) *Provider {
	t.Helper()
	p, err := New(Config{
		Issuer: f.srv.URL, ClientID: "kubeadp", RedirectURL: "https://dash.example.com/auth/callback",
		UsernamePrefix: "oidc:", GroupsPrefix: "oidc:",
		CookieSecrets: [][]byte{[]byte(strings.Repeat("k", 32))},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.ensure(context.Background()); err != nil {
		t.Fatalf("discovery must succeed: %v", err)
	}
	return p
}

// refreshRequest builds a /auth/refresh request carrying a valid refresh cookie.
func refreshRequest(t *testing.T, p *Provider, ctx context.Context) *http.Request {
	t.Helper()
	rs := refreshState{RT: "rt-1", Start: time.Now().Unix(), Exp: time.Now().Add(time.Hour).Unix()}
	sealed, err := seal(p.cfg.CookieSecrets, rs)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, "/auth/refresh", nil)
	req.Header.Set(RefreshHeader, "kubeadp")
	req.AddCookie(&http.Cookie{Name: refreshCookie, Value: sealed})
	return req.WithContext(ctx)
}

// cookieCleared reports whether the response clears the named cookie (MaxAge < 0).
func cookieCleared(w *httptest.ResponseRecorder, name string) bool {
	for _, c := range w.Result().Cookies() {
		if c.Name == name {
			return c.MaxAge < 0
		}
	}
	return false
}

// TestRefreshKeepsSessionOnProviderOutage verifies that a timeout, a refused
// connection, a 5xx, a 408 or a 429 from the provider keeps the session: the
// answer is a 503 with the machine code and Retry-After, and no cookie is
// cleared. Only a grant refusal ends the session.
func TestRefreshKeepsSessionOnProviderOutage(t *testing.T) {
	for _, tc := range []struct {
		name       string
		setup      func(f *tokenFake)
		ctxTimeout bool
	}{
		{"server error 500", func(f *tokenFake) {
			f.tokenStatus = http.StatusInternalServerError
			f.tokenBody = `{"error":"server_error"}`
		}, false},
		{"too many requests 429", func(f *tokenFake) { f.tokenStatus = http.StatusTooManyRequests; f.tokenBody = `{"error":"slow_down"}` }, false},
		{"request timeout 408", func(f *tokenFake) { f.tokenStatus = http.StatusRequestTimeout; f.tokenBody = `{"error":"timeout"}` }, false},
		{"timeout", func(f *tokenFake) { f.tokenBlock = true }, true},
		{"refused connection", func(f *tokenFake) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			f.docTokenURL = "http://" + ln.Addr().String() + "/token"
			_ = ln.Close()
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newTokenFake(t)
			tc.setup(f)
			p := refreshProvider(t, f)

			var ctx context.Context = context.Background()
			if tc.ctxTimeout {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 300*time.Millisecond)
				defer cancel()
			}
			req := refreshRequest(t, p, ctx)
			w := httptest.NewRecorder()
			p.handleRefresh(w, req)

			if w.Code != http.StatusServiceUnavailable {
				t.Fatalf("status = %d, want 503: %s", w.Code, w.Body.String())
			}
			if w.Header().Get("Retry-After") == "" {
				t.Fatal("a 503 must carry Retry-After")
			}
			var body struct {
				Code string `json:"code"`
			}
			if err := json.NewDecoder(w.Body).Decode(&body); err != nil || body.Code != "identity_provider_unavailable" {
				t.Fatalf("body = %q, want code identity_provider_unavailable", w.Body.String())
			}
			if cookieCleared(w, refreshCookie) || cookieCleared(w, SessionCookie) {
				t.Fatal("an outage must not clear the session cookies")
			}
		})
	}
}

// TestRefreshEndsSessionOnGrantRefusal verifies that only a 4xx answer of the
// provider that refuses the grant (here 400 invalid_grant) ends the session: the
// cookies are cleared and the answer is 401.
func TestRefreshEndsSessionOnGrantRefusal(t *testing.T) {
	f := newTokenFake(t)
	f.tokenStatus = http.StatusBadRequest
	f.tokenBody = `{"error":"invalid_grant","error_description":"the refresh token was revoked"}`
	p := refreshProvider(t, f)

	req := refreshRequest(t, p, context.Background())
	w := httptest.NewRecorder()
	p.handleRefresh(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401: %s", w.Code, w.Body.String())
	}
	if !cookieCleared(w, refreshCookie) || !cookieCleared(w, SessionCookie) {
		t.Fatal("a refused grant must clear the session cookies")
	}
}

// TestConfigReportsProviderAvailability verifies /auth/config reports the
// provider state from the server's own probe, and that a downed provider is
// reported as unavailable without failing the endpoint.
func TestConfigReportsProviderAvailability(t *testing.T) {
	f := newTokenFake(t)
	p := refreshProvider(t, f)

	w := httptest.NewRecorder()
	p.handleConfig(w, httptest.NewRequest(http.MethodGet, "/auth/config", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("config status = %d, want 200", w.Code)
	}
	var cfg struct {
		Enabled           bool  `json:"enabled"`
		ProviderAvailable bool  `json:"providerAvailable"`
		ProviderCheckedAt int64 `json:"providerCheckedAt"`
	}
	if err := json.NewDecoder(w.Body).Decode(&cfg); err != nil {
		t.Fatalf("config body: %v (%s)", err, w.Body.String())
	}
	if !cfg.Enabled || !cfg.ProviderAvailable {
		t.Fatalf("an up provider must be reported available: %+v", cfg)
	}
	if cfg.ProviderCheckedAt == 0 {
		t.Fatal("the report must carry the time of the last probe")
	}
}

// TestConfigProbesAtMostOncePerWindow verifies the server does not hammer a
// downed provider: the first probe fetches discovery, and a second probe inside
// the cache window returns the cached state without another discovery fetch.
func TestConfigProbesAtMostOncePerWindow(t *testing.T) {
	f := newTokenFake(t)
	f.discoveryFail = true
	p, err := New(Config{
		Issuer: f.srv.URL, ClientID: "kubeadp", RedirectURL: "https://dash.example.com/auth/callback",
		UsernamePrefix: "oidc:", GroupsPrefix: "oidc:",
		CookieSecrets: [][]byte{[]byte(strings.Repeat("k", 32))},
	})
	if err != nil {
		t.Fatal(err)
	}

	avail1, _ := p.probeAvailability(context.Background())
	if avail1 {
		t.Fatal("a downed provider must be reported unavailable")
	}
	avail2, _ := p.probeAvailability(context.Background())
	if avail2 {
		t.Fatal("the cached state must stay unavailable")
	}
	if got := atomic.LoadInt32(&f.discoveryHits); got != 1 {
		t.Fatalf("discovery fetched %d times for two probes in one window, want 1", got)
	}
}

// forceProbeStale ages the probe cache past its window so the next probe is real.
func forceProbeStale(p *Provider) {
	p.availMu.Lock()
	p.availAt = time.Now().Add(-availabilityCache - time.Second)
	p.availMu.Unlock()
}

// TestConfigAvailabilityFollowsProviderState verifies the sign-in page's report
// tracks a running provider: it is available, becomes unavailable when the
// provider goes down, and available again once it returns. A one-time discovery
// (ensure) would keep reporting it as available forever; only a real probe does.
func TestConfigAvailabilityFollowsProviderState(t *testing.T) {
	f := newTokenFake(t)
	p := refreshProvider(t, f)

	ok, _ := p.probeAvailability(context.Background())
	if !ok {
		t.Fatal("an up provider must be reported available")
	}

	forceProbeStale(p)
	f.discoveryFail = true
	ok, _ = p.probeAvailability(context.Background())
	if ok {
		t.Fatal("a downed provider must be reported unavailable after it was reached")
	}

	forceProbeStale(p)
	f.discoveryFail = false
	ok, _ = p.probeAvailability(context.Background())
	if !ok {
		t.Fatal("a returned provider must be reported available again")
	}
}

// TestConfigConcurrentProbesShareOneRequest verifies that a burst of sign-in-page
// checks (ten concurrent /auth/config callers) issues exactly one request to the
// provider: the probe is shared, not run per caller.
func TestConfigConcurrentProbesShareOneRequest(t *testing.T) {
	f := newTokenFake(t)
	p := refreshProvider(t, f)
	atomic.StoreInt32(&f.discoveryHits, 0) // ignore the initial discovery fetch
	forceProbeStale(p)

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = p.probeAvailability(context.Background())
		}()
	}
	wg.Wait()

	if got := atomic.LoadInt32(&f.discoveryHits); got != 1 {
		t.Fatalf("10 concurrent probes issued %d discovery requests, want exactly 1", got)
	}
}

// TestProbeCancelledCallerDoesNotRecordOutage verifies a caller whose connection
// drops (cancelled context) does not record a false outage: the probe runs on a
// context independent of the caller and records the provider's true state (up).
func TestProbeCancelledCallerDoesNotRecordOutage(t *testing.T) {
	f := newTokenFake(t) // the provider is up
	p, err := New(Config{
		Issuer: f.srv.URL, ClientID: "kubeadp", RedirectURL: "https://dash.example.com/auth/callback",
		UsernamePrefix: "oidc:", GroupsPrefix: "oidc:",
		CookieSecrets: [][]byte{[]byte(strings.Repeat("k", 32))},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _ = p.probeAvailability(ctx)

	// A fresh caller must still see the provider as available.
	ok, _ := p.probeAvailability(context.Background())
	if !ok {
		t.Fatal("a cancelled caller recorded an outage for a provider that is up")
	}
}

// TestRefreshKeepsSessionWhenKeysUnreachable verifies that when the token
// request succeeds but the signing keys cannot be fetched, the refresh answers
// 503 (not 401), keeps the cookies, and stores the rotated refresh token so the
// next refresh does not reuse a spent token.
func TestRefreshKeepsSessionWhenKeysUnreachable(t *testing.T) {
	f := newTokenFake(t)
	f.tokenStatus = http.StatusOK
	f.tokenBody = `{"access_token":"at","id_token":"not-a-real-token","refresh_token":"rt-2","expires_in":3600}`
	f.jwksFail = true
	p := refreshProvider(t, f)

	req := refreshRequest(t, p, context.Background())
	w := httptest.NewRecorder()
	p.handleRefresh(w, req)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503: %s", w.Code, w.Body.String())
	}
	if cookieCleared(w, refreshCookie) || cookieCleared(w, SessionCookie) {
		t.Fatal("an unreachable key endpoint must not clear the session cookies")
	}
	rotated := false
	for _, c := range w.Result().Cookies() {
		if c.Name != refreshCookie {
			continue
		}
		var rs refreshState
		if err := open(p.cfg.CookieSecrets, c.Value, &rs); err == nil && rs.RT == "rt-2" {
			rotated = true
		}
	}
	if !rotated {
		t.Fatal("the rotated refresh token must be stored in the cookie before the 503")
	}
}
