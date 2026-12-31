// Copyright Contributors to the kubeadp project

// Package oidc authenticates API callers with OIDC ID tokens issued by an
// external provider (for example Authelia) without the Kubernetes API server
// trusting that provider. The server verifies the token itself and maps its
// claims to a Kubernetes user and groups that it then impersonates; every
// name it produces carries a mandatory prefix, so a token can never claim a
// built-in identity such as system:masters.
package oidc

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	gooidc "github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// Config configures the provider.
type Config struct {
	// Issuer is the OIDC issuer URL, exactly as it appears in the tokens' "iss" claim
	// and in the discovery document (discovery at <issuer>/.well-known/openid-configuration).
	Issuer string
	// DiscoveryURL, when set, is where the discovery document is fetched from instead
	// of Issuer. Use it when the server reaches the provider on another address than
	// the public issuer (for example an in-cluster Service); the document's "issuer"
	// must still equal Issuer. The authorization and logout endpoints are taken from
	// the document, so they stay the public ones.
	DiscoveryURL string
	// ClientID is the OAuth client id; it must be the audience of accepted tokens.
	ClientID string
	// ClientSecret is optional (a public client with PKCE needs none).
	ClientSecret string
	// RedirectURL is the public URL of the callback endpoint (…/auth/callback).
	RedirectURL string
	// Scopes requested at login (openid is always added).
	Scopes []string
	// UsernameClaim names the claim used as user name (default preferred_username, falling back to sub).
	UsernameClaim string
	// GroupsClaim names the claim holding the groups (default groups).
	GroupsClaim string
	// UsernamePrefix and GroupsPrefix are mandatory and are prepended to every
	// user and group name. They must not be empty or start with "system:".
	UsernamePrefix string
	GroupsPrefix   string
	// AllowedGroups, when set, limits the groups taken from the token (raw
	// names, before the prefix). A user without any allowed group still logs in.
	AllowedGroups []string
	// CookieSecrets seal the login-flow and refresh cookies (each at least 32 bytes).
	// The first is used to seal; all are tried to open, which allows rotation.
	CookieSecrets [][]byte
	// SessionLifetime is the absolute lifetime of a login (the refresh chain does
	// not extend it). Default 12h.
	SessionLifetime time.Duration
	// ExtraAudiences are accepted in addition to ClientID, for tokens issued to
	// other clients of the same provider (for example a CLI plugin).
	ExtraAudiences []string
	// RequiredClaims must all match: the claim (dotted path) equals the value, or
	// is a list containing it.
	RequiredClaims map[string]string
	// RequiredGroups, when set, makes a login fail unless the user has one of
	// these groups (raw names). Unlike AllowedGroups it rejects the user.
	RequiredGroups []string
	// AllowUnverifiedEmail permits an email username claim whose email_verified
	// is not true. Off by default.
	AllowUnverifiedEmail bool
	// AuthParams are extra parameters on the authorization request (prompt, acr_values, ...).
	AuthParams map[string]string
	// PostLogoutRedirectURL is where the provider sends the browser after logout
	// (default: the root of the redirect URL's origin).
	PostLogoutRedirectURL string
	// CAFile is an optional PEM bundle trusted for the issuer's TLS certificate.
	CAFile string
}

// Identity is the Kubernetes identity derived from a token.
type Identity struct {
	Username string
	Groups   []string
	Expiry   time.Time
}

// Provider verifies tokens and runs the login flow.
type Provider struct {
	cfg  Config
	http *http.Client

	mu       sync.Mutex
	provider *gooidc.Provider
	verifier *gooidc.IDTokenVerifier
	oauth    *oauth2.Config
	lastTry  time.Time
	endSess  string
	jwksURL  string // signing-key endpoint, recorded during discovery
	inflight *discoveryFlight

	// availMu guards avail/availAt (the reported state of the provider, from the
	// server's own last probe) and probe (a reachability probe that is currently
	// in flight, shared by every caller that arrives while it runs).
	availMu sync.Mutex
	avail   bool
	availAt time.Time
	probe   *probeFlight
}

// discoveryFlight carries the outcome of a discovery that is currently in
// progress. A discovery makes an HTTP call that can run for the whole client
// timeout, so it is shared by the callers that arrive while it is in flight
// (one discovery at a time) instead of each of them issuing their own.
type discoveryFlight struct {
	done chan struct{}
	err  error
}

