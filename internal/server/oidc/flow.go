// Copyright Contributors to the KubeOpenCode project

package oidc

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"github.com/go-chi/chi/v5"
	"golang.org/x/oauth2"
)

const (
	flowCookie    = "kubeadp_oidc_flow"
	refreshCookie = "kubeadp_oidc_rt"
	flowTTL       = 10 * time.Minute
	refreshTTL    = 30 * 24 * time.Hour
	// RefreshHeader must be present on POST /auth/refresh and /auth/logout (a
	// header a cross-site form cannot set).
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
	RT  string `json:"t"`
	Exp int64  `json:"e"`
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
	r.Get("/auth/config", p.handleConfig)
	r.Get("/auth/login", p.handleLogin)
	r.Get("/auth/callback", p.handleCallback)
	r.Post("/auth/refresh", p.handleRefresh)
	r.Post("/auth/logout", p.handleLogout)
}

func (p *Provider) secure() bool { return strings.HasPrefix(p.cfg.RedirectURL, "https://") }

func (p *Provider) setCookie(w http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: name, Value: value, Path: "/auth", MaxAge: maxAge,
		HttpOnly: true, Secure: p.secure(), SameSite: http.SameSiteLaxMode,
	})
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
		http.Error(w, "identity provider unavailable", http.StatusBadGateway)
		return
	}
	fs := flowState{
		State: randomString(24), Nonce: randomString(24), Verifier: oauth2.GenerateVerifier(),
		Return: safeReturn(r.URL.Query().Get("return")), Exp: time.Now().Add(flowTTL).Unix(),
	}
	sealed, err := seal(p.cfg.CookieSecret, fs)
	if err != nil {
		http.Error(w, "cannot start login", http.StatusInternalServerError)
		return
	}
	p.setCookie(w, flowCookie, sealed, int(flowTTL.Seconds()))
	http.Redirect(w, r, p.oauth.AuthCodeURL(fs.State, oauth2.S256ChallengeOption(fs.Verifier), gooidc.Nonce(fs.Nonce)), http.StatusFound)
}

func (p *Provider) handleCallback(w http.ResponseWriter, r *http.Request) {
	if err := p.ensure(r.Context()); err != nil {
		http.Error(w, "identity provider unavailable", http.StatusBadGateway)
		return
	}
	if e := r.URL.Query().Get("error"); e != "" {
		http.Error(w, "login failed: "+e, http.StatusBadRequest)
		return
	}
	c, err := r.Cookie(flowCookie)
	if err != nil {
		http.Error(w, "login session expired, start again", http.StatusBadRequest)
		return
	}
	var fs flowState
	if err := open(p.cfg.CookieSecret, c.Value, &fs); err != nil || time.Now().Unix() > fs.Exp {
		http.Error(w, "login session invalid, start again", http.StatusBadRequest)
		return
	}
	p.setCookie(w, flowCookie, "", -1)
	if subtle.ConstantTimeCompare([]byte(fs.State), []byte(r.URL.Query().Get("state"))) != 1 {
		http.Error(w, "state mismatch", http.StatusBadRequest)
		return
	}
	tok, err := p.oauth.Exchange(p.ctx(r.Context()), r.URL.Query().Get("code"), oauth2.VerifierOption(fs.Verifier))
	if err != nil {
		http.Error(w, "code exchange failed", http.StatusBadGateway)
		return
	}
	raw, _ := tok.Extra("id_token").(string)
	idt, err := p.verifier.Verify(p.ctx(r.Context()), raw)
	if err != nil || subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(fs.Nonce)) != 1 {
		http.Error(w, "invalid ID token", http.StatusUnauthorized)
		return
	}
	if _, err := p.identityFromToken(idt); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	if tok.RefreshToken != "" {
		if sealed, err := seal(p.cfg.CookieSecret, refreshState{RT: tok.RefreshToken, Exp: time.Now().Add(refreshTTL).Unix()}); err == nil {
			p.setCookie(w, refreshCookie, sealed, int(refreshTTL.Seconds()))
		}
	}
	// The token travels in the URL fragment: it is never sent to a server or logged.
	frag := url.Values{"kubeadp_token": {raw}, "exp": {strconv.FormatInt(idt.Expiry.Unix(), 10)}}
	http.Redirect(w, r, fs.Return+"#"+frag.Encode(), http.StatusFound)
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
	if err := open(p.cfg.CookieSecret, c.Value, &rs); err != nil || time.Now().Unix() > rs.Exp {
		p.setCookie(w, refreshCookie, "", -1)
		http.Error(w, "session expired", http.StatusUnauthorized)
		return
	}
	tok, err := p.oauth.TokenSource(p.ctx(r.Context()), &oauth2.Token{RefreshToken: rs.RT, Expiry: time.Now().Add(-time.Minute)}).Token()
	if err != nil {
		p.setCookie(w, refreshCookie, "", -1)
		http.Error(w, "session expired", http.StatusUnauthorized)
		return
	}
	raw, _ := tok.Extra("id_token").(string)
	idt, err := p.verifier.Verify(p.ctx(r.Context()), raw)
	if err != nil {
		http.Error(w, "invalid ID token", http.StatusUnauthorized)
		return
	}
	if _, err := p.identityFromToken(idt); err != nil {
		http.Error(w, err.Error(), http.StatusForbidden)
		return
	}
	if tok.RefreshToken != "" && tok.RefreshToken != rs.RT {
		if sealed, err := seal(p.cfg.CookieSecret, refreshState{RT: tok.RefreshToken, Exp: time.Now().Add(refreshTTL).Unix()}); err == nil {
			p.setCookie(w, refreshCookie, sealed, int(refreshTTL.Seconds()))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": raw, "exp": idt.Expiry.Unix()})
}

func (p *Provider) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get(RefreshHeader) == "" {
		http.Error(w, "missing "+RefreshHeader, http.StatusBadRequest)
		return
	}
	p.setCookie(w, refreshCookie, "", -1)
	p.mu.Lock()
	end := p.endSess
	p.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"endSession": end})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
