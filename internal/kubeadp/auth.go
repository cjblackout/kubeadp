// Copyright Contributors to the kubeadp project

package kubeadp

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

const (
	// authStartTimeout bounds AuthStart, which starts the engine binary and contacts its provider.
	authStartTimeout = 3 * time.Minute
	// MaxRunCredsPayloadBytes is the maximum serialized size accepted for per-run credentials.
	MaxRunCredsPayloadBytes = 8 * 1024 * 1024
)

// AuthProviderStatus reports the authentication state of one engine provider.
type AuthProviderStatus struct {
	ID            string `json:"id"`
	Authenticated bool   `json:"authenticated"`
	AuthType      string `json:"auth_type,omitempty"`
}

// AuthStatusResponse is returned by GET /api/v1/auth/status.
type AuthStatusResponse struct {
	Authenticated bool                 `json:"authenticated"`
	Engine        string               `json:"engine,omitempty"`
	Providers     []AuthProviderStatus `json:"providers,omitempty"`
}

// AuthStartResponse is returned by POST /api/v1/auth.
type AuthStartResponse struct {
	Authenticated bool   `json:"authenticated"`
	OAuthURL      string `json:"oauth_url,omitempty"`
	Code          string `json:"code,omitempty"`
	Engine        string `json:"engine,omitempty"`
	FlowType      string `json:"flow_type,omitempty"`
	Prompt        string `json:"prompt,omitempty"`
}

// AuthStartRequest is the request body for POST /api/v1/auth.
type AuthStartRequest struct {
	Provider string `json:"provider,omitempty"`
	Method   string `json:"method,omitempty"`
}

// AuthField describes one input field of an authentication method.
type AuthField struct {
	Name   string `json:"name"`
	Label  string `json:"label"`
	Secret bool   `json:"secret,omitempty"`
}

// AuthMethod describes one authentication flow offered by a provider.
type AuthMethod struct {
	ID     string      `json:"id"`
	Label  string      `json:"label"`
	Type   string      `json:"type"`
	Fields []AuthField `json:"fields,omitempty"`
}

// AuthProvider describes a provider and its supported authentication methods.
type AuthProvider struct {
	ID         string       `json:"id"`
	Name       string       `json:"name"`
	Configured bool         `json:"configured"`
	AuthType   string       `json:"auth_type,omitempty"`
	Methods    []AuthMethod `json:"methods"`
}

// AuthMethodsResponse is returned by GET /api/v1/auth/methods.
type AuthMethodsResponse struct {
	Engine    string         `json:"engine"`
	Providers []AuthProvider `json:"providers"`
}

// AuthCredentialsRequest is the request body for PUT /api/v1/auth/credentials.
type AuthCredentialsRequest struct {
	Provider string `json:"provider"`
	Method   string `json:"method,omitempty"`
	APIKey   string `json:"api_key"`
}

// AuthCredentialsResponse is returned by PUT /api/v1/auth/credentials.
type AuthCredentialsResponse struct {
	Authenticated bool   `json:"authenticated"`
	Engine        string `json:"engine,omitempty"`
	Provider      string `json:"provider,omitempty"`
}

// AuthDeleteResponse is returned by DELETE /api/v1/auth/credentials/{provider}.
type AuthDeleteResponse struct {
	Deleted  bool   `json:"deleted"`
	Engine   string `json:"engine,omitempty"`
	Provider string `json:"provider,omitempty"`
}

// AuthStatus checks the worker's current authentication status.
func (c *Client) AuthStatus(ctx context.Context) (*AuthStatusResponse, error) {
	return doJSON[AuthStatusResponse](c, ctx, http.MethodGet, "/api/v1/auth/status", nil, nil)
}

// AuthStart initiates an interactive authentication flow. It uses a 3-minute timeout
// because the engine binary starts and contacts its provider before responding.
func (c *Client) AuthStart(ctx context.Context, req AuthStartRequest) (*AuthStartResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, authStartTimeout)
	defer cancel()
	slow := *c
	slow.HTTP = c.streamingHTTPClient()
	return doJSON[AuthStartResponse](&slow, ctx, http.MethodPost, "/api/v1/auth", nil, req)
}

// AuthCode submits an OAuth authorization code.
func (c *Client) AuthCode(ctx context.Context, code string) error {
	return c.doVoid(ctx, http.MethodPost, "/api/v1/auth/code", nil, map[string]string{"code": code})
}

// AuthCancel cancels an in-progress authentication flow.
func (c *Client) AuthCancel(ctx context.Context) error {
	return c.doVoid(ctx, http.MethodPost, "/api/v1/auth/cancel", nil, struct{}{})
}

// AuthMethods returns the available authentication providers and methods.
func (c *Client) AuthMethods(ctx context.Context) (*AuthMethodsResponse, error) {
	return doJSON[AuthMethodsResponse](c, ctx, http.MethodGet, "/api/v1/auth/methods", nil, nil)
}

// AuthSetCredentials stores API key credentials for a provider.
func (c *Client) AuthSetCredentials(ctx context.Context, req AuthCredentialsRequest) (*AuthCredentialsResponse, error) {
	return doJSON[AuthCredentialsResponse](c, ctx, http.MethodPut, "/api/v1/auth/credentials", nil, req)
}

// AuthDeleteCredentials removes stored credentials for a provider.
func (c *Client) AuthDeleteCredentials(ctx context.Context, provider string) (*AuthDeleteResponse, error) {
	return doJSON[AuthDeleteResponse](c, ctx, http.MethodDelete, "/api/v1/auth/credentials/"+url.PathEscape(provider), nil, nil)
}

