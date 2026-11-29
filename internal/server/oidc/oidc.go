// Copyright Contributors to the KubeOpenCode project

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
	// CookieSecret seals the login-flow and refresh cookies (at least 32 bytes).
	CookieSecret []byte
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
	if len(cfg.CookieSecret) < 32 {
		return nil, errors.New("oidc: cookie secret must be at least 32 bytes")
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
func (p *Provider) ensure(ctx context.Context) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.provider != nil {
		return nil
	}
	if time.Since(p.lastTry) < 5*time.Second && !p.lastTry.IsZero() {
		return errors.New("oidc: issuer discovery failed recently")
	}
	p.lastTry = time.Now()
	var prov *gooidc.Provider
	var err error
	if p.cfg.DiscoveryURL != "" {
		prov, err = gooidc.NewProvider(gooidc.InsecureIssuerURLContext(p.ctx(ctx), p.cfg.Issuer), p.cfg.DiscoveryURL)
	} else {
		prov, err = gooidc.NewProvider(p.ctx(ctx), p.cfg.Issuer)
	}
	if err != nil {
		return fmt.Errorf("oidc: discovery: %w", err)
	}
	var meta struct {
		EndSession string `json:"end_session_endpoint"`
	}
	_ = prov.Claims(&meta)
	scopes := []string{gooidc.ScopeOpenID}
	for _, s := range p.cfg.Scopes {
		if s != gooidc.ScopeOpenID {
			scopes = append(scopes, s)
		}
	}
	p.provider = prov
	p.endSess = meta.EndSession
	p.verifier = prov.Verifier(&gooidc.Config{ClientID: p.cfg.ClientID, SupportedSigningAlgs: []string{"RS256", "RS384", "RS512", "ES256", "ES384", "ES512", "PS256", "PS384", "PS512"}})
	p.oauth = &oauth2.Config{
		ClientID:     p.cfg.ClientID,
		ClientSecret: p.cfg.ClientSecret,
		Endpoint:     prov.Endpoint(),
		RedirectURL:  p.cfg.RedirectURL,
		Scopes:       scopes,
	}
	return nil
}

// Handles reports whether a bearer token claims to be issued by this
// provider (its unverified "iss" equals the issuer). Tokens of other issuers,
// such as ServiceAccount tokens, are left to the Kubernetes TokenReview.
func (p *Provider) Handles(token string) bool {
	iss, ok := unverifiedIssuer(token)
	return ok && strings.TrimRight(iss, "/") == strings.TrimRight(p.cfg.Issuer, "/")
}

// Authenticate verifies an ID token (signature, issuer, audience, expiry) and
// maps its claims to an Identity.
func (p *Provider) Authenticate(ctx context.Context, rawToken string) (*Identity, error) {
	if err := p.ensure(ctx); err != nil {
		return nil, err
	}
	tok, err := p.verifier.Verify(p.ctx(ctx), rawToken)
	if err != nil {
		return nil, fmt.Errorf("oidc: token rejected: %w", err)
	}
	return p.identityFromToken(tok)
}

func (p *Provider) identityFromToken(tok *gooidc.IDToken) (*Identity, error) {
	var claims map[string]any
	if err := tok.Claims(&claims); err != nil {
		return nil, fmt.Errorf("oidc: claims: %w", err)
	}
	name, _ := claims[p.cfg.UsernameClaim].(string)
	if name == "" {
		name = tok.Subject
	}
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 200 || strings.ContainsAny(name, "\r\n\t") {
		return nil, errors.New("oidc: token has no usable user name")
	}
	id := &Identity{Username: p.cfg.UsernamePrefix + name, Expiry: tok.Expiry}
	allowed := map[string]bool{}
	for _, g := range p.cfg.AllowedGroups {
		allowed[g] = true
	}
	var raw []string
	switch v := claims[p.cfg.GroupsClaim].(type) {
	case []any:
		for _, e := range v {
			if s, ok := e.(string); ok {
				raw = append(raw, s)
			}
		}
	case string:
		raw = append(raw, v)
	}
	for _, g := range raw {
		g = strings.TrimSpace(g)
		if g == "" || len(g) > 200 || strings.ContainsAny(g, "\r\n\t") {
			continue
		}
		if len(allowed) > 0 && !allowed[g] {
			continue
		}
		id.Groups = append(id.Groups, p.cfg.GroupsPrefix+g)
	}
	return id, nil
}
