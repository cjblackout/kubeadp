// Copyright Contributors to the KubeOpenCode project

package oidc

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-chi/chi/v5"
	"golang.org/x/oauth2"
	ctrl "sigs.k8s.io/controller-runtime"
)

var log = ctrl.Log.WithName("oidc")

const (
	flowCookie    = "kubeadp_oidc_flow"
	refreshCookie = "kubeadp_oidc_rt"
	// SessionCookie holds the ID token of a signed-in browser. It is HttpOnly, so
	// page scripts never see the token, and it authenticates /api requests.
	SessionCookie = "kubeadp_session"
	flowTTL       = 10 * time.Minute
	// maxSessionCookie keeps the cookie under the 4 KiB browser limit; a larger
	// token falls back to the URL-fragment hand-over.
	maxSessionCookie = 3800
	// RefreshHeader must be present on state-changing requests that rely on the
	// session cookie (a header a cross-site form cannot set).
	RefreshHeader = "X-Requested-With"
)

type flowState struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Return   string `json:"r"`
	Exp      int64  `json:"e"`
}

type refreshState struct {
	RT    string `json:"t"`
	Start int64  `json:"s"`
	Exp   int64  `json:"e"` // absolute end of the session
}

// MountDisabled registers /auth/config for a server without OIDC.
func MountDisabled(r chi.Router) {
	r.Get("/auth/config", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
	})
}

// Mount registers the login-flow endpoints. They are public: they are the way
// to obtain a token.
func (p *Provider) Mount(r chi.Router) {
	limited := p.rateLimit()
	r.Get("/auth/config", p.handleConfig)
	r.With(limited).Get("/auth/login", p.handleLogin)
	r.With(limited).Get("/auth/callback", p.handleCallback)
	r.With(limited).Post("/auth/refresh", p.handleRefresh)
	r.Get("/auth/session", p.handleSession)
	r.Post("/auth/logout", p.handleLogout)
}

func (p *Provider) secure() bool { return strings.HasPrefix(p.cfg.RedirectURL, "https://") }

func (p *Provider) setCookie(w http.ResponseWriter, name, path, value string, maxAge int, sameSite http.SameSite) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: path, MaxAge: maxAge,
		HttpOnly: true, Secure: p.secure(), SameSite: sameSite,
	})
}

func (p *Provider) clearCookies(w http.ResponseWriter) {
	p.setCookie(w, refreshCookie, "/auth", "", -1, http.SameSiteLaxMode)
	p.setCookie(w, SessionCookie, "/", "", -1, http.SameSiteLaxMode)
}

// CookieToken returns the ID token of the session cookie, if any.
func (p *Provider) CookieToken(r *http.Request) (string, bool) {
	c, err := r.Cookie(SessionCookie)
	if err != nil || c.Value == "" {
		return "", false
	}
	return c.Value, true
}

func (p *Provider) handleConfig(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"enabled": true, "issuer": p.cfg.Issuer, "loginPath": "/auth/login"})
}

// safeReturn only allows local paths, never another host.
func safeReturn(s string) string {
	if s == "" || !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") || strings.Contains(s, "\\") || strings.ContainsAny(s, "\r\n") {
		return "/"
	}
	return s
}

func (p *Provider) handleLogin(w http.ResponseWriter, r *http.Request) {
	if err := p.ensure(r.Context()); err != nil {
		log.Error(err, "login: identity provider unavailable")
		http.Error(w, "identity provider unavailable", http.StatusBadGateway)
		return
	}
	fs := flowState{
		State: randomString(24), Nonce: randomString(24), Verifier: oauth2.GenerateVerifier(),
		Return: safeReturn(r.URL.Query().Get("return")), Exp: time.Now().Add(flowTTL).Unix(),
	}
	sealed, err := seal(p.cfg.CookieSecrets, fs)
	if err != nil {
		http.Error(w, "cannot start login", http.StatusInternalServerError)
		return
	}
	p.setCookie(w, flowCookie, "/auth", sealed, int(flowTTL.Seconds()), http.SameSiteLaxMode)
	opts := []oauth2.AuthCodeOption{oauth2.S256ChallengeOption(fs.Verifier), gooidc.Nonce(fs.Nonce)}
	for k, v := range p.cfg.AuthParams {
		opts = append(opts, oauth2.SetAuthURLParam(k, v))
	}
	http.Redirect(w, r, p.oauth.AuthCodeURL(fs.State, opts...), http.StatusFound)
}