// AccessTokenSpec carries a short-lived Kubernetes access token for a job or session.
type AccessTokenSpec struct {
	Token       string `json:"token"`
	ServerToken string `json:"server_token,omitempty"`
	ExpiresAt   string `json:"expires_at"`
	Server      string `json:"server"`
	CA          string `json:"ca,omitempty"`
	Namespace   string `json:"namespace"`
}

// PutJobAccessToken delivers or renews the Kubernetes access token of a job.
func (c *Client) PutJobAccessToken(ctx context.Context, jobID string, spec AccessTokenSpec) error {
	return c.doVoid(ctx, http.MethodPut, "/api/v1/jobs/"+url.PathEscape(jobID)+"/access-token", nil, spec)
}

// DeleteJobAccessToken removes the Kubernetes access token of a job.
func (c *Client) DeleteJobAccessToken(ctx context.Context, jobID string) error {
	return c.doVoid(ctx, http.MethodDelete, "/api/v1/jobs/"+url.PathEscape(jobID)+"/access-token", nil, nil)
}

// PutSessionAccessToken delivers or renews the Kubernetes access token of a session.
func (c *Client) PutSessionAccessToken(ctx context.Context, name string, spec AccessTokenSpec) error {
	return c.doVoid(ctx, http.MethodPut, "/api/v1/sessions/"+url.PathEscape(name)+"/access-token", nil, spec)
}

// DeleteSessionAccessToken removes the Kubernetes access token of a session.
func (c *Client) DeleteSessionAccessToken(ctx context.Context, name string) error {
	return c.doVoid(ctx, http.MethodDelete, "/api/v1/sessions/"+url.PathEscape(name)+"/access-token", nil, nil)
}

// RunCredEntry is one secret credential (env var or mounted file) delivered to a run.
type RunCredEntry struct {
	Name      string            `json:"name"`
	Env       string            `json:"env,omitempty"`
	MountPath string            `json:"mount_path,omitempty"`
	FileMode  int32             `json:"file_mode,omitempty"`
	ValueB64  *string           `json:"value_b64,omitempty"`
	FilesB64  map[string]string `json:"files_b64,omitempty"`
}

// RunGrantsPayload lists additional sandbox path and env grants for a run.
type RunGrantsPayload struct {
	ROPaths []string `json:"ro_paths,omitempty"`
	RWPaths []string `json:"rw_paths,omitempty"`
	Env     []string `json:"env,omitempty"`
}

// RunGitSource identifies a git repository source for per-run skills.
type RunGitSource struct {
	Repository        string   `json:"repository"`
	Ref               string   `json:"ref,omitempty"`
	Path              string   `json:"path,omitempty"`
	Depth             int32    `json:"depth,omitempty"`
	RecurseSubmodules bool     `json:"recurse_submodules,omitempty"`
	Names             []string `json:"names,omitempty"`
}

// RunSkillEntry describes one skill installed for a run.
type RunSkillEntry struct {
	Name string        `json:"name"`
	Git  *RunGitSource `json:"git,omitempty"`
}

// RunMCPServerEntry describes one MCP server configured for a run.
type RunMCPServerEntry struct {
	Name    string            `json:"name"`
	Package string            `json:"package"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// RunInstructionEntry carries one instruction block for a run.
type RunInstructionEntry struct {
	Origin  string `json:"origin,omitempty"`
	Content string `json:"content"`
}

// RunCredsPayload bundles per-run credentials, grants, skills, MCP servers, and instructions.
type RunCredsPayload struct {
	Items        []RunCredEntry        `json:"items"`
	Grants       *RunGrantsPayload     `json:"grants,omitempty"`
	Skills       []RunSkillEntry       `json:"skills,omitempty"`
	MCPServers   []RunMCPServerEntry   `json:"mcp_servers,omitempty"`
	Instructions []RunInstructionEntry `json:"instructions,omitempty"`
}

// String redacts secret values so RunCredsPayload is safe to log.
func (p RunCredsPayload) String() string {
	return fmt.Sprintf("RunCredsPayload{items:%d grants:%t skills:%d mcp:%d instructions:%d [REDACTED]}",
		len(p.Items), p.Grants != nil, len(p.Skills), len(p.MCPServers), len(p.Instructions))
}

// IsEmpty reports whether the payload carries no items, grants, skills, MCP servers, or instructions.
func (p RunCredsPayload) IsEmpty() bool {
	return len(p.Items) == 0 && p.Grants == nil &&
		len(p.Skills) == 0 && len(p.MCPServers) == 0 && len(p.Instructions) == 0
}

// PutJobRunCreds delivers or renews the per-run credentials of a job.
func (c *Client) PutJobRunCreds(ctx context.Context, jobID string, payload RunCredsPayload) error {
	return c.doVoid(ctx, http.MethodPut, "/api/v1/jobs/"+url.PathEscape(jobID)+"/credentials", nil, payload)
}

// DeleteJobRunCreds removes the per-run credential files of a job.
func (c *Client) DeleteJobRunCreds(ctx context.Context, jobID string) error {
	return c.doVoid(ctx, http.MethodDelete, "/api/v1/jobs/"+url.PathEscape(jobID)+"/credentials", nil, nil)
}

// PutSessionRunCreds delivers or renews the per-run credentials of a session.
func (c *Client) PutSessionRunCreds(ctx context.Context, name string, payload RunCredsPayload) error {
	return c.doVoid(ctx, http.MethodPut, "/api/v1/sessions/"+url.PathEscape(name)+"/credentials", nil, payload)
}

// DeleteSessionRunCreds removes the per-run credential files of a session.
func (c *Client) DeleteSessionRunCreds(ctx context.Context, name string) error {
	return c.doVoid(ctx, http.MethodDelete, "/api/v1/sessions/"+url.PathEscape(name)+"/credentials", nil, nil)
}