// probeFlight is a provider reachability probe that is in progress. It is shared
// by every caller that arrives while it runs (one probe at a time), so a burst of
// sign-in-page checks issues at most one request to the provider per cache window.
type probeFlight struct {
	done    chan struct{}
	avail   bool
	availAt time.Time
}

// New validates the configuration. Discovery is lazy and retried, so a
// temporarily unreachable issuer does not stop the server from starting.
func New(cfg Config) (*Provider, error) {
	if cfg.Issuer == "" || cfg.ClientID == "" {
		return nil, errors.New("oidc: issuer and client id are required")
	}
	if cfg.UsernamePrefix == "" || cfg.GroupsPrefix == "" {
		return nil, errors.New("oidc: username and groups prefixes must not be empty")
	}
	for _, p := range []string{cfg.UsernamePrefix, cfg.GroupsPrefix} {
		if strings.HasPrefix(strings.ToLower(p), "system:") || strings.HasPrefix(strings.ToLower(p), "kube") {
			return nil, fmt.Errorf("oidc: prefix %q is reserved", p)
		}
	}
	if len(cfg.CookieSecrets) == 0 {
		return nil, errors.New("oidc: a cookie secret is required")
	}
	for _, sec := range cfg.CookieSecrets {
		if len(sec) < 32 {
			return nil, errors.New("oidc: every cookie secret must be at least 32 bytes")
		}
	}
	ru, err := url.Parse(cfg.RedirectURL)
	if err != nil || ru.Host == "" || !strings.HasSuffix(ru.Path, "/auth/callback") {
		return nil, errors.New("oidc: redirect URL must be an absolute URL ending in /auth/callback")
	}
	host := ru.Hostname()
	if ru.Scheme != "https" && !(ru.Scheme == "http" && (host == "localhost" || host == "127.0.0.1" || host == "::1")) {
		return nil, errors.New("oidc: redirect URL must use https (http only for localhost)")
	}
	if cfg.SessionLifetime <= 0 {
		cfg.SessionLifetime = 12 * time.Hour
	}
	if cfg.PostLogoutRedirectURL == "" {
		cfg.PostLogoutRedirectURL = ru.Scheme + "://" + ru.Host + "/"
	}
	if cfg.UsernameClaim == "" {
		cfg.UsernameClaim = "preferred_username"
	}
	if cfg.GroupsClaim == "" {
		cfg.GroupsClaim = "groups"
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if cfg.CAFile != "" {
		pem, err := os.ReadFile(cfg.CAFile)
		if err != nil {
			return nil, fmt.Errorf("oidc: read CA file: %w", err)
		}
		pool, err := x509.SystemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("oidc: CA file has no certificates")
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	return &Provider{cfg: cfg, http: &http.Client{Transport: transport, Timeout: 15 * time.Second}}, nil
}

// Issuer returns the configured issuer URL.
func (p *Provider) Issuer() string { return p.cfg.Issuer }

func (p *Provider) ctx(ctx context.Context) context.Context {
	return gooidc.ClientContext(ctx, p.http)
}

// ensure performs discovery once it succeeds; failures are retried at most every 5 seconds.
// Discovery makes an HTTP call that can run for the whole client timeout, so it is performed
// outside the provider lock. One discovery is in flight at a time: callers that arrive during it
// wait for the shared result instead of issuing their own, and they bail as soon as their own
// context is done, so they never queue behind a slow provider longer than their context allows.
// The discovery itself runs in its own goroutine on a context that is independent of every
// caller: when the caller that started it goes away (a browser closes), the shared discovery
// keeps running for the logins that are still waiting, and the next 5-second retry window is
// only spent on a discovery that genuinely failed or was still in progress.
func (p *Provider) ensure(ctx context.Context) error {
	p.mu.Lock()
	if p.provider != nil {
		p.mu.Unlock()
		return nil
	}
	if fl := p.inflight; fl != nil {
		p.mu.Unlock()
		return p.waitForFlight(ctx, fl)
	}
	if !p.lastTry.IsZero() && time.Since(p.lastTry) < 5*time.Second {
		p.mu.Unlock()
		return errors.New("oidc: issuer discovery failed recently")
	}
	p.lastTry = time.Now()
	fl := &discoveryFlight{done: make(chan struct{})}
	p.inflight = fl
	p.mu.Unlock()

	// The discovery must outlive its caller: WithoutCancel keeps the HTTP call
	// running when the caller's context is cancelled. The call is still bounded
	// (the HTTP client has a 15 s timeout), so no caller can ever block it for
	// more than that.
	go p.discover(context.WithoutCancel(ctx), fl)
	return p.waitForFlight(ctx, fl)
}

// probeAvailability reports whether the identity provider is reachable, from the
// server's own last probe. The result is cached for availabilityCache, and one
// probe is shared by every caller that arrives while it runs, so a burst of
// sign-in-page checks (even anonymous ones) issues at most one request to the
// provider per cache window. The probe makes a real, bounded request to the
// discovery document: it does not rely on the one-time discovery, so a provider
// that was reached once but has since gone down is reported as unavailable. It
// must never replace a loaded provider.
func (p *Provider) probeAvailability(ctx context.Context) (bool, time.Time) {
	p.availMu.Lock()
	if !p.availAt.IsZero() && time.Since(p.availAt) < availabilityCache {
		available, at := p.avail, p.availAt
		p.availMu.Unlock()
		return available, at
	}
	if fl := p.probe; fl != nil {
		p.availMu.Unlock()
		return p.waitProbe(ctx, fl)
	}
	fl := &probeFlight{done: make(chan struct{})}
	p.probe = fl
	p.availMu.Unlock()

	// The probe runs on a context independent of the caller: a caller that goes
	// away (a browser closes the connection) must not kill the probe or record a
	// false outage for everyone. The request itself is bounded to
	// refreshProviderTimeout.
	go func() {
		pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), refreshProviderTimeout)
		defer cancel()
		p.runProbe(pctx, fl)
	}()
	return p.waitProbe(ctx, fl)
}

