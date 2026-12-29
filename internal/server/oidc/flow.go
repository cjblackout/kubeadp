// Copyright Contributors to the kubeadp project

package oidc

import (
	"context"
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

	"github.com/cjblackout/kubeadp/internal/logging"
)

var log = ctrl.Log.WithName("oidc")

const (
	flowCookie    = "kubeadp_oidc_flow"
	refreshCookie = "kubeadp_oidc_rt"
	// SessionCookie holds the ID token of a signed-in browser. It is HttpOnly, so
	// page scripts never see the token, and it authenticates /api requests.
	SessionCookie = "kubeadp_session"
	flowTTL       = 10 * time.Minute
	// noOfflineCookie remembers that the provider refused the offline_access scope for this browser, so
	// later logins ask without it (a provider or user that may not have offline tokens).
	noOfflineCookie = "kubeadp_oidc_no_offline"
	offlineScope    = "offline_access"
	// maxSessionCookie keeps the cookie under the 4 KiB browser limit; a larger
	// token falls back to the URL-fragment hand-over.
	maxSessionCookie = 3800
	// RefreshHeader must be present on state-changing requests that rely on the
	// session cookie (a header a cross-site form cannot set).
	RefreshHeader = "X-Requested-With"
	// refreshProviderTimeout caps a call to the identity provider during a
	// refresh: an outage must not hold the request open, and a timeout must not
	// be mistaken for a refused session.
	refreshProviderTimeout = 5 * time.Second
	// availabilityCache is how long the reported provider state stays valid, and
	// the longest interval between two real probes of a downed provider.
	availabilityCache = 10 * time.Second
)

type flowState struct {
	State    string `json:"s"`
	Nonce    string `json:"n"`
	Verifier string `json:"v"`
	Return   string `json:"r"`
	Exp      int64  `json:"e"`
	// NoOffline is set when this attempt asked without offline_access.
	NoOffline bool `json:"o,omitempty"`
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

func (p *Provider) handleConfig(w http.ResponseWriter, r *http.Request) {
	available, checkedAt := p.probeAvailability(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":           true,
		"issuer":            p.cfg.Issuer,
		"loginPath":         "/auth/login",
		"providerAvailable": available,
		"providerCheckedAt": checkedAt.Unix(),
	})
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
		logging.RequestFail(r, logging.LevelError, "start the dashboard login",
			"reach the identity provider", err, logging.Int("status", http.StatusBadGateway), logging.Action("gave-up"))
		http.Error(w, "identity provider unavailable", http.StatusBadGateway)
		return
	}
	_, cookieErr := r.Cookie(noOfflineCookie)
	fs := flowState{
		State: randomString(24), Nonce: randomString(24), Verifier: oauth2.GenerateVerifier(),
		Return: safeReturn(r.URL.Query().Get("return")), Exp: time.Now().Add(flowTTL).Unix(),
		NoOffline: cookieErr == nil || r.URL.Query().Get("no_offline") == "1",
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
	if fs.NoOffline {
		opts = append(opts, oauth2.SetAuthURLParam("scope", strings.Join(withoutScope(p.oauth.Scopes, offlineScope), " ")))
	}
	http.Redirect(w, r, p.oauth.AuthCodeURL(fs.State, opts...), http.StatusFound)
}

// withoutScope returns scopes without the named one.
func withoutScope(scopes []string, drop string) []string {
	out := make([]string, 0, len(scopes))
	for _, s := range scopes {
		if s != drop {
			out = append(out, s)
		}
	}
	return out
}

// isOfflineRefused reports whether a token-endpoint error says the provider refuses offline tokens.
func isOfflineRefused(err error) bool {
	var re *oauth2.RetrieveError
	if !errors.As(err, &re) {
		return false
	}
	msg := strings.ToLower(re.ErrorDescription + " " + string(re.Body))
	return strings.Contains(msg, "offline")
}

