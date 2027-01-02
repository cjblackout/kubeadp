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

type EngineSetupInfo struct {
	State  string `json:"state,omitempty"`
	Reason string `json:"reason,omitempty"`
}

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
	Raw             json.RawMessage  `json:"-"`
}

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

type ModelEntry struct {
	ID          string `json:"id"`
	Label       string `json:"label,omitempty"`
	Name        string `json:"name,omitempty"`
	Provider    string `json:"provider,omitempty"`
	Description string `json:"description,omitempty"`
}

type ModelsResponse struct {
	Models []ModelEntry `json:"models"`
}

type QuotaEntry struct {
	Name      string  `json:"name"`
	Used      int64   `json:"used,omitempty"`
	Limit     int64   `json:"limit,omitempty"`
	Remaining int64   `json:"remaining,omitempty"`
	Percent   float64 `json:"percent,omitempty"`
}

type QuotaResponse struct {
	Buckets   []QuotaEntry    `json:"buckets,omitempty"`
	FetchedAt string          `json:"fetched_at,omitempty"`
	Pacing    any             `json:"pacing,omitempty"`
	Snapshots []QuotaSnapshot `json:"snapshots,omitempty"`
	Decision  *QuotaDecision  `json:"decision,omitempty"`
	Raw       json.RawMessage `json:"-"`
}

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

type ProjectsResponse struct {
	Projects []ProjectEntry `json:"projects"`
}

type ProjectBranchesResponse struct {
	Branches []string `json:"branches"`
	Default  string   `json:"default"`
}

type GCRequest struct {
	OlderThan string `json:"older_than,omitempty"`
	Project   string `json:"project,omitempty"`
	MaxJobs   *int   `json:"max_jobs,omitempty"`
	DryRun    bool   `json:"dry_run,omitempty"`
	PurgeLogs bool   `json:"purge_logs,omitempty"`
}

type GCResult struct {
	RemovedJobs       int  `json:"removed_jobs"`
	RemovedOrphanLogs int  `json:"removed_orphan_logs"`
	SkippedJobs       int  `json:"skipped_jobs"`
	DryRun            bool `json:"dry_run"`
}

type InitRequest struct {
	FromEnv          string `json:"from_env,omitempty"`
	To               string `json:"to,omitempty"`
	HindsightURL     string `json:"hindsight_url,omitempty"`
	HindsightAPIKey  string `json:"hindsight_api_key,omitempty"`
	HindsightProfile string `json:"hindsight_profile,omitempty"`
}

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

type QuotaProviderStatus string

const (
	QuotaProviderStatusAllowed  QuotaProviderStatus = "allowed"
	QuotaProviderStatusRejected QuotaProviderStatus = "rejected"
	QuotaProviderStatusUnknown  QuotaProviderStatus = "unknown"
)

type QuotaWindow struct {
	Name             string              `json:"name,omitempty"`
	Group            string              `json:"group,omitempty"`
	UsedPercent      float64             `json:"used_percent"`
	RemainingPercent float64             `json:"remaining_percent"`
	ResetsAt         string              `json:"resets_at,omitempty"`
	ProviderStatus   QuotaProviderStatus `json:"provider_status,omitempty"`
	Stale            bool                `json:"stale,omitempty"`
}

type QuotaSnapshot struct {
	Engine     string        `json:"engine,omitempty"`
	AccountKey string        `json:"account_key,omitempty"`
	Provider   string        `json:"provider,omitempty"`
	Source     string        `json:"source,omitempty"`
	Via        string        `json:"via,omitempty"`
	FetchedAt  string        `json:"fetched_at,omitempty"`
	Note       string        `json:"note,omitempty"`
	Windows    []QuotaWindow `json:"windows,omitempty"`
	Stale      bool          `json:"stale,omitempty"`
}

type QuotaDecision struct {
	Mode          string   `json:"mode,omitempty"`
	Allowed       bool     `json:"allowed"`
	WouldDeny     bool     `json:"would_deny"`
	Reasons       []string `json:"reasons,omitempty"`
	CanUsePercent float64  `json:"can_use_percent"`
	Stale         bool     `json:"stale"`
	Refreshed     bool     `json:"refreshed"`
}

type RefreshQuotaRequest struct {
	Engine     string `json:"engine,omitempty"`
	AccountKey string `json:"account_key,omitempty"`
}

type QuotaRefreshResponse struct {
	Snapshots []QuotaSnapshot `json:"snapshots,omitempty"`
	Decision  *QuotaDecision  `json:"decision,omitempty"`
	FetchedAt string          `json:"fetched_at,omitempty"`
}

type QuotaDecisionsResponse struct {
	Decisions []QuotaDecision `json:"decisions,omitempty"`
}

func (c *Client) Info(ctx context.Context) (*ServerInfo, error) {
	return doJSON[ServerInfo](c, ctx, http.MethodGet, "/api/v1/info", nil, nil)
}

func (c *Client) Models(ctx context.Context) ([]ModelEntry, error) {
	resp, err := doJSON[ModelsResponse](c, ctx, http.MethodGet, "/api/v1/models", nil, nil)
	if err != nil {
		return nil, err
	}
	return resp.Models, nil
}

func (c *Client) Quota(ctx context.Context, fresh bool) (*QuotaResponse, error) {
	q := url.Values{}
	if fresh {
		q.Set("fresh", "true")
	}
	return doJSON[QuotaResponse](c, ctx, http.MethodGet, "/api/v1/quota", q, nil)
}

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

func (c *Client) QuotaDecisions(ctx context.Context) (*QuotaDecisionsResponse, error) {
	return doJSON[QuotaDecisionsResponse](c, ctx, http.MethodGet, "/api/v1/quota/decisions", nil, nil)
}

func (c *Client) Projects(ctx context.Context) ([]ProjectEntry, error) {
	resp, err := doJSON[ProjectsResponse](c, ctx, http.MethodGet, "/api/v1/projects", nil, nil)
	if err != nil {
		return nil, err
	}
	return resp.Projects, nil
}

func (c *Client) ProjectBranches(ctx context.Context, project string) (*ProjectBranchesResponse, error) {
	return doJSON[ProjectBranchesResponse](c, ctx, http.MethodGet, "/api/v1/projects/"+url.PathEscape(project)+"/branches", nil, nil)
}

func (c *Client) GC(ctx context.Context, req GCRequest) (*GCResult, error) {
	return doJSON[GCResult](c, ctx, http.MethodPost, "/api/v1/gc", nil, req)
}

func (c *Client) Init(ctx context.Context, req InitRequest) error {
	return c.doVoid(ctx, http.MethodPost, "/api/v1/init", nil, req)
}

func (c *Client) Healthz(ctx context.Context) error {
	_, _, err := c.doRaw(ctx, http.MethodGet, "/healthz", nil, nil, nil)
	return err
}

func (c *Client) Readyz(ctx context.Context) error {
	_, _, err := c.doRaw(ctx, http.MethodGet, "/readyz", nil, nil, nil)
	return err
}

func IsAllowedBankChar(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') ||
		r == '.' || r == '_' || r == '-'
}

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
