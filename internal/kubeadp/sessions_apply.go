// Copyright Contributors to the kubeadp project

package kubeadp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
)

// Applied outcomes returned by PUT /api/v1/sessions/{name}.
const (
	SessionAppliedCreated   = "created"
	SessionAppliedReplaced  = "replaced"
	SessionAppliedUnchanged = "unchanged"
)

// Sentinel errors for declarative session apply/delete.
var (
	ErrSessionDefinedInFile = errors.New("session defined in file")
	ErrInvalidConfig        = errors.New("invalid session config")
	ErrRateLimited          = errors.New("rate limited")
)

// ApplySessionResult is the response from PUT /api/v1/sessions/{name}.
type ApplySessionResult struct {
	Session
	ConfigHash string `json:"config_hash"`
	Applied    string `json:"applied"`
}

// IsSessionDefinedInFile reports whether the error is a 409 session_defined_in_file conflict.
func IsSessionDefinedInFile(err error) bool {
	if errors.Is(err, ErrSessionDefinedInFile) {
		return true
	}
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusConflict && apiErr.Code == "session_defined_in_file"
}

// IsInvalidConfig reports whether the error is a 400 invalid_body|invalid_config|invalid_name error.
func IsInvalidConfig(err error) bool {
	if errors.Is(err, ErrInvalidConfig) {
		return true
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Status != http.StatusBadRequest {
		return false
	}
	switch apiErr.Code {
	case "invalid_body", "invalid_config", "invalid_name":
		return true
	default:
		return false
	}
}

// IsRateLimited reports whether the error is a 429 rate_limited response.
func IsRateLimited(err error) bool {
	if errors.Is(err, ErrRateLimited) {
		return true
	}
	var apiErr *APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusTooManyRequests
}

// ApplySession declaratively creates or updates a session via PUT /api/v1/sessions/{name}.
func (c *Client) ApplySession(ctx context.Context, name string, session any) (*ApplySessionResult, error) {
	path := fmt.Sprintf("/api/v1/sessions/%s", url.PathEscape(name))
	var res ApplySessionResult
	_, err := c.do(ctx, http.MethodPut, path, nil, session, &res)
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// DeleteSession deletes an API-managed session via DELETE /api/v1/sessions/{name}.
func (c *Client) DeleteSession(ctx context.Context, name string) error {
	path := fmt.Sprintf("/api/v1/sessions/%s", url.PathEscape(name))
	_, err := c.do(ctx, http.MethodDelete, path, nil, nil, nil)
	return err
}
