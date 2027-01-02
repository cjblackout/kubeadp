package kubeadp

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

const (
	authStartTimeout        = 3 * time.Minute
	MaxRunCredsPayloadBytes = 8 * 1024 * 1024
)

type AuthProviderStatus struct {
	ID            string `json:"id"`
	Authenticated bool   `json:"authenticated"`
	AuthType      string `json:"auth_type,omitempty"`
}

type AuthStatusResponse struct {
	Authenticated bool                 `json:"authenticated"`
	Engine        string               `json:"engine,omitempty"`
	Providers     []AuthProviderStatus `json:"providers,omitempty"`
}

type AuthStartResponse struct {
	Authenticated bool   `json:"authenticated"`
	OAuthURL      string `json:"oauth_url,omitempty"`
	Code          string `json:"code,omitempty"`
	Engine        string `json:"engine,omitempty"`
	FlowType      string `json:"flow_type,omitempty"`
	Prompt        string `json:"prompt,omitempty"`
}

type AuthStartRequest struct {
	Provider string `json:"provider,omitempty"`
	Method   string `json:"method,omitempty"`
}

type AuthField struct {
	Name   string `json:"name"`
	Label  string `json:"label"`
	Secret bool   `json:"secret,omitempty"`
}

type AuthMethod struct {
	ID     string      `json:"id"`
	Label  string      `json:"label"`
	Type   string      `json:"type"`
	Fields []AuthField `json:"fields,omitempty"`
}

type AuthProvider struct {
	ID         string       `json:"id"`
	Name       string       `json:"name"`
	Configured bool         `json:"configured"`
	AuthType   string       `json:"auth_type,omitempty"`
	Methods    []AuthMethod `json:"methods"`
}

type AuthMethodsResponse struct {
	Engine    string         `json:"engine"`
	Providers []AuthProvider `json:"providers"`
}

type AuthCredentialsRequest struct {
	Provider string `json:"provider"`
	Method   string `json:"method,omitempty"`
	APIKey   string `json:"api_key"`
}

type AuthCredentialsResponse struct {
	Authenticated bool   `json:"authenticated"`
	Engine        string `json:"engine,omitempty"`
	Provider      string `json:"provider,omitempty"`
}

type AuthDeleteResponse struct {
	Deleted  bool   `json:"deleted"`
	Engine   string `json:"engine,omitempty"`
	Provider string `json:"provider,omitempty"`
}

func (c *Client) AuthStatus(ctx context.Context) (*AuthStatusResponse, error) {
	return doJSON[AuthStatusResponse](c, ctx, http.MethodGet, "/api/v1/auth/status", nil, nil)
}

func (c *Client) AuthStart(ctx context.Context, req AuthStartRequest) (*AuthStartResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, authStartTimeout)
	defer cancel()
	slow := *c
	slow.HTTP = c.streamingHTTPClient()
	return doJSON[AuthStartResponse](&slow, ctx, http.MethodPost, "/api/v1/auth", nil, req)
}

func (c *Client) AuthCode(ctx context.Context, code string) error {
	return c.doVoid(ctx, http.MethodPost, "/api/v1/auth/code", nil, map[string]string{"code": code})
}

func (c *Client) AuthCancel(ctx context.Context) error {
	return c.doVoid(ctx, http.MethodPost, "/api/v1/auth/cancel", nil, struct{}{})
}

func (c *Client) AuthMethods(ctx context.Context) (*AuthMethodsResponse, error) {
	return doJSON[AuthMethodsResponse](c, ctx, http.MethodGet, "/api/v1/auth/methods", nil, nil)
}

func (c *Client) AuthSetCredentials(ctx context.Context, req AuthCredentialsRequest) (*AuthCredentialsResponse, error) {
	return doJSON[AuthCredentialsResponse](c, ctx, http.MethodPut, "/api/v1/auth/credentials", nil, req)
}

func (c *Client) AuthDeleteCredentials(ctx context.Context, provider string) (*AuthDeleteResponse, error) {
	return doJSON[AuthDeleteResponse](c, ctx, http.MethodDelete, "/api/v1/auth/credentials/"+url.PathEscape(provider), nil, nil)
}

type AccessTokenSpec struct {
	Token       string `json:"token"`
	ServerToken string `json:"server_token,omitempty"`
	ExpiresAt   string `json:"expires_at"`
	Server      string `json:"server"`
	CA          string `json:"ca,omitempty"`
	Namespace   string `json:"namespace"`
}

