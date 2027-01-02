// Copyright Contributors to the kubeadp project

package kubeadp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
)

// EngineSetupInfo reports the engine setup state returned by GET /api/v1/info.
// State is one of "ready", "required", or "blocked".
type EngineSetupInfo struct {
	State  string `json:"state,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// ServerInfo represents the server snapshot returned by GET /api/v1/info.
type ServerInfo struct {
	BootID       string         `json:"boot_id,omitempty"`
	Server       map[string]any `json:"server,omitempty"`
	Config       map[string]any `json:"config,omitempty"`
	Capacity     map[string]any `json:"capacity,omitempty"`
	Disk         map[string]any `json:"disk,omitempty"`
	Storage      map[string]any `json:"storage,omitempty"`
	Auth         map[string]any `json:"auth,omitempty"`
	Toolchains   map[string]any `json:"toolchains,omitempty"`
	Sandbox      map[string]any `json:"sandbox,omitempty"`
	Instructions map[string]any `json:"instructions,omitempty"`
	Features     []string       `json:"features,omitempty"`
	// EngineSetup reports the engine's interactive setup status ("ready",
	// "required", or "blocked") with an optional reason. Nil on older daemons.
	EngineSetup *EngineSetupInfo `json:"engine_setup,omitempty"`
	// HindsightMemory mirrors the worker's `hindsight_memory` info section.
	HindsightMemory map[string]any  `json:"hindsight_memory,omitempty"`
	Raw             json.RawMessage `json:"-"`
}

func (s *ServerInfo) UnmarshalJSON(b []byte) error {
	s.Raw = append(s.Raw[:0], b...)
	type Alias ServerInfo
	var aux Alias
	if err := json.Unmarshal(b, &aux); err != nil {
		var top map[string]json.RawMessage
		if topErr := json.Unmarshal(b, &top); topErr != nil {
			return err
		}
		decodeMap := func(key string, dst any) {
			raw, ok := top[key]
			if !ok || len(raw) == 0 || string(raw) == "null" {
				return
			}
			if uErr := json.Unmarshal(raw, dst); uErr != nil {
				TolerantDecodeFallbacks.Add(1)
			}
		}
		decodeMap("boot_id", &s.BootID)
		decodeMap("server", &s.Server)
		decodeMap("config", &s.Config)
		decodeMap("capacity", &s.Capacity)
		decodeMap("disk", &s.Disk)
		decodeMap("storage", &s.Storage)
		decodeMap("auth", &s.Auth)
		decodeMap("toolchains", &s.Toolchains)
		decodeMap("sandbox", &s.Sandbox)
		decodeMap("instructions", &s.Instructions)
		decodeMap("features", &s.Features)
		decodeMap("engine_setup", &s.EngineSetup)
		decodeMap("hindsight_memory", &s.HindsightMemory)
		return nil
	}
	*s = ServerInfo(aux)
	s.Raw = append([]byte(nil), b...)
	return nil
}

// ModelEntry represents a model listed by GET /api/v1/models.
type ModelEntry struct {
	ID          string `json:"id"`
	Label       string `json:"label,omitempty"`
	Name        string `json:"name,omitempty"`
	Provider    string `json:"provider,omitempty"`
	Description string `json:"description,omitempty"`
}

// ModelsResponse is the response of GET /api/v1/models.
type ModelsResponse struct {
	Models []ModelEntry `json:"models"`
}

// QuotaEntry represents quota usage for an engine or model.
type QuotaEntry struct {
	Name      string  `json:"name"`
	Used      int64   `json:"used,omitempty"`
	Limit     int64   `json:"limit,omitempty"`
	Remaining int64   `json:"remaining,omitempty"`
	Percent   float64 `json:"percent,omitempty"`
}

// QuotaResponse represents the response of GET /api/v1/quota.
type QuotaResponse struct {
	Buckets   []QuotaEntry `json:"buckets,omitempty"`
	FetchedAt string       `json:"fetched_at,omitempty"`
	Pacing    any          `json:"pacing,omitempty"`
	// Snapshots holds the normalised provider quota snapshots, one per engine/account.
	// Only populated when the worker has provider quota configured.
	Snapshots []QuotaSnapshot `json:"snapshots,omitempty"`
	// Decision holds the worker's evaluation of the provider snapshot.
	// Only populated when the worker has provider quota configured.
	Decision *QuotaDecision  `json:"decision,omitempty"`
	Raw      json.RawMessage `json:"-"`
}

func (q *QuotaResponse) UnmarshalJSON(b []byte) error {
	q.Raw = append(q.Raw[:0], b...)
	type Alias QuotaResponse
	var aux Alias
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	*q = QuotaResponse(aux)
	q.Raw = append([]byte(nil), b...)
	return nil
}

// ProjectEntry represents a project repository in the worker workspace.
type ProjectEntry struct {
	Name         string `json:"name"`
	Path         string `json:"path,omitempty"`
	Source       string `json:"source,omitempty"`
	Branch       string `json:"branch,omitempty"`
	Head         string `json:"head,omitempty"`
	Shallow      bool   `json:"shallow"`
	CheckoutTime string `json:"checkout_time,omitempty"`
	JobsCount    int    `json:"jobs_count,omitempty"`
	// Note is the reason a repository has no checkout yet (empty when checked out).
	Note string `json:"note,omitempty"`
}

// ProjectsResponse represents GET /api/v1/projects.
type ProjectsResponse struct {
	Projects []ProjectEntry `json:"projects"`
}

// GCRequest specifies parameters for POST /api/v1/gc.
type GCRequest struct {
	OlderThan string `json:"older_than,omitempty"`
	Project   string `json:"project,omitempty"`
	MaxJobs   *int   `json:"max_jobs,omitempty"`
	DryRun    bool   `json:"dry_run,omitempty"`
	PurgeLogs bool   `json:"purge_logs,omitempty"`
}

// GCResult represents the response of POST /api/v1/gc.
type GCResult struct {
	RemovedJobs       int  `json:"removed_jobs"`
	RemovedOrphanLogs int  `json:"removed_orphan_logs"`
	SkippedJobs       int  `json:"skipped_jobs"`
	DryRun            bool `json:"dry_run"`
}

// InitRequest specifies parameters for POST /api/v1/init.
type InitRequest struct {
	FromEnv          string `json:"from_env,omitempty"`
	To               string `json:"to,omitempty"`
	HindsightURL     string `json:"hindsight_url,omitempty"`
	HindsightAPIKey  string `json:"hindsight_api_key,omitempty"`
	HindsightProfile string `json:"hindsight_profile,omitempty"`
}

// Info returns server health and capability snapshot.
func (c *Client) Info(ctx context.Context) (*ServerInfo, error) {
	var info ServerInfo
	_, err := c.do(ctx, http.MethodGet, "/api/v1/info", nil, nil, &info)
	if err != nil {
		return nil, err
	}
	return &info, nil
}

// Models lists available models.
func (c *Client) Models(ctx context.Context) ([]ModelEntry, error) {
	var resp ModelsResponse
	_, err := c.do(ctx, http.MethodGet, "/api/v1/models", nil, nil, &resp)
	if err != nil {
		return nil, err
	}
	return resp.Models, nil
}

// Quota returns current quota usage.
func (c *Client) Quota(ctx context.Context, fresh bool) (*QuotaResponse, error) {
	q := make(url.Values)
	if fresh {
		q.Set("fresh", "true")
	}
	var resp QuotaResponse
	_, err := c.do(ctx, http.MethodGet, "/api/v1/quota", q, nil, &resp)
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

// Projects lists registered projects in the worker workspace.
func (c *Client) Projects(ctx context.Context) ([]ProjectEntry, error) {
	var resp ProjectsResponse
	_, err := c.do(ctx, http.MethodGet, "/api/v1/projects", nil, nil, &resp)
	if err != nil {
		return nil, err
	}
	return resp.Projects, nil
}

// ProjectBranchesResponse is the worker response for GET /api/v1/projects/{name}/branches.
type ProjectBranchesResponse struct {
	Branches []string `json:"branches"`
	Default  string   `json:"default"`
}

// ProjectBranches lists the branches of a single project checkout in the worker workspace.
func (c *Client) ProjectBranches(ctx context.Context, project string) (*ProjectBranchesResponse, error) {
	var resp ProjectBranchesResponse
	_, err := c.do(ctx, http.MethodGet, "/api/v1/projects/"+url.PathEscape(project)+"/branches", nil, nil, &resp)
	if err != nil {
		return nil, err
	}
	return &resp, nil
}

// GC triggers garbage collection of terminal jobs.
func (c *Client) GC(ctx context.Context, req GCRequest) (*GCResult, error) {
	var res GCResult
	_, err := c.do(ctx, http.MethodPost, "/api/v1/gc", nil, req, &res)
	if err != nil {
		return nil, err
	}
	return &res, nil
}

// Init initializes configuration or server credentials.
func (c *Client) Init(ctx context.Context, req InitRequest) error {
	_, err := c.do(ctx, http.MethodPost, "/api/v1/init", nil, req, nil)
	return err
}

// Healthz checks the liveness endpoint (/healthz outside /api/v1, no auth).
func (c *Client) Healthz(ctx context.Context) error {
	_, _, err := c.doRaw(ctx, http.MethodGet, "/healthz", nil, nil, nil)
	return err
}

// Readyz checks the readiness endpoint (/readyz outside /api/v1, no auth).
func (c *Client) Readyz(ctx context.Context) error {
	_, _, err := c.doRaw(ctx, http.MethodGet, "/readyz", nil, nil, nil)
	return err
}
