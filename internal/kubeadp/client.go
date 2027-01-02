package kubeadp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/cjblackout/kubeadp/internal/logging"
)

const (
	defaultTimeout   = 30 * time.Second
	defaultBodyLimit = 4 << 20

	FeatureSessionsApply = "sessions.apply"
	FeatureA2ADeliver    = "a2a.deliver"
)

var (
	ErrNotFound             = errors.New("not found")
	ErrConflict             = errors.New("conflict")
	ErrUnsupported          = errors.New("unsupported")
	ErrUnauthorized         = errors.New("unauthorized")
	ErrProviderQuotaDenied  = errors.New("provider quota denied")
	ErrSessionDefinedInFile = errors.New("session defined in file")
	ErrInvalidConfig        = errors.New("invalid session config")
	ErrRateLimited          = errors.New("rate limited")
)

type APIError struct {
	Status     int    `json:"-"`
	Code       string `json:"code,omitempty"`
	Message    string `json:"error,omitempty"`
	RetryAfter string `json:"-"`
}

func (e *APIError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("kubeadp api error (status %d, code %s): %s", e.Status, e.Code, e.Message)
	}
	return fmt.Sprintf("kubeadp api error (status %d): %s", e.Status, e.Message)
}

func (e *APIError) Is(target error) bool {
	switch target {
	case ErrNotFound:
		return e.Status == http.StatusNotFound || e.Code == "not_found" || e.Code == "session_not_found"
	case ErrConflict:
		return e.Status == http.StatusConflict || e.Code == "conflict" || e.Code == "not_running"
	case ErrUnsupported:
		return e.Status == http.StatusNotImplemented || e.Code == "unsupported"
	case ErrUnauthorized:
		return e.Status == http.StatusUnauthorized || e.Code == "unauthorized"
	case ErrProviderQuotaDenied:
		return e.Code == "provider_quota_denied"
	case ErrRateLimited:
		return e.Status == http.StatusTooManyRequests || e.Code == "rate_limited"
	default:
		return false
	}
}

func IsNotFound(err error) bool            { return errors.Is(err, ErrNotFound) }
func IsConflict(err error) bool            { return errors.Is(err, ErrConflict) }
func IsUnsupported(err error) bool         { return errors.Is(err, ErrUnsupported) }
func IsUnauthorized(err error) bool        { return errors.Is(err, ErrUnauthorized) }
func IsProviderQuotaDenied(err error) bool { return errors.Is(err, ErrProviderQuotaDenied) }

func IsSessionDefinedInFile(err error) bool {
	if errors.Is(err, ErrSessionDefinedInFile) {
		return true
	}
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == http.StatusConflict && ae.Code == "session_defined_in_file"
}

func IsInvalidConfig(err error) bool {
	if errors.Is(err, ErrInvalidConfig) {
		return true
	}
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != http.StatusBadRequest {
		return false
	}
	return ae.Code == "invalid_body" || ae.Code == "invalid_config" || ae.Code == "invalid_name"
}

func IsRateLimited(err error) bool {
	if errors.Is(err, ErrRateLimited) {
		return true
	}
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == http.StatusTooManyRequests
}

type Option func(*Client)

func WithHTTPClient(httpClient *http.Client) Option {
	return func(c *Client) {
		if httpClient != nil {
			c.HTTP = httpClient
		}
	}
}

func WithTimeout(timeout time.Duration) Option {
	return func(c *Client) {
		if c.HTTP != nil {
			c.HTTP.Timeout = timeout
		}
	}
}

type Client struct {
	BaseURL string
	Token   string
	HTTP    *http.Client
}

func refuseRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

