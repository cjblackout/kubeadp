// Copyright Contributors to the kubeadp project

package kubeadp

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// MaxRunCredsPayloadBytes is the maximum JSON size accepted by the daemon for
// a per-run credentials and settings payload.
const MaxRunCredsPayloadBytes = 8 * 1024 * 1024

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

// RunGrantsPayload carries sandbox grants (paths and env patterns) for one run.
type RunGrantsPayload struct {
	ROPaths []string `json:"ro_paths,omitempty"`
	RWPaths []string `json:"rw_paths,omitempty"`
	Env     []string `json:"env,omitempty"`
}

// RunGitSource describes a Git repository the daemon fetches with hardened git.
type RunGitSource struct {
	Repository        string   `json:"repository"`
	Ref               string   `json:"ref,omitempty"`
	Path              string   `json:"path,omitempty"`
	Depth             int32    `json:"depth,omitempty"`
	RecurseSubmodules bool     `json:"recurse_submodules,omitempty"`
	Names             []string `json:"names,omitempty"`
}

// RunFileEntry describes one resolved context entry handed to a single run.
// Inline content is base64-encoded; Git sources are fetched by the daemon.
type RunFileEntry struct {
	Name       string        `json:"name"`
	MountPath  string        `json:"mount_path,omitempty"`
	ContentB64 *string       `json:"content_b64,omitempty"`
	FileMode   int32         `json:"file_mode,omitempty"`
	Git        *RunGitSource `json:"git,omitempty"`
}

// RunSkillEntry describes one skill source handed to a single run.
type RunSkillEntry struct {
	Name string        `json:"name"`
	Git  *RunGitSource `json:"git,omitempty"`
}

// RunMCPServerEntry describes one MCP server handed to a single run.
type RunMCPServerEntry struct {
	Name    string            `json:"name"`
	Package string            `json:"package"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// RunInstructionEntry carries one resolved instruction block in join order.
type RunInstructionEntry struct {
	Origin  string `json:"origin,omitempty"`
	Content string `json:"content"`
}

// RunCredsPayload is the set of resolved credentials and run settings for one run.
// Its String method hides all secret values and content so accidental formatting stays safe.
type RunCredsPayload struct {
	Items        []RunCredEntry        `json:"items"`
	Grants       *RunGrantsPayload     `json:"grants,omitempty"`
	Files        []RunFileEntry        `json:"files,omitempty"`
	Skills       []RunSkillEntry       `json:"skills,omitempty"`
	MCPServers   []RunMCPServerEntry   `json:"mcp_servers,omitempty"`
	Instructions []RunInstructionEntry `json:"instructions,omitempty"`
}

// String redacts every secret value and content entry in the payload.
func (p RunCredsPayload) String() string {
	hasGrants := p.Grants != nil
	return fmt.Sprintf("RunCredsPayload{items:%d grants:%t files:%d skills:%d mcp:%d instructions:%d [REDACTED]}",
		len(p.Items), hasGrants, len(p.Files), len(p.Skills), len(p.MCPServers), len(p.Instructions))
}

// IsEmpty reports whether the payload carries no credentials and no run settings.
func (p RunCredsPayload) IsEmpty() bool {
	return len(p.Items) == 0 && p.Grants == nil && len(p.Files) == 0 &&
		len(p.Skills) == 0 && len(p.MCPServers) == 0 && len(p.Instructions) == 0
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
