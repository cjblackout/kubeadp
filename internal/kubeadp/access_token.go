// Copyright Contributors to the kubeadp project

package kubeadp

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// AccessTokenSpec is the Kubernetes API token payload the operator delivers
// for a run that has spec.access. The token itself is never logged or
// returned by any other API; it exists only in this delivery payload and in
// the per-run files of the daemon.
type AccessTokenSpec struct {
	Token     string `json:"token"`
	ExpiresAt string `json:"expires_at"`
	Server    string `json:"server"`
	CA        string `json:"ca,omitempty"`
	Namespace string `json:"namespace"`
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
