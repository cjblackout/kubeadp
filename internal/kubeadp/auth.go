// Copyright Contributors to the kubeadp project

package kubeadp

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

// AuthProviderStatus reports per-provider authentication state.
type AuthProviderStatus struct {
	ID            string `json:"id"`
	Authenticated bool   `json:"authenticated"`
	AuthType      string `json:"auth_type,omitempty"`
}

// AuthStatusResponse represents the response of GET /api/v1/auth/status.
type AuthStatusResponse struct {
	Authenticated bool                 `json:"authenticated"`
	Engine        string               `json:"engine,omitempty"`
	Providers     []AuthProviderStatus `json:"providers,omitempty"`
}

// AuthStartResponse represents the response of POST /api/v1/auth.
type AuthStartResponse struct {
	Authenticated bool   `json:"authenticated"`
	OAuthURL      string `json:"oauth_url,omitempty"`
	Code          string `json:"code,omitempty"`
	Engine        string `json:"engine,omitempty"`
	FlowType      string `json:"flow_type,omitempty"`
	Prompt        string `json:"prompt,omitempty"`
}

// AuthStartRequest is the optional body of POST /api/v1/auth. It carries the
// engine-specific selectors for the NATIVE login flow (e.g. opencode requires
// a provider id and an auth method label); both are optional and engine-tied.
type AuthStartRequest struct {
	Provider string `json:"provider,omitempty"`
	Method   string `json:"method,omitempty"`
}

// AuthField describes an input field for an auth method.
type AuthField struct {
	Name   string `json:"name"`
	Label  string `json:"label"`
	Secret bool   `json:"secret,omitempty"`
}

// AuthMethod describes one authentication method offered by a provider.
type AuthMethod struct {
	ID     string      `json:"id"`
	Label  string      `json:"label"`
	Type   string      `json:"type"`
	Fields []AuthField `json:"fields,omitempty"`
}

// AuthProvider describes one provider and its available auth methods.
type AuthProvider struct {
	ID         string       `json:"id"`
	Name       string       `json:"name"`
	Configured bool         `json:"configured"`
	AuthType   string       `json:"auth_type,omitempty"`
	Methods    []AuthMethod `json:"methods"`
}

// AuthMethodsResponse represents the response of GET /api/v1/auth/methods.
type AuthMethodsResponse struct {
	Engine    string         `json:"engine"`
	Providers []AuthProvider `json:"providers"`
}

// AuthCredentialsRequest is the write-only body of PUT /api/v1/auth/credentials.
type AuthCredentialsRequest struct {
	Provider string `json:"provider"`
	Method   string `json:"method,omitempty"`
	APIKey   string `json:"api_key"`
}

// AuthCredentialsResponse represents the response of PUT /api/v1/auth/credentials.
type AuthCredentialsResponse struct {
	Authenticated bool   `json:"authenticated"`
	Engine        string `json:"engine,omitempty"`
	Provider      string `json:"provider,omitempty"`
}

// AuthDeleteResponse represents the response of DELETE /api/v1/auth/credentials/{provider}.
type AuthDeleteResponse struct {
	Deleted  bool   `json:"deleted"`
	Engine   string `json:"engine,omitempty"`
	Provider string `json:"provider,omitempty"`
}

// AuthStatus checks whether valid agent credentials exist on the server.
func (c *Client) AuthStatus(ctx context.Context) (*AuthStatusResponse, error) {
	var resp AuthStatusResponse
	_, err := c.do(ctx, http.MethodGet, "/api/v1/auth/status", nil, nil, &resp)
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

// authStartTimeout is longer than the agent itself waits for the program.
const authStartTimeout = 3 * time.Minute

// AuthStart starts an OAuth flow or returns already authenticated. `req`
// carries the engine-specific provider/method selectors; an empty request
// (all zero fields) is sent as `{}` and selects the engine's default.
func (c *Client) AuthStart(ctx context.Context, req AuthStartRequest) (*AuthStartResponse, error) {
	// The program of the engine starts and asks its provider first.
	ctx, cancel := context.WithTimeout(ctx, authStartTimeout)
	defer cancel()
	slow := *c
	slow.HTTP = c.streamingHTTPClient()
	var resp AuthStartResponse
	_, err := slow.do(ctx, http.MethodPost, "/api/v1/auth", nil, req, &resp)
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

// AuthCode submits an OAuth authorization code.
func (c *Client) AuthCode(ctx context.Context, code string) error {
	body := map[string]string{"code": code}
	_, err := c.do(ctx, http.MethodPost, "/api/v1/auth/code", nil, body, nil)
	return err
}

// AuthCancel cancels an in-progress OAuth flow.
func (c *Client) AuthCancel(ctx context.Context) error {
	_, err := c.do(ctx, http.MethodPost, "/api/v1/auth/cancel", nil, struct{}{}, nil)
	return err
}

// AuthMethods returns available providers and auth methods for the active engine.
func (c *Client) AuthMethods(ctx context.Context) (*AuthMethodsResponse, error) {
	var resp AuthMethodsResponse
	_, err := c.do(ctx, http.MethodGet, "/api/v1/auth/methods", nil, nil, &resp)
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

// AuthSetCredentials stores a write-only credential (e.g. API key) on the worker.
func (c *Client) AuthSetCredentials(ctx context.Context, req AuthCredentialsRequest) (*AuthCredentialsResponse, error) {
	var resp AuthCredentialsResponse
	_, err := c.do(ctx, http.MethodPut, "/api/v1/auth/credentials", nil, req, &resp)
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

// AuthDeleteCredentials removes stored credentials for a provider on the worker.
func (c *Client) AuthDeleteCredentials(ctx context.Context, provider string) (*AuthDeleteResponse, error) {
	var resp AuthDeleteResponse
	path := "/api/v1/auth/credentials/" + url.PathEscape(provider)
	_, err := c.do(ctx, http.MethodDelete, path, nil, nil, &resp)
	if err != nil {
		return nil, err
	}
	return &resp, nil
}