func (c *Client) PutJobAccessToken(ctx context.Context, jobID string, spec AccessTokenSpec) error {
	return c.doVoid(ctx, http.MethodPut, "/api/v1/jobs/"+url.PathEscape(jobID)+"/access-token", nil, spec)
}

func (c *Client) DeleteJobAccessToken(ctx context.Context, jobID string) error {
	return c.doVoid(ctx, http.MethodDelete, "/api/v1/jobs/"+url.PathEscape(jobID)+"/access-token", nil, nil)
}

func (c *Client) PutSessionAccessToken(ctx context.Context, name string, spec AccessTokenSpec) error {
	return c.doVoid(ctx, http.MethodPut, "/api/v1/sessions/"+url.PathEscape(name)+"/access-token", nil, spec)
}

func (c *Client) DeleteSessionAccessToken(ctx context.Context, name string) error {
	return c.doVoid(ctx, http.MethodDelete, "/api/v1/sessions/"+url.PathEscape(name)+"/access-token", nil, nil)
}

type RunCredEntry struct {
	Name      string            `json:"name"`
	Env       string            `json:"env,omitempty"`
	MountPath string            `json:"mount_path,omitempty"`
	FileMode  int32             `json:"file_mode,omitempty"`
	ValueB64  *string           `json:"value_b64,omitempty"`
	FilesB64  map[string]string `json:"files_b64,omitempty"`
}

type RunGrantsPayload struct {
	ROPaths []string `json:"ro_paths,omitempty"`
	RWPaths []string `json:"rw_paths,omitempty"`
	Env     []string `json:"env,omitempty"`
}

type RunGitSource struct {
	Repository        string   `json:"repository"`
	Ref               string   `json:"ref,omitempty"`
	Path              string   `json:"path,omitempty"`
	Depth             int32    `json:"depth,omitempty"`
	RecurseSubmodules bool     `json:"recurse_submodules,omitempty"`
	Names             []string `json:"names,omitempty"`
}

type RunSkillEntry struct {
	Name string        `json:"name"`
	Git  *RunGitSource `json:"git,omitempty"`
}

type RunMCPServerEntry struct {
	Name    string            `json:"name"`
	Package string            `json:"package"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

type RunInstructionEntry struct {
	Origin  string `json:"origin,omitempty"`
	Content string `json:"content"`
}

type RunCredsPayload struct {
	Items        []RunCredEntry        `json:"items"`
	Grants       *RunGrantsPayload     `json:"grants,omitempty"`
	Skills       []RunSkillEntry       `json:"skills,omitempty"`
	MCPServers   []RunMCPServerEntry   `json:"mcp_servers,omitempty"`
	Instructions []RunInstructionEntry `json:"instructions,omitempty"`
}

func (p RunCredsPayload) String() string {
	return fmt.Sprintf("RunCredsPayload{items:%d grants:%t skills:%d mcp:%d instructions:%d [REDACTED]}",
		len(p.Items), p.Grants != nil, len(p.Skills), len(p.MCPServers), len(p.Instructions))
}

func (p RunCredsPayload) IsEmpty() bool {
	return len(p.Items) == 0 && p.Grants == nil &&
		len(p.Skills) == 0 && len(p.MCPServers) == 0 && len(p.Instructions) == 0
}

func (c *Client) PutJobRunCreds(ctx context.Context, jobID string, payload RunCredsPayload) error {
	return c.doVoid(ctx, http.MethodPut, "/api/v1/jobs/"+url.PathEscape(jobID)+"/credentials", nil, payload)
}

func (c *Client) DeleteJobRunCreds(ctx context.Context, jobID string) error {
	return c.doVoid(ctx, http.MethodDelete, "/api/v1/jobs/"+url.PathEscape(jobID)+"/credentials", nil, nil)
}

func (c *Client) PutSessionRunCreds(ctx context.Context, name string, payload RunCredsPayload) error {
	return c.doVoid(ctx, http.MethodPut, "/api/v1/sessions/"+url.PathEscape(name)+"/credentials", nil, payload)
}

func (c *Client) DeleteSessionRunCreds(ctx context.Context, name string) error {
	return c.doVoid(ctx, http.MethodDelete, "/api/v1/sessions/"+url.PathEscape(name)+"/credentials", nil, nil)
}
