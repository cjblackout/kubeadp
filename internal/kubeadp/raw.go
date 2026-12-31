// Copyright Contributors to the kubeadp project

package kubeadp

import "context"

// DoRaw sends a raw HTTP request to the worker daemon and returns the HTTP status code and response body.
func (c *Client) DoRaw(ctx context.Context, method, path string, body any) (int, []byte, error) {
	resp, data, err := c.doRaw(ctx, method, path, nil, body, nil)
	if resp != nil {
		return resp.StatusCode, data, err
	}
	return 0, data, err
}
