// Copyright Contributors to the kubeadp project

package kubeadp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"
)

// EngineSetupInfo describes the engine first-start setup state reported by /api/v1/info.
type EngineSetupInfo struct {
	State  string `json:"state,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// ServerInfo is returned by GET /api/v1/info.
type ServerInfo struct {
	BootID          string           `json:"boot_id,omitempty"`
	Server          map[string]any   `json:"server,omitempty"`
	Config          map[string]any   `json:"config,omitempty"`
	Capacity        map[string]any   `json:"capacity,omitempty"`
	Disk            map[string]any   `json:"disk,omitempty"`
	Storage         map[string]any   `json:"storage,omitempty"`
	Auth            map[string]any   `json:"auth,omitempty"`
	Toolchains      map[string]any   `json:"toolchains,omitempty"`
	Sandbox         map[string]any   `json:"sandbox,omitempty"`
	Instructions    map[string]any   `json:"instructions,omitempty"`
	Features        []string         `json:"features,omitempty"`
	EngineSetup     *EngineSetupInfo `json:"engine_setup,omitempty"`
	HindsightMemory map[string]any   `json:"hindsight_memory,omitempty"`
	// Raw preserves the unmodified JSON payload for callers that forward it verbatim.
	Raw json.RawMessage `json:"-"`
}

// UnmarshalJSON decodes ServerInfo while preserving Raw and falling back to
// per-field tolerant decoding when an individual field has an unexpected type.
func (s *ServerInfo) UnmarshalJSON(b []byte) error {
	s.Raw = append(s.Raw[:0], b...)
	type alias ServerInfo
	var aux alias
	if err := json.Unmarshal(b, &aux); err == nil {
		*s = ServerInfo(aux)
		s.Raw = append([]byte(nil), b...)
		return nil
	} else {
		var top map[string]json.RawMessage
		if json.Unmarshal(b, &top) != nil {
			return err
		}
		decodeTolerantFields(top, map[string]any{
			"boot_id":          &s.BootID,
			"server":           &s.Server,
			"config":           &s.Config,
			"capacity":         &s.Capacity,
			"disk":             &s.Disk,
			"storage":          &s.Storage,
			"auth":             &s.Auth,
			"toolchains":       &s.Toolchains,
			"sandbox":          &s.Sandbox,
			"instructions":     &s.Instructions,
			"features":         &s.Features,
			"engine_setup":     &s.EngineSetup,
			"hindsight_memory": &s.HindsightMemory,
		})
		return nil
	}
}

// ModelEntry describes one model advertised by GET /api/v1/models.
type ModelEntry struct {
	ID          string `json:"id"`
	Label       string `json:"label,omitempty"`
	Name        string `json:"name,omitempty"`
	Provider    string `json:"provider,omitempty"`
	Description string `json:"description,omitempty"`
}

// ModelsResponse is returned by GET /api/v1/models.
type ModelsResponse struct {
	Models []ModelEntry `json:"models"`
}

// QuotaEntry is a legacy quota bucket reported by GET /api/v1/quota.
type QuotaEntry struct {
	Name      string  `json:"name"`
	Used      int64   `json:"used,omitempty"`
	Limit     int64   `json:"limit,omitempty"`
	Remaining int64   `json:"remaining,omitempty"`
	Percent   float64 `json:"percent,omitempty"`
}

// QuotaResponse is returned by GET /api/v1/quota.
type QuotaResponse struct {
	Buckets   []QuotaEntry    `json:"buckets,omitempty"`
	FetchedAt string          `json:"fetched_at,omitempty"`
	Pacing    any             `json:"pacing,omitempty"`
	Snapshots []QuotaSnapshot `json:"snapshots,omitempty"`
	Decision  *QuotaDecision  `json:"decision,omitempty"`
	// Raw preserves the unmodified JSON payload for callers that forward it verbatim.
	Raw json.RawMessage `json:"-"`
}

// UnmarshalJSON decodes QuotaResponse while preserving Raw.
func (q *QuotaResponse) UnmarshalJSON(b []byte) error {
	q.Raw = append(q.Raw[:0], b...)
	type alias QuotaResponse
	var aux alias
	if err := json.Unmarshal(b, &aux); err != nil {
		return err
	}
	*q = QuotaResponse(aux)
	q.Raw = append([]byte(nil), b...)
	return nil
}

// ProjectEntry describes one project checkout registered on the worker.
type ProjectEntry struct {
	Name         string `json:"name"`
	Path         string `json:"path,omitempty"`
	Source       string `json:"source,omitempty"`
	Branch       string `json:"branch,omitempty"`
	Head         string `json:"head,omitempty"`
	Shallow      bool   `json:"shallow"`
	CheckoutTime string `json:"checkout_time,omitempty"`
	JobsCount    int    `json:"jobs_count,omitempty"`
}

// ProjectsResponse is returned by GET /api/v1/projects.
type ProjectsResponse struct {
	Projects []ProjectEntry `json:"projects"`
}

// ProjectBranchesResponse is returned by GET /api/v1/projects/{name}/branches.
type ProjectBranchesResponse struct {
	Branches []string `json:"branches"`
	Default  string   `json:"default"`
}

// GCRequest is the request body for POST /api/v1/gc.
type GCRequest struct {
	OlderThan string `json:"older_than,omitempty"`
	Project   string `json:"project,omitempty"`
	MaxJobs   *int   `json:"max_jobs,omitempty"`
	DryRun    bool   `json:"dry_run,omitempty"`
	PurgeLogs bool   `json:"purge_logs,omitempty"`
}

// GCResult is returned by POST /api/v1/gc.
type GCResult struct {
	RemovedJobs       int  `json:"removed_jobs"`
	RemovedOrphanLogs int  `json:"removed_orphan_logs"`
	SkippedJobs       int  `json:"skipped_jobs"`
	DryRun            bool `json:"dry_run"`
}

// InitRequest is the request body for POST /api/v1/init.
type InitRequest struct {
	FromEnv          string `json:"from_env,omitempty"`
	To               string `json:"to,omitempty"`
	HindsightURL     string `json:"hindsight_url,omitempty"`
	HindsightAPIKey  string `json:"hindsight_api_key,omitempty"`
	HindsightProfile string `json:"hindsight_profile,omitempty"`
}

// QuotaWindowName identifies a provider quota window kind.
type QuotaWindowName string

const (
	QuotaWindowFiveHour          QuotaWindowName = "five_hour"
	QuotaWindowWeekly            QuotaWindowName = "weekly"
	QuotaWindowWeeklyOpus        QuotaWindowName = "weekly_opus"
	QuotaWindowWeeklySonnet      QuotaWindowName = "weekly_sonnet"
	QuotaWindowWeeklyOauthApps   QuotaWindowName = "weekly_oauth_apps"
	QuotaWindowExtraUsage        QuotaWindowName = "extra_usage"
	QuotaWindowRequestsPerMinute QuotaWindowName = "requests_per_minute"
	QuotaWindowTokensPerMinute   QuotaWindowName = "tokens_per_minute"
	QuotaWindowBudget            QuotaWindowName = "budget"
)

// QuotaProviderStatus reports whether a provider window currently allows requests.
type QuotaProviderStatus string

const (
	QuotaProviderStatusAllowed  QuotaProviderStatus = "allowed"
	QuotaProviderStatusRejected QuotaProviderStatus = "rejected"
	QuotaProviderStatusUnknown  QuotaProviderStatus = "unknown"
)

// QuotaWindow describes one rate-limit or budget window in a QuotaSnapshot.
type QuotaWindow struct {
	// Name is the window identifier (for example five_hour, weekly, budget).
	Name string `json:"name,omitempty"`
	// Group scopes the window to a model family when reported by the provider.
	Group string `json:"group,omitempty"`
	// UsedPercent is the percentage of the window consumed (0-100).
	UsedPercent float64 `json:"used_percent"`
	// RemainingPercent is the percentage of the window remaining (0-100).
	RemainingPercent float64 `json:"remaining_percent"`
	// ResetsAt is the RFC3339 timestamp when the window resets.
	ResetsAt string `json:"resets_at,omitempty"`
	// ProviderStatus indicates whether the provider currently allows or rejects requests.
	ProviderStatus QuotaProviderStatus `json:"provider_status,omitempty"`
	// Stale marks this window as older than the configured staleness threshold.
	Stale bool `json:"stale,omitempty"`
}

// QuotaSnapshot captures the latest quota measurements for one engine account.
type QuotaSnapshot struct {
	// Engine is the engine name the snapshot applies to.
	Engine string `json:"engine,omitempty"`
	// AccountKey identifies the provider account.
	AccountKey string `json:"account_key,omitempty"`
	// Provider is the upstream provider name when distinct from Engine.
	Provider string `json:"provider,omitempty"`
	// Source is how the quota was obtained (native, ledger, or none).
	Source string `json:"source,omitempty"`
	// Via is the collection mechanism (probe, passive, or ledger).
	Via string `json:"via,omitempty"`
	// FetchedAt is the RFC3339 timestamp of the last measurement.
	FetchedAt string `json:"fetched_at,omitempty"`
	// Note carries a diagnostic note when quota data is partial or unavailable.
	Note string `json:"note,omitempty"`
	// Windows lists the individual rate-limit and budget windows.
	Windows []QuotaWindow `json:"windows,omitempty"`
	// Stale marks the snapshot as older than the configured staleness threshold.
	Stale bool `json:"stale,omitempty"`
}

// QuotaDecision is the worker's scheduling decision derived from quota snapshots.
type QuotaDecision struct {
	// Mode is the active enforcement mode (off, audit, warn, or strict).
	Mode string `json:"mode,omitempty"`
	// Allowed reports whether a new job is permitted to start immediately.
	Allowed bool `json:"allowed"`
	// WouldDeny reports whether strict mode would deny the job.
	WouldDeny bool `json:"would_deny"`
	// Reasons lists human-readable explanations for any warning or denial.
	Reasons []string `json:"reasons,omitempty"`
	// CanUsePercent is the effective usable headroom across all windows.
	CanUsePercent float64 `json:"can_use_percent"`
	// Stale reports whether the decision relied on stale quota data.
	Stale bool `json:"stale"`
	// Refreshed reports whether a fresh probe was performed for this decision.
	Refreshed bool `json:"refreshed"`
}

// RefreshQuotaRequest is the optional body of POST /api/v1/quota/refresh.
type RefreshQuotaRequest struct {
	Engine     string `json:"engine,omitempty"`
	AccountKey string `json:"account_key,omitempty"`
}

// QuotaRefreshResponse is returned by POST /api/v1/quota/refresh.
type QuotaRefreshResponse struct {
	Snapshots []QuotaSnapshot `json:"snapshots,omitempty"`
	Decision  *QuotaDecision  `json:"decision,omitempty"`
	FetchedAt string          `json:"fetched_at,omitempty"`
}

// QuotaDecisionsResponse is returned by GET /api/v1/quota/decisions.
type QuotaDecisionsResponse struct {
	Decisions []QuotaDecision `json:"decisions,omitempty"`
}

// Info fetches worker runtime and configuration details from GET /api/v1/info.
func (c *Client) Info(ctx context.Context) (*ServerInfo, error) {
	return doJSON[ServerInfo](c, ctx, http.MethodGet, "/api/v1/info", nil, nil)
}

// Models returns the list of models supported by the worker.
func (c *Client) Models(ctx context.Context) ([]ModelEntry, error) {
	resp, err := doJSON[ModelsResponse](c, ctx, http.MethodGet, "/api/v1/models", nil, nil)
	if err != nil {
		return nil, err
	}
	return resp.Models, nil
}

// Quota returns the worker's current quota buckets, snapshots, and decision.
func (c *Client) Quota(ctx context.Context, fresh bool) (*QuotaResponse, error) {
	q := url.Values{}
	if fresh {
		q.Set("fresh", "true")
	}
	return doJSON[QuotaResponse](c, ctx, http.MethodGet, "/api/v1/quota", q, nil)
}

// RefreshQuota issues an explicit provider quota refresh probe.
// A 429 response populates APIError.RetryAfter from the Retry-After header.
func (c *Client) RefreshQuota(ctx context.Context, opts RefreshQuotaRequest) (*QuotaRefreshResponse, error) {
	var out QuotaRefreshResponse
	resp, err := c.do(ctx, http.MethodPost, "/api/v1/quota/refresh", nil, opts, &out)
	if err != nil {
		if resp != nil {
			if ae, ok := err.(*APIError); ok {
				ae.RetryAfter = resp.Header.Get("Retry-After")
			}
		}
		return nil, err
	}
	return &out, nil
}

// QuotaDecisions returns the recent quota decision history.
func (c *Client) QuotaDecisions(ctx context.Context) (*QuotaDecisionsResponse, error) {
	return doJSON[QuotaDecisionsResponse](c, ctx, http.MethodGet, "/api/v1/quota/decisions", nil, nil)
}

// Projects returns all projects registered on the worker.
func (c *Client) Projects(ctx context.Context) ([]ProjectEntry, error) {
	resp, err := doJSON[ProjectsResponse](c, ctx, http.MethodGet, "/api/v1/projects", nil, nil)
	if err != nil {
		return nil, err
	}
	return resp.Projects, nil
}

// ProjectBranches returns the branches and default branch of a project.
func (c *Client) ProjectBranches(ctx context.Context, project string) (*ProjectBranchesResponse, error) {
	return doJSON[ProjectBranchesResponse](c, ctx, http.MethodGet, "/api/v1/projects/"+url.PathEscape(project)+"/branches", nil, nil)
}

// GC triggers garbage collection of old jobs and orphan logs on the worker.
func (c *Client) GC(ctx context.Context, req GCRequest) (*GCResult, error) {
	return doJSON[GCResult](c, ctx, http.MethodPost, "/api/v1/gc", nil, req)
}

// Init runs worker initialization with the given configuration.
func (c *Client) Init(ctx context.Context, req InitRequest) error {
	return c.doVoid(ctx, http.MethodPost, "/api/v1/init", nil, req)
}

// Healthz checks the liveness endpoint (/healthz outside /api/v1).
func (c *Client) Healthz(ctx context.Context) error {
	_, _, err := c.doRaw(ctx, http.MethodGet, "/healthz", nil, nil, nil)
	return err
}

// Readyz checks the readiness endpoint (/readyz outside /api/v1).
func (c *Client) Readyz(ctx context.Context) error {
	_, _, err := c.doRaw(ctx, http.MethodGet, "/readyz", nil, nil, nil)
	return err
}

// IsAllowedBankChar reports whether r is valid inside a hindsight bank name.
func IsAllowedBankChar(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
		r == '.' || r == '_' || r == '-'
}

// IsValidBankName reports whether name satisfies hindsight bank naming constraints.
func IsValidBankName(name string) bool {
	if name == "" || utf8.RuneCountInString(name) > 64 {
		return false
	}
	if name[0] == '-' || name[0] == '.' || strings.Contains(name, "/") || strings.Contains(name, "..") {
		return false
	}
	for _, r := range name {
		if !IsAllowedBankChar(r) {
			return false
		}
	}
	return true
}

// NormalizeBankName sanitizes an arbitrary string into a valid hindsight bank name.
func NormalizeBankName(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	var prev rune
	started := false
	for _, r := range name {
		if !IsAllowedBankChar(r) {
			r = '-'
		}
		if !started && (r == '-' || r == '.') {
			continue
		}
		if started && (r == '-' || r == '.') && prev == r {
			continue
		}
		b.WriteRune(r)
		prev = r
		started = true
	}
	res := b.String()
	if utf8.RuneCountInString(res) > 64 {
		res = string([]rune(res)[:64])
	}
	if res == "" {
		return "bank"
	}
	return res
}

// ValidateBankName returns nil for an empty or valid hindsight bank name, or a descriptive error.
func ValidateBankName(name string) error {
	if name == "" || IsValidBankName(name) {
		return nil
	}
	return fmt.Errorf(
		"invalid hindsight bank name %q: must be at most 64 chars, use only [A-Za-z0-9._-], "+
			"and not start with '-' or '.' or contain '/' or '..'",
		name,
	)
}