// retryWithoutOffline restarts the login without offline_access (once per login) and remembers the
// refusal for this browser. It returns false when the attempt already asked without it or the scope
// was never requested.
func (p *Provider) retryWithoutOffline(w http.ResponseWriter, r *http.Request, fs flowState) bool {
	if fs.NoOffline || len(withoutScope(p.oauth.Scopes, offlineScope)) == len(p.oauth.Scopes) {
		return false
	}
	log.Info("provider refused offline_access; retrying the login without it")
	p.setCookie(w, flowCookie, "/auth", "", -1, http.SameSiteLaxMode)
	p.setCookie(w, noOfflineCookie, "/auth", "1", 30*24*3600, http.SameSiteLaxMode)
	http.Redirect(w, r, "/auth/login?no_offline=1&return="+url.QueryEscape(fs.Return), http.StatusFound)
	return true
}

// loginError sends the browser back to the login screen with a reason code
// (not_allowed, expired, provider, failed) instead of a bare error page.
func loginError(w http.ResponseWriter, r *http.Request, code string) {
	http.Redirect(w, r, "/?login_error="+url.QueryEscape(code), http.StatusFound)
}

func (p *Provider) handleCallback(w http.ResponseWriter, r *http.Request) {
	if err := p.ensure(r.Context()); err != nil {
		logging.RequestFail(r, logging.LevelError, "finish the dashboard login",
			"reach the identity provider", err, logging.Int("status", http.StatusBadGateway), logging.Action("gave-up"))
		loginError(w, r, "provider")
		return
	}
	c, cookieErr := r.Cookie(flowCookie)
	var fs flowState
	haveFlow := cookieErr == nil && open(p.cfg.CookieSecrets, c.Value, &fs) == nil && time.Now().Unix() <= fs.Exp
	if e := r.URL.Query().Get("error"); e != "" {
		// A provider that does not know the offline_access scope: ask again without it.
		if e == "invalid_scope" && haveFlow && p.retryWithoutOffline(w, r, fs) {
			return
		}
		log.Info("login refused by the provider", "error", e)
		loginError(w, r, "provider")
		return
	}
	if !haveFlow {
		loginError(w, r, "expired")
		return
	}
	p.setCookie(w, flowCookie, "/auth", "", -1, http.SameSiteLaxMode)
	if subtle.ConstantTimeCompare([]byte(fs.State), []byte(r.URL.Query().Get("state"))) != 1 {
		loginError(w, r, "failed")
		return
	}
	tok, err := p.oauth.Exchange(p.ctx(r.Context()), r.URL.Query().Get("code"), oauth2.VerifierOption(fs.Verifier))
	if err != nil {
		// A provider or user that may not have offline tokens (for example Keycloak
		// "Offline tokens not allowed"): ask again without offline_access.
		if isOfflineRefused(err) && p.retryWithoutOffline(w, r, fs) {
			return
		}
		logging.RequestFail(r, logging.LevelError, "finish the dashboard login",
			"exchange the login code", err, logging.Int("status", http.StatusBadRequest), logging.Action("gave-up"))
		loginError(w, r, "failed")
		return
	}
	raw, _ := tok.Extra("id_token").(string)
	idt, id, err := p.verify(r.Context(), raw)
	if errors.Is(err, ErrNotAllowed) {
		log.Info("login rejected", "reason", err.Error())
		loginError(w, r, "not_allowed")
		return
	}
	if err != nil || subtle.ConstantTimeCompare([]byte(idt.Nonce), []byte(fs.Nonce)) != 1 {
		log.Info("login rejected: invalid ID token")
		loginError(w, r, "failed")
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
	// The provider is capped: an outage must not hold the request open, and a
	// timeout or a refused connection must not end a still-valid session.
	pctx, cancel := context.WithTimeout(r.Context(), refreshProviderTimeout)
	defer cancel()

	if err := p.ensure(pctx); err != nil {
		p.providerUnavailable(w)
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
	tok, err := p.oauth.TokenSource(p.ctx(pctx), &oauth2.Token{RefreshToken: rs.RT, Expiry: time.Now().Add(-time.Minute)}).Token()
	if err != nil {
		if p.refreshRefused(err) {
			// The provider itself refused the grant (an expired or revoked
			// refresh token): the session really is over.
			log.Info("refresh refused by the provider", "error", err.Error())
			p.clearCookies(w)
			http.Error(w, "session expired", http.StatusUnauthorized)
			return
		}
		// A timeout, a network failure, a 5xx, a 408 or a 429: the session is
		// still valid, so keep the cookies and report the outage.
		log.Info("refresh: identity provider unavailable", "error", err.Error())
		p.providerUnavailable(w)
		return
	}
	raw, _ := tok.Extra("id_token").(string)
	// Rotation: the provider may have issued a refresh token that replaces the
	// one in the cookie. Store it now, before answering anything, so a later
	// failure (for example a key-fetch outage answered 503) cannot leave a spent
	// token in the cookie and end the session on the next refresh.
	if tok.RefreshToken != "" && tok.RefreshToken != rs.RT {
		rs.RT = tok.RefreshToken // the absolute end of the session stays
		p.setRefreshCookie(w, rs)
	}
	// Fetching the signing keys and checking the token are separate steps. If
	// the keys cannot be fetched (network error, timeout, 5xx) the provider is
	// unreachable and the session is still valid, so answer 503. Only once the
	// keys are fetched does a verification failure mean the token is really
	// invalid (401/403).
	if !p.keysReachable(pctx) {
		log.Info("refresh: identity provider unavailable (signing keys)")
		p.providerUnavailable(w)
		return
	}
	_, id, err := p.verify(pctx, raw)
	if err != nil {
		status := http.StatusUnauthorized
		if errors.Is(err, ErrNotAllowed) {
			status = http.StatusForbidden
			p.clearCookies(w)
		}
		http.Error(w, "invalid ID token", status)
		return
	}
	resp := map[string]any{"exp": id.Expiry.Unix(), "user": id.Username, "sessionEnd": rs.Exp}
	if len(raw) <= maxSessionCookie {
		p.setSessionCookie(w, raw, id.Expiry)
	} else {
		resp["token"] = raw
	}
	writeJSON(w, http.StatusOK, resp)
}

// providerUnavailable answers that the identity provider could not be reached.
// It is not a session failure: the cookies are kept and the client is told to
// retry after a short pause.
func (p *Provider) providerUnavailable(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Retry-After", "5")
	w.WriteHeader(http.StatusServiceUnavailable)
	_ = json.NewEncoder(w).Encode(map[string]any{"code": "identity_provider_unavailable"})
}

// keysReachable makes one bounded GET of the signing-key endpoint and reports
// whether it succeeded. The go-oidc verifier fetches these keys lazily inside
// Verify and wraps a fetch failure the same way as a genuine signature
// mismatch, so the two cannot be told apart from the error alone. Fetching the
// keys up front lets handleRefresh answer a key-fetch outage (503) distinctly
// from a refused token (401). It is a reachability check only; it never touches
// the verifier.
func (p *Provider) keysReachable(ctx context.Context) bool {
	p.mu.Lock()
	u := p.jwksURL
	p.mu.Unlock()
	if u == "" {
		// No signing-key endpoint was recorded (should not happen after
		// discovery): let the token check below decide.
		return true
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return false
	}
	resp, err := p.http.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

// refreshRefused reports whether the provider itself refused the refresh grant:
// an oauth2.RetrieveError with a 4xx status, except 408 and 429, which are
// transient and must not end a still-valid session.
func (p *Provider) refreshRefused(err error) bool {
	var re *oauth2.RetrieveError
	if !errors.As(err, &re) || re.Response == nil {
		return false
	}
	code := re.Response.StatusCode
	return code >= http.StatusBadRequest && code < http.StatusInternalServerError &&
		code != http.StatusRequestTimeout && code != http.StatusTooManyRequests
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
	_ = p.ensure(r.Context())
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
	const perClientMax, globalMax, maxTrackedClients = 30, 1000, 4096
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := r.RemoteAddr
			if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
				key = h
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
			if global.n >= globalMax {
				mu.Unlock()
				w.Header().Set("Retry-After", "60")
				http.Error(w, "too many requests", http.StatusTooManyRequests)
				return
			}
			b := perClient[key]
			if b == nil {
				if len(perClient) >= maxTrackedClients {
					mu.Unlock()
					w.Header().Set("Retry-After", "60")
					http.Error(w, "too many requests", http.StatusTooManyRequests)
					return
				}
				b = &bucket{reset: now.Add(time.Minute)}
				perClient[key] = b
			} else if now.After(b.reset) {
				b.n, b.reset = 0, now.Add(time.Minute)
			}
			b.n++
			global.n++
			limited := b.n > perClientMax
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