func (p *Provider) handleCallback(w http.ResponseWriter, r *http.Request) {
	if err := p.ensure(r.Context()); err != nil {
		log.Error(err, "callback: identity provider unavailable")
		http.Error(w, "identity provider unavailable", http.StatusBadGateway)
		return
	}
	if e := r.URL.Query().Get("error"); e != "" {
		log.Info("login refused by the provider", "error", e)
		http.Error(w, "login failed: "+e, http.StatusBadRequest)
		return
	}
	c, err := r.Cookie(flowCookie)
	if err != nil {
		http.Error(w, "login session expired, start again", http.StatusBadRequest)
		return
	}
	var fs flowState
	if err := open(p.cfg.CookieSecrets, c.Value, &fs); err != nil || time.Now().Unix() > fs.Exp {
		http.Error(w, "login session invalid, start again", http.StatusBadRequest)
		return
	}
	p.setCookie(w, flowCookie, "/auth", "", -1, http.SameSiteLaxMode)
	if subtle.ConstantTimeCompare([]byte(fs.State), []byte(r.URL.Query().Get("state"))) != 1 {
		http.Error(w, "state mismatch", http.StatusBadRequest)
		return
	}
	tok, err := p.oauth.Exchange(p.ctx(r.Context()), r.URL.Query().Get("code"), oauth2.VerifierOption(fs.Verifier))
	if err != nil {
		log.Error(err, "login: code exchange failed")
		http.Error(w, "code exchange failed", http.StatusBadGateway)
		return
	}
	raw, _ := tok.Extra("id_token").(string)
	idt, id, err := p.verify(r.Context(), raw)
	if errors.Is(err, ErrNotAllowed) {
		log.Info("login rejected", "reason", err.Error())
		http.Error(w, "this account is not allowed to use the dashboard", http.StatusForbidden)
		return
	}
	if err != nil || subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(fs.Nonce)) != 1 {
		log.Info("login rejected: invalid ID token")
		http.Error(w, "invalid ID token", http.StatusUnauthorized)
		return
	}
	now := time.Now()
	if tok.RefreshToken != "" {
		p.setRefreshCookie(w, refreshState{RT: tok.RefreshToken, Start: now.Unix(), Exp: now.Add(p.cfg.SessionLifetime).Unix()})
	}
	log.Info("login", "user", id.Username, "groups", len(id.Groups))

	if len(raw) <= maxSessionCookie {
		p.setSessionCookie(w, raw, id.Expiry)
		http.Redirect(w, r, fs.Return, http.StatusFound)
		return
	}
	// Token too large for a cookie: hand it to the page in the URL fragment
	// (never sent to a server or logged); the UI then keeps it itself.
	frag := url.Values{"kubeadp_token": {raw}, "exp": {strconv.FormatInt(id.Expiry.Unix(), 10)}}
	http.Redirect(w, r, fs.Return+"#"+frag.Encode(), http.StatusFound)
}

func (p *Provider) setSessionCookie(w http.ResponseWriter, raw string, exp time.Time) {
	maxAge := int(time.Until(exp).Seconds())
	if maxAge < 1 {
		maxAge = 1
	}
	p.setCookie(w, SessionCookie, "/", raw, maxAge, http.SameSiteLaxMode)
}

func (p *Provider) setRefreshCookie(w http.ResponseWriter, rs refreshState) {
	sealed, err := seal(p.cfg.CookieSecrets, rs)
	if err != nil {
		return
	}
	maxAge := int(time.Until(time.Unix(rs.Exp, 0)).Seconds())
	if maxAge < 1 {
		return
	}
	p.setCookie(w, refreshCookie, "/auth", sealed, maxAge, http.SameSiteLaxMode)
}

