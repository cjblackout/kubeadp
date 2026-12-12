// Copyright Contributors to the kubeadp project

package kubeadp

import (
	"context"
	"net/http"
	"net/url"
)

// Logs fetches agent-level control-plane logs from GET /api/v1/logs.
func (c *Client) Logs(ctx context.Context, query url.Values) ([]byte, int, string, error) {
	resp, body, err := c.doRaw(ctx, http.MethodGet, "/api/v1/logs", query, nil, nil)
	if err != nil {
		return nil, 0, "", err
	}
	return body, resp.StatusCode, resp.Header.Get("Content-Type"), nil
}
