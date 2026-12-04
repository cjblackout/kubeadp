// Copyright Contributors to the kubeadp project

package kubeadp

import (
	"context"
	"net/http"
)

// AuthStatusResponse represents the response of GET /api/v1/auth/status.
type AuthStatusResponse struct {
	Authenticated bool `json:"authenticated"`
}

// AuthStartResponse represents the response of POST /api/v1/auth.
type AuthStartResponse struct {
	Authenticated bool   `json:"authenticated,omitempty"`
	OAuthURL      string `json:"oauth_url,omitempty"`
	Code          string `json:"code,omitempty"`
	Engine        string `json:"engine,omitempty"`
	Prompt        string `json:"prompt,omitempty"`
}

// AuthStartRequest is the optional body of POST /api/v1/auth. It carries the
// engine-specific selectors for the NATIVE login flow (e.g. opencode requires
// a provider id and an auth method label); both are optional and engine-tied.
type AuthStartRequest struct {
	Provider string `json:"provider,omitempty"`
	Method   string `json:"method,omitempty"`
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

// AuthStart starts an OAuth flow or returns already authenticated. `req`
// carries the engine-specific provider/method selectors; an empty request
// (all zero fields) is sent as `{}` and selects the engine's default.
func (c *Client) AuthStart(ctx context.Context, req AuthStartRequest) (*AuthStartResponse, error) {
	var resp AuthStartResponse
	_, err := c.do(ctx, http.MethodPost, "/api/v1/auth", nil, req, &resp)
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