func (p *Provider) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get(RefreshHeader) == "" {
		http.Error(w, "missing "+RefreshHeader, http.StatusBadRequest)
		return
	}
	if err := p.ensure(r.Context()); err != nil {
		http.Error(w, "identity provider unavailable", http.StatusBadGateway)
		return
	}
	c, err := r.Cookie(refreshCookie)
	if err != nil {
		http.Error(w, "no session", http.StatusUnauthorized)
		return
	}
	var rs refreshState
	if err := open(p.cfg.CookieSecrets, c.Value, &rs); err != nil || time.Now().Unix() > rs.Exp {
		p.clearCookies(w)
		http.Error(w, "session expired", http.StatusUnauthorized)
		return
	}
	tok, err := p.oauth.TokenSource(p.ctx(r.Context()), &oauth2.Token{RefreshToken: rs.RT, Expiry: time.Now().Add(-time.Minute)}).Token()
	if err != nil {
		log.Info("refresh refused by the provider", "error", err.Error())
		p.clearCookies(w)
		http.Error(w, "session expired", http.StatusUnauthorized)
		return
	}
	raw, _ := tok.Extra("id_token").(string)
	_, id, err := p.verify(r.Context(), raw)
	if err != nil {
		status := http.StatusUnauthorized
		if errors.Is(err, ErrNotAllowed) {
			status = http.StatusForbidden
			p.clearCookies(w)
		}
		http.Error(w, "invalid ID token", status)
		return
	}
	if tok.RefreshToken != "" && tok.RefreshToken != rs.RT {
		rs.RT = tok.RefreshToken // rotation: the absolute end of the session stays
		p.setRefreshCookie(w, rs)
	}
	resp := map[string]any{"exp": id.Expiry.Unix(), "user": id.Username, "sessionEnd": rs.Exp}
	if len(raw) <= maxSessionCookie {
		p.setSessionCookie(w, raw, id.Expiry)
	} else {
		resp["token"] = raw
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleSession reports who the session cookie belongs to, for the UI.
func (p *Provider) handleSession(w http.ResponseWriter, r *http.Request) {
	raw, ok := p.CookieToken(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"signedIn": false})
		return
	}
	id, err := p.Authenticate(r.Context(), raw)
	if err != nil {
		writeJSON(w, http.StatusUnauthorized, map[string]any{"signedIn": false})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"signedIn": true, "user": id.Username, "groups": id.Groups, "exp": id.Expiry.Unix()})
}

func (p *Provider) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get(RefreshHeader) == "" {
		http.Error(w, "missing "+RefreshHeader, http.StatusBadRequest)
		return
	}
	hint := ""
	if raw, ok := p.CookieToken(r); ok {
		hint = raw
	}
	var body struct {
		IDToken string `json:"idToken"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&body)
	if hint == "" {
		hint = body.IDToken
	}
	p.clearCookies(w)
	p.mu.Lock()
	end := p.endSess
	p.mu.Unlock()
	endURL := ""
	if end != "" {
		if u, err := url.Parse(end); err == nil {
			q := u.Query()
			q.Set("client_id", p.cfg.ClientID)
			q.Set("post_logout_redirect_uri", p.cfg.PostLogoutRedirectURL)
			if hint != "" {
				q.Set("id_token_hint", hint)
			}
			u.RawQuery = q.Encode()
			endURL = u.String()
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"endSession": endURL})
}

// rateLimit limits the unauthenticated login endpoints: per client and overall.
func (p *Provider) rateLimit() func(http.Handler) http.Handler {
	type bucket struct {
		n     int
		reset time.Time
	}
	var mu sync.Mutex
	perClient := map[string]*bucket{}
	global := &bucket{reset: time.Now().Add(time.Minute)}
	const perClientMax, globalMax = 30, 1000
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := r.RemoteAddr
			if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
				key = h
			}
			if xf := r.Header.Get("X-Forwarded-For"); xf != "" {
				key = strings.TrimSpace(strings.Split(xf, ",")[0])
			}
			now := time.Now()
			mu.Lock()
			if now.After(global.reset) {
				global.n, global.reset = 0, now.Add(time.Minute)
				for k, b := range perClient {
					if now.After(b.reset) {
						delete(perClient, k)
					}
				}
			}
			b := perClient[key]
			if b == nil || now.After(b.reset) {
				b = &bucket{reset: now.Add(time.Minute)}
				perClient[key] = b
			}
			b.n++
			global.n++
			limited := b.n > perClientMax || global.n > globalMax
			mu.Unlock()
			if limited {
				w.Header().Set("Retry-After", "60")
				http.Error(w, "too many requests", http.StatusTooManyRequests)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
