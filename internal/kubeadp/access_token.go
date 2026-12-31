// Copyright Contributors to the kubeadp project

package kubeadp

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// AccessTokenSpec is the token payload the operator delivers for a run. Every
// run receives ServerToken, the token of its own ServiceAccount with the
// audience of the kubeadp server, so the run's CLI acts as the run's own
// account; a run whose spec.access was granted additionally receives Token,
// the Kubernetes API token behind the run's kubeconfig. Neither token value
// is ever logged or returned by any other API; they exist only in this
// delivery payload and in the per-run files of the daemon.
type AccessTokenSpec struct {
	// Token is the run's own Kubernetes API token (no audience). Empty for a
	// run without granted spec.access; the key is always present so older
	// daemons that require it can still parse the payload.
	Token string `json:"token"`
	// ServerToken is the run's own ServiceAccount token with the audience of
	// the kubeadp server. Present for every run.
	ServerToken string `json:"server_token,omitempty"`
	ExpiresAt   string `json:"expires_at"`
	Server      string `json:"server"`
	CA          string `json:"ca,omitempty"`
	Namespace   string `json:"namespace"`
}

// PutJobAccessToken delivers or renews the access token of a job run. The
// daemon writes it into the run's private directory before the run reads it.
func (c *Client) PutJobAccessToken(ctx context.Context, jobID string, spec AccessTokenSpec) error {
	path := fmt.Sprintf("/api/v1/jobs/%s/access-token", url.PathEscape(jobID))
	_, err := c.do(ctx, http.MethodPut, path, nil, spec, nil)
	return err
}

// DeleteJobAccessToken removes the access token files of a job run.
func (c *Client) DeleteJobAccessToken(ctx context.Context, jobID string) error {
	path := fmt.Sprintf("/api/v1/jobs/%s/access-token", url.PathEscape(jobID))
	_, err := c.do(ctx, http.MethodDelete, path, nil, nil, nil)
	return err
}

// PutSessionAccessToken delivers or renews the access token of a session.
func (c *Client) PutSessionAccessToken(ctx context.Context, name string, spec AccessTokenSpec) error {
	path := fmt.Sprintf("/api/v1/sessions/%s/access-token", url.PathEscape(name))
	_, err := c.do(ctx, http.MethodPut, path, nil, spec, nil)
	return err
}

// DeleteSessionAccessToken removes the access token files of a session.
func (c *Client) DeleteSessionAccessToken(ctx context.Context, name string) error {
	path := fmt.Sprintf("/api/v1/sessions/%s/access-token", url.PathEscape(name))
	_, err := c.do(ctx, http.MethodDelete, path, nil, nil, nil)
	return err
}