// runProbe performs the reachability request and records its result. It is the
// only code path that records the reported provider state, so a cancelled caller
// can never record an outage (it only waits, and the probe keeps running).
func (p *Provider) runProbe(ctx context.Context, fl *probeFlight) {
	ok := p.pingDiscovery(ctx)
	now := time.Now()
	fl.avail, fl.availAt = ok, now
	p.availMu.Lock()
	// Only the most recent probe is recorded; an older, slower one cannot
	// overwrite a newer result.
	if now.After(p.availAt) {
		p.avail, p.availAt = ok, now
	}
	if p.probe == fl {
		p.probe = nil
	}
	p.availMu.Unlock()
	close(fl.done)
}

// waitProbe blocks until the in-flight probe finishes or the caller's context is
// done. A caller that goes away does not affect the probe (it keeps running) and
// is answered with the last known state instead of blocking.
func (p *Provider) waitProbe(ctx context.Context, fl *probeFlight) (bool, time.Time) {
	select {
	case <-fl.done:
		return fl.avail, fl.availAt
	case <-ctx.Done():
		p.availMu.Lock()
		defer p.availMu.Unlock()
		return p.avail, p.availAt
	}
}

// discoveryURL is where the discovery document is fetched from: DiscoveryURL when
// set, else the well-known path below the issuer. It mirrors loadProvider.
func (p *Provider) discoveryURL() string {
	if p.cfg.DiscoveryURL != "" {
		return p.cfg.DiscoveryURL
	}
	return strings.TrimRight(p.cfg.Issuer, "/") + "/.well-known/openid-configuration"
}

// pingDiscovery makes one bounded GET of the discovery document and reports
// whether it succeeded. It is a reachability check only: it never replaces or
// touches the loaded provider, verifier or oauth config.
func (p *Provider) pingDiscovery(ctx context.Context) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.discoveryURL(), nil)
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

