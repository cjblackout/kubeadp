// Copyright Contributors to the kubeadp project

package kubeadp

import (
	"context"
	"errors"
	"net/http"
)

// QuotaWindowName is the name of a normalised provider quota window.
type QuotaWindowName string

const (
	// QuotaWindowFiveHour is the rolling five-hour provider window.
	QuotaWindowFiveHour QuotaWindowName = "five_hour"
	// QuotaWindowWeekly is the calendar-week provider window.
	QuotaWindowWeekly QuotaWindowName = "weekly"
	// QuotaWindowWeeklyOpus is the weekly Opus model quota window.
	QuotaWindowWeeklyOpus QuotaWindowName = "weekly_opus"
	// QuotaWindowWeeklySonnet is the weekly Sonnet model quota window.
	QuotaWindowWeeklySonnet QuotaWindowName = "weekly_sonnet"
	// QuotaWindowWeeklyOauthApps is the weekly OAuth apps quota window.
	QuotaWindowWeeklyOauthApps QuotaWindowName = "weekly_oauth_apps"
	// QuotaWindowExtraUsage is the extra usage / overage quota window.
	QuotaWindowExtraUsage QuotaWindowName = "extra_usage"
	// QuotaWindowRequestsPerMinute is a burst window derived from provider tokens.
	QuotaWindowRequestsPerMinute QuotaWindowName = "requests_per_minute"
	// QuotaWindowTokensPerMinute is a token-burst window derived from provider tokens.
	QuotaWindowTokensPerMinute QuotaWindowName = "tokens_per_minute"
	// QuotaWindowBudget is a ledger budget window (tokens or cost).
	QuotaWindowBudget QuotaWindowName = "budget"
)

// QuotaProviderStatus is the worker's view of the provider for a window.
type QuotaProviderStatus string

const (
	// QuotaProviderStatusAllowed means the provider reports within quota.
	QuotaProviderStatusAllowed QuotaProviderStatus = "allowed"
	// QuotaProviderStatusRejected means the provider reports quota exhausted.
	QuotaProviderStatusRejected QuotaProviderStatus = "rejected"
	// QuotaProviderStatusUnknown means the provider did not report a status.
	QuotaProviderStatusUnknown QuotaProviderStatus = "unknown"
)

// QuotaWindow is one normalised provider quota window in a snapshot.
type QuotaWindow struct {
	Name             string              `json:"name,omitempty"`
	Group            string              `json:"group,omitempty"`
	UsedPercent      float64             `json:"used_percent"`
	RemainingPercent float64             `json:"remaining_percent"`
	ResetsAt         string              `json:"resets_at,omitempty"`
	ProviderStatus   QuotaProviderStatus `json:"provider_status,omitempty"`
	// Stale is set by the worker when the window's reset time has already
	// passed: the usage values describe a finished period.
	Stale bool `json:"stale,omitempty"`
}

// QuotaSnapshot is one provider quota snapshot, per engine/account.
type QuotaSnapshot struct {
	Engine     string        `json:"engine,omitempty"`
	AccountKey string        `json:"account_key,omitempty"`
	Provider   string        `json:"provider,omitempty"`
	Source     string        `json:"source,omitempty"`
	Via        string        `json:"via,omitempty"`
	FetchedAt  string        `json:"fetched_at,omitempty"`
	Note       string        `json:"note,omitempty"`
	Windows    []QuotaWindow `json:"windows,omitempty"`
	// Stale is set by the worker when the snapshot is older than the stale
	// threshold or any of its windows has passed its reset time.
	Stale bool `json:"stale,omitempty"`
}

// QuotaDecision is the worker's evaluation of the provider snapshot.
type QuotaDecision struct {
	Mode          string   `json:"mode,omitempty"`
	Allowed       bool     `json:"allowed"`
	WouldDeny     bool     `json:"would_deny"`
	Reasons       []string `json:"reasons,omitempty"`
	CanUsePercent float64  `json:"can_use_percent"`
	Stale         bool     `json:"stale"`
	Refreshed     bool     `json:"refreshed"`
}

// RefreshQuotaRequest is the optional body of POST /api/v1/quota/refresh.
type RefreshQuotaRequest struct {
	Engine     string `json:"engine,omitempty"`
	AccountKey string `json:"account_key,omitempty"`
}

// QuotaRefreshResponse is the response of POST /api/v1/quota/refresh.
type QuotaRefreshResponse struct {
	Snapshots []QuotaSnapshot `json:"snapshots,omitempty"`
	Decision  *QuotaDecision  `json:"decision,omitempty"`
	FetchedAt string          `json:"fetched_at,omitempty"`
}

// QuotaDecisionsResponse is the response of GET /api/v1/quota/decisions.
type QuotaDecisionsResponse struct {
	Decisions []QuotaDecision `json:"decisions,omitempty"`
}

// IsProviderQuotaDenied reports whether the error represents a strict
// provider quota denial from a start/retry endpoint.
func IsProviderQuotaDenied(err error) bool {
	return errors.Is(err, ErrProviderQuotaDenied)
}

// RefreshQuota issues an explicit provider quota refresh probe against the
// worker. The worker rate-limits refresh probes: calling it twice within five
// seconds returns a 429 with a Retry-After header, which is reported as an
// APIError matching ErrRateLimited with RetryAfter set.
func (c *Client) RefreshQuota(ctx context.Context, opts RefreshQuotaRequest) (*QuotaRefreshResponse, error) {
	var out QuotaRefreshResponse
	resp, err := c.do(ctx, http.MethodPost, "/api/v1/quota/refresh", nil, opts, &out)
	if err != nil {
		return nil, attachRetryAfter(err, resp)
	}
	return &out, nil
}

// QuotaDecisions returns the last 100 quota decisions recorded by the worker.
func (c *Client) QuotaDecisions(ctx context.Context) (*QuotaDecisionsResponse, error) {
	var out QuotaDecisionsResponse
	if _, err := c.do(ctx, http.MethodGet, "/api/v1/quota/decisions", nil, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// attachRetryAfter copies the Retry-After response header onto an APIError so
// callers can surface it (e.g. a 429 from quota/refresh). No-op for non-API errors.
func attachRetryAfter(err error, resp *http.Response) error {
	if err == nil || resp == nil {
		return err
	}
	apiErr, ok := err.(*APIError)
	if !ok {
		return err
	}
	apiErr.RetryAfter = resp.Header.Get("Retry-After")
	return apiErr
}
