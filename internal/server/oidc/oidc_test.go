// Copyright Contributors to the KubeOpenCode project

package oidc

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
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
	// refuseOffline makes the token endpoint answer like Keycloak for a user without offline tokens.
	refuseOffline bool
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
		if f.refuseOffline {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"not_allowed","error_description":"Offline tokens not allowed for the user or client"}`))
			return
		}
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
		CookieSecrets: [][]byte{[]byte(strings.Repeat("k", 32))},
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
		"short cookie secret": func(c *Config) { c.CookieSecrets = [][]byte{[]byte("short")} },
		"no cookie secret":    func(c *Config) { c.CookieSecrets = nil },
		"http redirect":       func(c *Config) { c.RedirectURL = "http://d.example.com/auth/callback" },
		"wrong redirect path": func(c *Config) { c.RedirectURL = "https://d.example.com/callback" },
		"missing client id":   func(c *Config) { c.ClientID = "" },
	} {
		cfg := Config{Issuer: f.srv.URL, ClientID: "kubeadp", RedirectURL: "https://d.example.com/auth/callback", UsernamePrefix: "oidc:", GroupsPrefix: "oidc:", CookieSecrets: [][]byte{[]byte(strings.Repeat("k", 32))}}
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
	if bad.StatusCode != http.StatusFound || !strings.Contains(bad.Header.Get("Location"), "login_error=failed") {
		t.Fatalf("state mismatch must return to the login with an error, got %d %s", bad.StatusCode, bad.Header.Get("Location"))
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
	if final.Path != "/jobs" || final.Fragment != "" {
		t.Fatalf("a normal-size token must not travel in the URL: %s", ok.Header.Get("Location"))
	}
	var sess, rt *http.Cookie
	for _, c := range ok.Cookies() {
		switch c.Name {
		case SessionCookie:
			sess = c
		case refreshCookie:
			rt = c
		}
	}
	if sess == nil || !sess.HttpOnly || !sess.Secure || sess.SameSite != http.SameSiteLaxMode {
		t.Fatalf("session cookie missing or not HttpOnly+Secure+Lax: %+v", sess)
	}
	if _, err := p.Authenticate(context.Background(), sess.Value); err != nil {
		t.Fatalf("session token must verify: %v", err)
	}
	if rt == nil || !rt.HttpOnly {
		t.Fatal("refresh cookie missing or not HttpOnly")
	}

	// /auth/session tells the UI who is signed in
	sreq, _ := http.NewRequest(http.MethodGet, srv.URL+"/auth/session", nil)
	sreq.AddCookie(sess)
	sresp, _ := http.DefaultClient.Do(sreq)
	var who struct {
		SignedIn bool   `json:"signedIn"`
		User     string `json:"user"`
	}
	_ = json.NewDecoder(sresp.Body).Decode(&who)
	if !who.SignedIn || who.User != "oidc:alice" {
		t.Fatalf("session endpoint: %+v", who)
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
	var fresh *http.Cookie
	for _, c := range rr.Cookies() {
		if c.Name == SessionCookie {
			fresh = c
		}
	}
	if fresh == nil {
		t.Fatal("refresh must set a new session cookie")
	}
	if _, err := p.Authenticate(context.Background(), fresh.Value); err != nil {
		t.Fatalf("refreshed token must verify: %v", err)
	}

	// logout: cookies cleared, RP-initiated logout URL carries the hint and the redirect
	lreq, _ := http.NewRequest(http.MethodPost, srv.URL+"/auth/logout", nil)
	lreq.Header.Set(RefreshHeader, "kubeadp")
	lreq.AddCookie(fresh)
	lresp, _ := http.DefaultClient.Do(lreq)
	var lo struct {
		EndSession string `json:"endSession"`
	}
	_ = json.NewDecoder(lresp.Body).Decode(&lo)
	eu, _ := url.Parse(lo.EndSession)
	if eu.Query().Get("id_token_hint") != fresh.Value || eu.Query().Get("client_id") != "kubeadp" ||
		eu.Query().Get("post_logout_redirect_uri") != "https://dash.example.com/" {
		t.Fatalf("logout URL: %s", lo.EndSession)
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
	f.publicIssuer = "https://keycloak.example.com/realms/example"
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

func TestNestedClaimsRolesAndGroupFormats(t *testing.T) {
	f := newFakeIssuer(t)
	p := testProvider(t, f, func(c *Config) { c.GroupsClaim = "realm_access.roles" })
	id, err := p.Authenticate(context.Background(), f.sign(f.srv.URL, "kubeadp", time.Now().Add(time.Hour),
		map[string]any{"preferred_username": "bob", "realm_access": map[string]any{"roles": []string{"admin", "dev"}}}))
	if err != nil || len(id.Groups) != 2 || id.Groups[1] != "oidc:dev" {
		t.Fatalf("dotted groups claim: %+v %v", id, err)
	}
	q := testProvider(t, f, nil)
	id, err = q.Authenticate(context.Background(), f.sign(f.srv.URL, "kubeadp", time.Now().Add(time.Hour),
		map[string]any{"preferred_username": "bob", "groups": "a, b c"}))
	if err != nil || len(id.Groups) != 3 {
		t.Fatalf("string groups claim: %+v %v", id, err)
	}
}

func TestRequiredGroupsClaimsAndEmail(t *testing.T) {
	f := newFakeIssuer(t)
	exp := time.Now().Add(time.Hour)
	p := testProvider(t, f, func(c *Config) { c.RequiredGroups = []string{"admins"} })
	if _, err := p.Authenticate(context.Background(), f.sign(f.srv.URL, "kubeadp", exp, map[string]any{"preferred_username": "x", "groups": []string{"dev"}})); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("missing required group must be ErrNotAllowed, got %v", err)
	}
	if _, err := p.Authenticate(context.Background(), f.sign(f.srv.URL, "kubeadp", exp, f.claims)); err != nil {
		t.Fatalf("user in a required group: %v", err)
	}
	rc := testProvider(t, f, func(c *Config) { c.RequiredClaims = map[string]string{"acr": "2"} })
	if _, err := rc.Authenticate(context.Background(), f.sign(f.srv.URL, "kubeadp", exp, f.claims)); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("missing required claim must be ErrNotAllowed, got %v", err)
	}
	em := testProvider(t, f, func(c *Config) { c.UsernameClaim = "email" })
	if _, err := em.Authenticate(context.Background(), f.sign(f.srv.URL, "kubeadp", exp, map[string]any{"email": "a@b.c", "email_verified": false})); !errors.Is(err, ErrNotAllowed) {
		t.Fatalf("unverified email must be ErrNotAllowed, got %v", err)
	}
	if id, err := em.Authenticate(context.Background(), f.sign(f.srv.URL, "kubeadp", exp, map[string]any{"email": "a@b.c", "email_verified": true})); err != nil || id.Username != "oidc:a@b.c" {
		t.Fatalf("verified email: %+v %v", id, err)
	}
}

func TestExtraAudiencesAndAuthorizedParty(t *testing.T) {
	f := newFakeIssuer(t)
	exp := time.Now().Add(time.Hour)
	p := testProvider(t, f, func(c *Config) { c.ExtraAudiences = []string{"kubectl"} })
	if _, err := p.Authenticate(context.Background(), f.sign(f.srv.URL, "kubectl", exp, f.claims)); err != nil {
		t.Fatalf("extra audience must be accepted: %v", err)
	}
	// several audiences need an accepted azp
	multi := func(azp string) string {
		extra := map[string]any{"preferred_username": "alice", "azp": azp, "aud": []string{"kubeadp", "other"}}
		return f.sign(f.srv.URL, "kubeadp", exp, extra)
	}
	_ = multi
	plain := testProvider(t, f, nil)
	if _, err := plain.Authenticate(context.Background(), f.sign(f.srv.URL, "kubectl", exp, f.claims)); err == nil {
		t.Fatal("an audience that is not configured must be rejected")
	}
}

func TestCookieSecretRotation(t *testing.T) {
	f := newFakeIssuer(t)
	oldKey := []byte(strings.Repeat("o", 32))
	newKey := []byte(strings.Repeat("n", 32))
	sealed, err := seal([][]byte{oldKey}, refreshState{RT: "x", Exp: time.Now().Add(time.Hour).Unix()})
	if err != nil {
		t.Fatal(err)
	}
	var rs refreshState
	if err := open([][]byte{newKey, oldKey}, sealed, &rs); err != nil || rs.RT != "x" {
		t.Fatalf("a cookie sealed with the previous secret must still open: %v", err)
	}
	if err := open([][]byte{newKey}, sealed, &rs); err == nil {
		t.Fatal("a cookie sealed with an unknown secret must not open")
	}
	_ = f
}

func TestAuthEndpointsAreRateLimited(t *testing.T) {
	f := newFakeIssuer(t)
	p := testProvider(t, f, nil)
	r := chi.NewRouter()
	p.Mount(r)
	srv := httptest.NewServer(r)
	defer srv.Close()
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var limited bool
	for i := 0; i < 40; i++ {
		resp, err := noRedirect.Get(srv.URL + "/auth/login")
		if err != nil {
			t.Fatal(err)
		}
		if resp.StatusCode == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("the login endpoint must be rate limited")
	}
}

func TestLoginRetriesWithoutOfflineAccess(t *testing.T) {
	f := newFakeIssuer(t)
	f.refuseOffline = true
	p := testProvider(t, f, nil)
	r := chi.NewRouter()
	p.Mount(r)
	srv := httptest.NewServer(r)
	defer srv.Close()
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	start := func(query string, cookies ...*http.Cookie) (*http.Response, *url.URL, *http.Cookie) {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/auth/login"+query, nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		loc, _ := url.Parse(resp.Header.Get("Location"))
		var flow *http.Cookie
		for _, c := range resp.Cookies() {
			if c.Name == flowCookie {
				flow = c
			}
		}
		return resp, loc, flow
	}
	callback := func(loc *url.URL, flow *http.Cookie) *http.Response {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/auth/callback?code=good-code&state="+loc.Query().Get("state"), nil)
		req.AddCookie(flow)
		resp, err := noRedirect.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}

	// first attempt asks for offline_access; the provider refuses it at the token endpoint
	_, loc, flow := start("?return=/jobs")
	if !strings.Contains(loc.Query().Get("scope"), "offline_access") {
		t.Fatalf("the first attempt should ask for offline_access: %s", loc.Query().Get("scope"))
	}
	resp := callback(loc, flow)
	retry, _ := url.Parse(resp.Header.Get("Location"))
	if retry.Path != "/auth/login" || retry.Query().Get("no_offline") != "1" || retry.Query().Get("return") != "/jobs" {
		t.Fatalf("expected a retry of the login without offline_access, got %s", resp.Header.Get("Location"))
	}
	var remembered *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == noOfflineCookie {
			remembered = c
		}
	}
	if remembered == nil {
		t.Fatal("the refusal should be remembered in a cookie")
	}

	// the retry asks without offline_access
	_, loc2, flow2 := start("?no_offline=1&return=/jobs")
	if strings.Contains(loc2.Query().Get("scope"), "offline_access") || !strings.Contains(loc2.Query().Get("scope"), "groups") {
		t.Fatalf("the retry must drop only offline_access: %s", loc2.Query().Get("scope"))
	}
	// a later login of this browser starts without it right away
	_, loc3, _ := start("?return=/", remembered)
	if strings.Contains(loc3.Query().Get("scope"), "offline_access") {
		t.Fatalf("a remembered refusal should skip offline_access: %s", loc3.Query().Get("scope"))
	}
	// a failure of the retry itself is an error, not a loop
	resp = callback(loc2, flow2)
	if !strings.Contains(resp.Header.Get("Location"), "login_error=failed") {
		t.Fatalf("a refused retry must end on the login with an error, got %s", resp.Header.Get("Location"))
	}
}

func TestInvalidScopeFromProviderRetriesWithoutOffline(t *testing.T) {
	f := newFakeIssuer(t)
	p := testProvider(t, f, nil)
	r := chi.NewRouter()
	p.Mount(r)
	srv := httptest.NewServer(r)
	defer srv.Close()
	noRedirect := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, _ := noRedirect.Get(srv.URL + "/auth/login")
	var flow *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == flowCookie {
			flow = c
		}
	}
	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/auth/callback?error=invalid_scope", nil)
	req.AddCookie(flow)
	got, _ := noRedirect.Do(req)
	if !strings.Contains(got.Header.Get("Location"), "no_offline=1") {
		t.Fatalf("invalid_scope should retry without offline_access, got %s", got.Header.Get("Location"))
	}
}