// waitForFlight blocks until the in-flight discovery finishes or the caller's
// context is done, whichever comes first. It never holds the provider lock.
func (p *Provider) waitForFlight(ctx context.Context, fl *discoveryFlight) error {
	select {
	case <-fl.done:
		return fl.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// discover performs the discovery HTTP call (outside the lock) and publishes the result under the
// lock, then signals the flight. It is the only code path that sets the provider, verifier, oauth
// config and end-session URL, so all readers observe them consistently.
func (p *Provider) discover(ctx context.Context, fl *discoveryFlight) {
	prov, verifier, oauth, endSess, jwksURL, err := p.loadProvider(ctx)
	if err != nil {
		fl.err = err
	}
	p.mu.Lock()
	if p.inflight == fl {
		p.inflight = nil
	}
	if err == nil {
		p.provider = prov
		p.verifier = verifier
		p.oauth = oauth
		p.endSess = endSess
		p.jwksURL = jwksURL
	}
	p.mu.Unlock()
	close(fl.done)
}

// loadProvider fetches the discovery document and builds the provider, verifier and oauth config.
// It also returns the signing-key endpoint (jwks_uri), which go-oidc keeps unexported.
func (p *Provider) loadProvider(ctx context.Context) (*gooidc.Provider, *gooidc.IDTokenVerifier, *oauth2.Config, string, string, error) {
	var prov *gooidc.Provider
	var err error
	if p.cfg.DiscoveryURL != "" {
		prov, err = gooidc.NewProvider(gooidc.InsecureIssuerURLContext(p.ctx(ctx), p.cfg.Issuer), p.cfg.DiscoveryURL)
	} else {
		prov, err = gooidc.NewProvider(p.ctx(ctx), p.cfg.Issuer)
	}
	if err != nil {
		return nil, nil, nil, "", "", fmt.Errorf("oidc: discovery: %w", err)
	}
	var meta struct {
		EndSession string `json:"end_session_endpoint"`
		JWKS       string `json:"jwks_uri"`
	}
	_ = prov.Claims(&meta)
	scopes := []string{gooidc.ScopeOpenID}
	for _, s := range p.cfg.Scopes {
		if s != gooidc.ScopeOpenID {
			scopes = append(scopes, s)
		}
	}
	// The audience is checked in checkAudience (client id or an extra audience).
	verifier := prov.Verifier(&gooidc.Config{SkipClientIDCheck: true, SupportedSigningAlgs: []string{"RS256", "RS384", "RS512", "ES256", "ES384", "ES512", "PS256", "PS384", "PS512"}})
	// The client authentication style is fixed: auto-detection retries a failed code exchange with the
	// other style, and a provider that consumed the single-use code on the first attempt then answers
	// "Code not valid", hiding the real error (for example a refused offline_access).
	ep := prov.Endpoint()
	ep.AuthStyle = oauth2.AuthStyleInParams
	if p.cfg.ClientSecret != "" {
		ep.AuthStyle = oauth2.AuthStyleInHeader
	}
	oauth := &oauth2.Config{
		ClientID:     p.cfg.ClientID,
		ClientSecret: p.cfg.ClientSecret,
		Endpoint:     ep,
		RedirectURL:  p.cfg.RedirectURL,
		Scopes:       scopes,
	}
	return prov, verifier, oauth, meta.EndSession, meta.JWKS, nil
}

// Handles reports whether a bearer token claims to be issued by this
// provider (its unverified "iss" equals the issuer). Tokens of other issuers,
// such as ServiceAccount tokens, are left to the Kubernetes TokenReview.
func (p *Provider) Handles(token string) bool {
	iss, ok := unverifiedIssuer(token)
	return ok && strings.TrimRight(iss, "/") == strings.TrimRight(p.cfg.Issuer, "/")
}

// ErrNotAllowed is returned for a valid token of a user who may not use the
// server (required claim or group missing, unverified email). The caller
// answers 403, not 401, so the UI does not loop through logins.
var ErrNotAllowed = errors.New("oidc: user not allowed")

// Authenticate verifies an ID token (signature, issuer, audience, expiry) and
// maps its claims to an Identity.
func (p *Provider) Authenticate(ctx context.Context, rawToken string) (*Identity, error) {
	_, id, err := p.verify(ctx, rawToken)
	return id, err
}

func (p *Provider) verify(ctx context.Context, rawToken string) (*gooidc.IDToken, *Identity, error) {
	if err := p.ensure(ctx); err != nil {
		return nil, nil, err
	}
	tok, err := p.verifier.Verify(p.ctx(ctx), rawToken)
	if err != nil {
		return nil, nil, fmt.Errorf("oidc: token rejected: %w", err)
	}
	if err := p.checkAudience(tok); err != nil {
		return nil, nil, err
	}
	id, err := p.identityFromToken(tok)
	if err != nil {
		return nil, nil, err
	}
	return tok, id, nil
}

// checkAudience accepts a token issued to this client or to one of the extra
// audiences. A token for several audiences must name an accepted party (azp).
func (p *Provider) checkAudience(tok *gooidc.IDToken) error {
	accepted := map[string]bool{p.cfg.ClientID: true}
	for _, a := range p.cfg.ExtraAudiences {
		accepted[a] = true
	}
	match := false
	for _, a := range tok.Audience {
		if accepted[a] {
			match = true
		}
	}
	if !match {
		return errors.New("oidc: token audience not accepted")
	}
	if len(tok.Audience) > 1 {
		var c struct {
			AZP string `json:"azp"`
		}
		_ = tok.Claims(&c)
		if c.AZP == "" || !accepted[c.AZP] {
			return errors.New("oidc: token authorized party not accepted")
		}
	}
	return nil
}

// lookup resolves a claim by dotted path (for example realm_access.roles).
func lookup(claims map[string]any, path string) (any, bool) {
	if v, ok := claims[path]; ok {
		return v, true
	}
	var cur any = claims
	for _, part := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		if cur, ok = m[part]; !ok {
			return nil, false
		}
	}
	return cur, true
}

// stringList reads a claim that is a list of strings, a single string, or a
// comma/space separated string.
func stringList(v any) []string {
	var out []string
	switch x := v.(type) {
	case []any:
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
	case []string:
		out = append(out, x...)
	case string:
		for _, f := range strings.FieldsFunc(x, func(r rune) bool { return r == ',' || r == ' ' }) {
			out = append(out, f)
		}
	}
	return out
}

func claimMatches(claims map[string]any, path, want string) bool {
	v, ok := lookup(claims, path)
	if !ok {
		return false
	}
	if s, ok := v.(string); ok && s == want {
		return true
	}
	for _, e := range stringList(v) {
		if e == want {
			return true
		}
	}
	if b, ok := v.(bool); ok && fmt.Sprint(b) == want {
		return true
	}
	return false
}

func (p *Provider) identityFromToken(tok *gooidc.IDToken) (*Identity, error) {
	var claims map[string]any
	if err := tok.Claims(&claims); err != nil {
		return nil, fmt.Errorf("oidc: claims: %w", err)
	}
	for path, want := range p.cfg.RequiredClaims {
		if !claimMatches(claims, path, want) {
			return nil, fmt.Errorf("%w: required claim %s not satisfied", ErrNotAllowed, path)
		}
	}
	nameV, _ := lookup(claims, p.cfg.UsernameClaim)
	name, _ := nameV.(string)
	if name == "" {
		name = tok.Subject
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 200 || strings.ContainsAny(name, "\r\n\t") {
		return nil, errors.New("oidc: token has no usable user name")
	}
	if p.cfg.UsernameClaim == "email" && !p.cfg.AllowUnverifiedEmail {
		if ok, _ := claims["email_verified"].(bool); !ok {
			return nil, fmt.Errorf("%w: email is not verified", ErrNotAllowed)
		}
	}
	id := &Identity{Username: p.cfg.UsernamePrefix + name, Expiry: tok.Expiry}

	gv, _ := lookup(claims, p.cfg.GroupsClaim)
	raw := stringList(gv)
	if len(p.cfg.RequiredGroups) > 0 {
		has := false
		for _, g := range raw {
			for _, r := range p.cfg.RequiredGroups {
				if g == r {
					has = true
				}
			}
		}
		if !has {
			return nil, fmt.Errorf("%w: not in a required group", ErrNotAllowed)
		}
	}
	allowed := map[string]bool{}
	for _, g := range p.cfg.AllowedGroups {
		allowed[g] = true
	}
	seen := map[string]bool{}
	for _, g := range raw {
		g = strings.TrimSpace(g)
		if g == "" || len(g) > 200 || strings.ContainsAny(g, "\r\n\t") || seen[g] {
			continue
		}
		if len(allowed) > 0 && !allowed[g] {
			continue
		}
		seen[g] = true
		id.Groups = append(id.Groups, p.cfg.GroupsPrefix+g)
	}
	return id, nil
}
