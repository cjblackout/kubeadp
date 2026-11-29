// Copyright Contributors to the KubeOpenCode project

package oidc

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	jose "github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
)

type fakeIssuer struct {
	t       *testing.T
	srv     *httptest.Server
	key     *rsa.PrivateKey
	claims  map[string]any // extra claims of issued tokens
	refresh atomic.Int32
	// publicIssuer, when set, is the issuer the discovery document claims.
	publicIssuer string
}

func newFakeIssuer(t *testing.T) *fakeIssuer {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeIssuer{t: t, key: key, claims: map[string]any{"preferred_username": "alice", "groups": []string{"admins", "dev"}}}
	mux := http.NewServeMux()
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		iss := f.srv.URL
		if f.publicIssuer != "" {
			iss = f.publicIssuer
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer": iss, "authorization_endpoint": f.srv.URL + "/authorize", "token_endpoint": f.srv.URL + "/token",
			"jwks_uri": f.srv.URL + "/jwks", "id_token_signing_alg_values_supported": []string{"RS256"},
			"end_session_endpoint": f.srv.URL + "/logout",
		})
	})
	mux.HandleFunc("/jwks", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{Key: &key.PublicKey, KeyID: "k1", Algorithm: "RS256", Use: "sig"}}})
	})
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		nonce := ""
		if r.Form.Get("grant_type") == "authorization_code" {
			if r.Form.Get("code") != "good-code" || r.Form.Get("code_verifier") == "" {
				http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
				return
			}
			nonce = f.srv.URL // replaced below by the test through claims["nonce"]
			if n, ok := f.claims["nonce"].(string); ok {
				nonce = n
			}
		} else if r.Form.Get("refresh_token") != "rt-1" && r.Form.Get("refresh_token") != "rt-2" {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		_ = nonce
		f.refresh.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token": "at", "token_type": "Bearer", "expires_in": 3600,
			"refresh_token": "rt-2", "id_token": f.sign(f.srv.URL, "kubeadp", time.Now().Add(time.Hour), f.claims),
		})
	})
	return f
}

func (f *fakeIssuer) sign(iss, aud string, exp time.Time, extra map[string]any) string {
	return f.signWith(f.key, iss, aud, exp, extra)
}

func (f *fakeIssuer) signWith(key *rsa.PrivateKey, iss, aud string, exp time.Time, extra map[string]any) string {
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: key}, (&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "k1"))
	if err != nil {
		f.t.Fatal(err)
	}
	std := jwt.Claims{Issuer: iss, Subject: "sub-1", Audience: jwt.Audience{aud}, Expiry: jwt.NewNumericDate(exp), IssuedAt: jwt.NewNumericDate(time.Now())}
	tok, err := jwt.Signed(signer).Claims(std).Claims(extra).Serialize()
	if err != nil {
		f.t.Fatal(err)
	}
	return tok
}

