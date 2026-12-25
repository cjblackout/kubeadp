// Copyright Contributors to the kubeadp project

package kubeadp

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// RunCredEntry describes one resolved credential handed to a single run.
// Secret bytes are base64-encoded so binary Secrets (keystores, p12, certs)
// survive JSON transport intact. Secret values exist only in this delivery
// payload and in the daemon's private per-run directory.
type RunCredEntry struct {
	Name      string            `json:"name"`
	Env       string            `json:"env,omitempty"`
	MountPath string            `json:"mount_path,omitempty"`
	FileMode  int32             `json:"file_mode,omitempty"`
	ValueB64  *string           `json:"value_b64,omitempty"`
	FilesB64  map[string]string `json:"files_b64,omitempty"`
}

// RunCredsPayload is the set of resolved credentials for one run.
// Its String method hides all secret values so accidental formatting stays safe.
type RunCredsPayload struct {
	Items []RunCredEntry `json:"items"`
}

// String redacts every secret value in the payload.
func (p RunCredsPayload) String() string {
	return fmt.Sprintf("RunCredsPayload{items:%d [REDACTED]}", len(p.Items))
}

// PutJobRunCreds delivers or renews the per-run credentials of a job.
func (c *Client) PutJobRunCreds(ctx context.Context, jobID string, payload RunCredsPayload) error {
	path := fmt.Sprintf("/api/v1/jobs/%s/credentials", url.PathEscape(jobID))
	_, err := c.do(ctx, http.MethodPut, path, nil, payload, nil)
	return err
}

// DeleteJobRunCreds removes the per-run credential files of a job.
func (c *Client) DeleteJobRunCreds(ctx context.Context, jobID string) error {
	path := fmt.Sprintf("/api/v1/jobs/%s/credentials", url.PathEscape(jobID))
	_, err := c.do(ctx, http.MethodDelete, path, nil, nil, nil)
	return err
}

// PutSessionRunCreds delivers or renews the per-run credentials of a session.
func (c *Client) PutSessionRunCreds(ctx context.Context, name string, payload RunCredsPayload) error {
	path := fmt.Sprintf("/api/v1/sessions/%s/credentials", url.PathEscape(name))
	_, err := c.do(ctx, http.MethodPut, path, nil, payload, nil)
	return err
}

// DeleteSessionRunCreds removes the per-run credential files of a session.
func (c *Client) DeleteSessionRunCreds(ctx context.Context, name string) error {
	path := fmt.Sprintf("/api/v1/sessions/%s/credentials", url.PathEscape(name))
	_, err := c.do(ctx, http.MethodDelete, path, nil, nil, nil)
	return err
}