func New(baseURL, token string, opts ...Option) (*Client, error) {
	if baseURL == "" {
		return nil, errors.New("baseURL must not be empty")
	}
	u, err := url.Parse(baseURL)
	if err != nil {
		return nil, fmt.Errorf("invalid baseURL: %w", err)
	}
	if u.Scheme != "http" {
		return nil, fmt.Errorf("invalid scheme %q: only http is supported", u.Scheme)
	}
	if u.Host == "" {
		return nil, errors.New("baseURL must include a valid host")
	}

	c := &Client{
		BaseURL: strings.TrimRight(baseURL, "/"),
		Token:   token,
		HTTP: &http.Client{
			Timeout:       defaultTimeout,
			CheckRedirect: refuseRedirect,
		},
	}
	for _, opt := range opts {
		opt(c)
	}
	if c.HTTP.CheckRedirect == nil {
		c.HTTP.CheckRedirect = refuseRedirect
	}
	return c, nil
}

func (c *Client) streamingHTTPClient() *http.Client {
	if c.HTTP == nil {
		return &http.Client{CheckRedirect: refuseRedirect}
	}
	clone := *c.HTTP
	clone.Timeout = 0
	return &clone
}

type CommandEnvelope struct {
	StdoutLines []string        `json:"stdout_lines,omitempty"`
	StderrLines []string        `json:"stderr_lines,omitempty"`
	ExitCode    int             `json:"exit_code,omitempty"`
	Data        json.RawMessage `json:"data,omitempty"`
}

func isCommandEnvelope(body []byte) bool {
	var raw map[string]json.RawMessage
	if json.Unmarshal(body, &raw) != nil {
		return false
	}
	data, ok := raw["data"]
	if !ok || string(data) == "null" {
		return false
	}
	for k := range raw {
		switch k {
		case "stdout_lines", "stderr_lines", "exit_code", "data":
		default:
			return false
		}
	}
	return true
}

func decodeDataOrDirect(body []byte, out any) error {
	if len(body) == 0 {
		return nil
	}
	if isCommandEnvelope(body) {
		var env CommandEnvelope
		if json.Unmarshal(body, &env) == nil && len(env.Data) > 0 && string(env.Data) != "null" {
			if json.Unmarshal(env.Data, out) == nil {
				return nil
			}
		}
	}
	return json.Unmarshal(body, out)
}

func (c *Client) DoRaw(ctx context.Context, method, path string, body any) (int, []byte, error) {
	resp, data, err := c.doRaw(ctx, method, path, nil, body, nil)
	if resp != nil {
		return resp.StatusCode, data, err
	}
	return 0, data, err
}

func (c *Client) do(ctx context.Context, method, path string, query url.Values, body any, out any) (*http.Response, error) {
	resp, respBody, err := c.doRaw(ctx, method, path, query, body, nil)
	if err != nil || out == nil {
		return resp, err
	}
	switch dst := out.(type) {
	case *string:
		*dst = string(respBody)
		return resp, nil
	case *[]byte:
		*dst = respBody
		return resp, nil
	default:
		return resp, decodeDataOrDirect(respBody, out)
	}
}