func testProvider(t *testing.T, f *fakeIssuer, mod func(*Config)) *Provider {
	t.Helper()
	cfg := Config{
		Issuer: f.srv.URL, ClientID: "kubeadp", RedirectURL: "https://dash.example.com/auth/callback",
		Scopes: []string{"profile", "groups", "offline_access"}, UsernamePrefix: "oidc:", GroupsPrefix: "oidc:",
		CookieSecret: []byte(strings.Repeat("k", 32)),
	}
	if mod != nil {
		mod(&cfg)
	}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNewRejectsUnsafeConfig(t *testing.T) {
	f := newFakeIssuer(t)
	for name, mod := range map[string]func(*Config){
		"empty user prefix":   func(c *Config) { c.UsernamePrefix = "" },
		"empty group prefix":  func(c *Config) { c.GroupsPrefix = "" },
		"system prefix":       func(c *Config) { c.GroupsPrefix = "system:" },
		"kube prefix":         func(c *Config) { c.UsernamePrefix = "kube-" },
		"short cookie secret": func(c *Config) { c.CookieSecret = []byte("short") },
		"missing client id":   func(c *Config) { c.ClientID = "" },
	} {
		cfg := Config{Issuer: f.srv.URL, ClientID: "kubeadp", UsernamePrefix: "oidc:", GroupsPrefix: "oidc:", CookieSecret: []byte(strings.Repeat("k", 32))}
		mod(&cfg)
		if _, err := New(cfg); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestAuthenticateMapsClaimsWithPrefixes(t *testing.T) {
	f := newFakeIssuer(t)
	p := testProvider(t, f, nil)
	id, err := p.Authenticate(context.Background(), f.sign(f.srv.URL, "kubeadp", time.Now().Add(time.Hour), f.claims))
	if err != nil {
		t.Fatal(err)
	}
	if id.Username != "oidc:alice" || len(id.Groups) != 2 || id.Groups[0] != "oidc:admins" {
		t.Fatalf("unexpected identity %+v", id)
	}

	// A token cannot claim a built-in group: every name is prefixed.
	id, err = p.Authenticate(context.Background(), f.sign(f.srv.URL, "kubeadp", time.Now().Add(time.Hour),
		map[string]any{"preferred_username": "system:admin", "groups": []string{"system:masters"}}))
	if err != nil {
		t.Fatal(err)
	}
	if id.Username != "oidc:system:admin" || id.Groups[0] != "oidc:system:masters" {
		t.Fatalf("built-in identities must stay prefixed: %+v", id)
	}
}

func TestAuthenticateAllowedGroupsFilter(t *testing.T) {
	f := newFakeIssuer(t)
	p := testProvider(t, f, func(c *Config) { c.AllowedGroups = []string{"dev"} })
	id, err := p.Authenticate(context.Background(), f.sign(f.srv.URL, "kubeadp", time.Now().Add(time.Hour), f.claims))
	if err != nil {
		t.Fatal(err)
	}
	if len(id.Groups) != 1 || id.Groups[0] != "oidc:dev" {
		t.Fatalf("allowlist not applied: %+v", id.Groups)
	}
}

func TestAuthenticateRejectsBadTokens(t *testing.T) {
	f := newFakeIssuer(t)
	p := testProvider(t, f, nil)
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	cases := map[string]string{
		"wrong audience": f.sign(f.srv.URL, "someone-else", time.Now().Add(time.Hour), f.claims),
		"expired":        f.sign(f.srv.URL, "kubeadp", time.Now().Add(-time.Hour), f.claims),
		"wrong issuer":   f.sign("https://evil.example.com", "kubeadp", time.Now().Add(time.Hour), f.claims),
		"foreign key":    f.signWith(other, f.srv.URL, "kubeadp", time.Now().Add(time.Hour), f.claims),
		"garbage":        "not.a.jwt",
	}
	for name, tok := range cases {
		if _, err := p.Authenticate(context.Background(), tok); err == nil {
			t.Errorf("%s: token must be rejected", name)
		}
	}
}

func TestHandlesRoutesOnlyOwnIssuer(t *testing.T) {
	f := newFakeIssuer(t)
	p := testProvider(t, f, nil)
	if !p.Handles(f.sign(f.srv.URL, "kubeadp", time.Now().Add(time.Hour), f.claims)) {
		t.Error("own issuer must be handled")
	}
	if p.Handles(f.sign("https://kubernetes.default.svc", "kubeadp", time.Now().Add(time.Hour), f.claims)) {
		t.Error("ServiceAccount-style tokens must go to TokenReview")
	}
	if p.Handles("opaque-token") {
		t.Error("opaque tokens must go to TokenReview")
	}
}

func TestLoginCallbackRefreshFlow(t *testing.T) {
	f := newFakeIssuer(t)
	p := testProvider(t, f, nil)
	r := chi.NewRouter()
	p.Mount(r)
	srv := httptest.NewServer(r)
	defer srv.Close()
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	// login: redirects to the issuer with PKCE and a nonce, sets the flow cookie
	resp, err := noRedirect.Get(srv.URL + "/auth/login?return=/jobs")
	if err != nil {
		t.Fatal(err)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	if resp.StatusCode != http.StatusFound || loc.Query().Get("code_challenge_method") != "S256" || loc.Query().Get("nonce") == "" {
		t.Fatalf("bad login redirect: %d %s", resp.StatusCode, resp.Header.Get("Location"))
	}
	var flow *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == flowCookie {
			flow = c
		}
	}
	if flow == nil || !flow.HttpOnly || !flow.Secure {
		t.Fatalf("flow cookie missing or not HttpOnly+Secure: %+v", flow)
	}
	f.claims["nonce"] = loc.Query().Get("nonce")

	// callback with a wrong state is refused
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/auth/callback?code=good-code&state=wrong", nil)
	req.AddCookie(flow)
	bad, _ := noRedirect.Do(req)
	if bad.StatusCode != http.StatusBadRequest {
		t.Fatalf("state mismatch must be 400, got %d", bad.StatusCode)
	}

	// callback with the right state: token in the fragment, refresh cookie set
	req, _ = http.NewRequest(http.MethodGet, srv.URL+"/auth/callback?code=good-code&state="+loc.Query().Get("state"), nil)
	req.AddCookie(flow)
	ok, err := noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if ok.StatusCode != http.StatusFound {
		b, _ := io.ReadAll(ok.Body)
		t.Fatalf("callback status %d: %s", ok.StatusCode, b)
	}
	final, _ := url.Parse(ok.Header.Get("Location"))
	frag, _ := url.ParseQuery(final.Fragment)
	if final.Path != "/jobs" || frag.Get("kubeadp_token") == "" {
		t.Fatalf("unexpected final redirect %s", ok.Header.Get("Location"))
	}
	if _, err := p.Authenticate(context.Background(), frag.Get("kubeadp_token")); err != nil {
		t.Fatalf("issued token must verify: %v", err)
	}
	var rt *http.Cookie
	for _, c := range ok.Cookies() {
		if c.Name == refreshCookie {
			rt = c
		}
	}
	if rt == nil || !rt.HttpOnly {
		t.Fatal("refresh cookie missing or not HttpOnly")
	}

	// refresh needs the marker header, then returns a new token
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/auth/refresh", nil)
	req.AddCookie(rt)
	noHdr, _ := http.DefaultClient.Do(req)
	if noHdr.StatusCode != http.StatusBadRequest {
		t.Fatalf("refresh without %s must be 400, got %d", RefreshHeader, noHdr.StatusCode)
	}
	req.Header.Set(RefreshHeader, "kubeadp")
	rr, err := http.DefaultClient.Do(req)
	if err != nil || rr.StatusCode != http.StatusOK {
		t.Fatalf("refresh failed: %v %v", err, rr)
	}
	var body struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(rr.Body).Decode(&body)
	if _, err := p.Authenticate(context.Background(), body.Token); err != nil {
		t.Fatalf("refreshed token must verify: %v", err)
	}

	// a tampered refresh cookie is refused
	req, _ = http.NewRequest(http.MethodPost, srv.URL+"/auth/refresh", nil)
	req.Header.Set(RefreshHeader, "kubeadp")
	req.AddCookie(&http.Cookie{Name: refreshCookie, Value: rt.Value + "x"})
	tampered, _ := http.DefaultClient.Do(req)
	if tampered.StatusCode != http.StatusUnauthorized {
		t.Fatalf("tampered cookie must be 401, got %d", tampered.StatusCode)
	}
}

func TestSafeReturn(t *testing.T) {
	for in, want := range map[string]string{
		"": "/", "/jobs": "/jobs", "//evil.com": "/", "https://evil.com": "/", "/\\evil": "/", "jobs": "/",
	} {
		if got := safeReturn(in); got != want {
			t.Errorf("safeReturn(%q)=%q want %q", in, got, want)
		}
	}
}

func TestDiscoveryURLWithDifferentPublicIssuer(t *testing.T) {
	f := newFakeIssuer(t)
	f.publicIssuer = "https://keycloak.example.com/realms/homelab"
	p := testProvider(t, f, func(c *Config) {
		c.Issuer = f.publicIssuer
		c.DiscoveryURL = f.srv.URL
	})
	tok := f.sign(f.publicIssuer, "kubeadp", time.Now().Add(time.Hour), f.claims)
	if !p.Handles(tok) {
		t.Fatal("a token of the public issuer must be handled")
	}
	id, err := p.Authenticate(context.Background(), tok)
	if err != nil {
		t.Fatalf("token with the public issuer must verify via the internal discovery URL: %v", err)
	}
	if id.Username != "oidc:alice" {
		t.Fatalf("unexpected identity %+v", id)
	}
	// without DiscoveryURL the mismatching document is refused
	bad := testProvider(t, f, func(c *Config) { c.Issuer = f.publicIssuer })
	if _, err := bad.Authenticate(context.Background(), tok); err == nil {
		t.Fatal("discovery from the wrong address must fail without --oidc-discovery-url")
	}
}