func doJSON[T any](c *Client, ctx context.Context, method, path string, query url.Values, body any) (*T, error) {
	var out T
	if _, err := c.do(ctx, method, path, query, body, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *Client) doVoid(ctx context.Context, method, path string, query url.Values, body any) error {
	_, err := c.do(ctx, method, path, query, body, nil)
	return err
}

func (c *Client) buildRequest(ctx context.Context, method, path string, query url.Values, body any, headers map[string]string) (*http.Request, error) {
	reqURL := c.BaseURL + path
	if len(query) > 0 {
		reqURL += "?" + query.Encode()
	}
	var reader io.Reader
	if body != nil {
		switch b := body.(type) {
		case io.Reader:
			reader = b
		case []byte:
			reader = bytes.NewReader(b)
		case string:
			reader = strings.NewReader(b)
		default:
			encoded, err := json.Marshal(body)
			if err != nil {
				return nil, fmt.Errorf("marshaling request body: %w", err)
			}
			reader = bytes.NewReader(encoded)
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, reqURL, reader)
	if err != nil {
		return nil, fmt.Errorf("creating request: %w", err)
	}
	if rid := logging.RequestIDFromContext(ctx); rid != "" {
		req.Header.Set("X-Request-Id", rid)
	}
	if body != nil && req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	return req, nil
}

func (c *Client) doRaw(ctx context.Context, method, path string, query url.Values, body any, extraHeaders map[string]string) (*http.Response, []byte, error) {
	req, err := c.buildRequest(ctx, method, path, query, body, extraHeaders)
	if err != nil {
		return nil, nil, err
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("executing request: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	const limit = int64(defaultBodyLimit)
	respBody, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return resp, nil, fmt.Errorf("reading response body: %w", err)
	}
	if int64(len(respBody)) > limit {
		return resp, nil, fmt.Errorf("response body exceeds the %d byte limit", limit)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp, respBody, parseAPIError(resp.StatusCode, respBody)
	}
	return resp, respBody, nil
}

func (c *Client) streamGET(ctx context.Context, path string, query url.Values, headers map[string]string) (*http.Response, error) {
	req, err := c.buildRequest(ctx, http.MethodGet, path, query, nil, headers)
	if err != nil {
		return nil, err
	}
	resp, err := c.streamingHTTPClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("executing request: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return nil, parseAPIError(resp.StatusCode, body)
	}
	return resp, nil
}

func parseAPIError(status int, body []byte) *APIError {
	ae := &APIError{Status: status}
	var payload struct {
		Error   json.RawMessage `json:"error"`
		Code    string          `json:"code"`
		Message string          `json:"message"`
		Title   string          `json:"title"`
	}
	if len(body) > 0 && json.Unmarshal(body, &payload) == nil {
		ae.Code = payload.Code
		if len(payload.Error) > 0 {
			var s string
			if json.Unmarshal(payload.Error, &s) == nil && s != "" {
				ae.Message = s
			} else {
				var nested struct {
					Code    string `json:"code"`
					Message string `json:"message"`
				}
				if json.Unmarshal(payload.Error, &nested) == nil {
					if nested.Code != "" && ae.Code == "" {
						ae.Code = nested.Code
					}
					if nested.Message != "" {
						ae.Message = nested.Message
					}
				}
			}
		}
		if ae.Message == "" {
			if payload.Message != "" {
				ae.Message = payload.Message
			} else if payload.Title != "" {
				ae.Message = payload.Title
			}
		}
	}
	if ae.Message == "" {
		msg := strings.TrimSpace(string(body))
		if len(msg) > 300 {
			msg = msg[:300] + "..."
		}
		ae.Message = msg
	}
	return ae
}

type CapabilitiesResponse struct {
	Capabilities []CapabilityTable `json:"capabilities,omitempty"`
	Engines      []CapabilityTable `json:"engines,omitempty"`
	Defaults     map[string]string `json:"defaults,omitempty"`
	Features     []string          `json:"features,omitempty"`
}

type CapabilityTable struct {
	Engine         string            `json:"engine"`
	Transport      string            `json:"transport,omitempty"`
	Endpoints      map[string]string `json:"endpoints"`
	InjectChannels []string          `json:"inject_channels,omitempty"`
}

func (r *CapabilitiesResponse) Has(feature string) bool {
	if r == nil {
		return false
	}
	for _, f := range r.Features {
		if f == feature {
			return true
		}
	}
	return false
}

func (c *Client) Capabilities(ctx context.Context) (*CapabilitiesResponse, error) {
	resp, err := doJSON[CapabilitiesResponse](c, ctx, http.MethodGet, "/api/v1/capabilities", nil, nil)
	if err != nil {
		return nil, err
	}
	if len(resp.Capabilities) == 0 && len(resp.Engines) > 0 {
		resp.Capabilities = resp.Engines
	}
	return resp, nil
}

func (c *Client) Features(ctx context.Context) ([]string, error) {
	caps, err := c.Capabilities(ctx)
	if err != nil {
		return nil, err
	}
	return caps.Features, nil
}

func (c *Client) DeliverA2AMessage(ctx context.Context, body any, out any) (*http.Response, error) {
	return c.do(ctx, http.MethodPost, "/api/v1/a2a/deliver", nil, body, out)
}
