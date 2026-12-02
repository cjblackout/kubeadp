// Copyright Contributors to the kubeadp project

package kubeadp_test

import (
	"context"
	"errors"
	"testing"

	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

func TestClientQuotaV2(t *testing.T) {
	fw := fake.New("token-abc")
	defer fw.Close()

	fw.SetQuotaV2([]kubeadp.QuotaSnapshot{
		{
			Engine:     "opencode",
			AccountKey: "default",
			Provider:   "anthropic",
			Source:     "native",
			Via:        "probe",
			FetchedAt:  "2026-01-01T00:00:00Z",
			Windows: []kubeadp.QuotaWindow{
				{
					Name:             string(kubeadp.QuotaWindowFiveHour),
					UsedPercent:      80,
					RemainingPercent: 20,
					ProviderStatus:   kubeadp.QuotaProviderStatusAllowed,
				},
			},
		},
	}, &kubeadp.QuotaDecision{
		Mode:          "warn",
		Allowed:       false,
		WouldDeny:     true,
		CanUsePercent: 10,
		Stale:         false,
	})

	c, err := kubeadp.New(fw.URL(), "token-abc")
	if err != nil {
		t.Fatalf("kubeadp.New: %v", err)
	}

	ctx := context.Background()
	resp, err := c.Quota(ctx, false)
	if err != nil {
		t.Fatalf("Quota: %v", err)
	}
	if got := len(resp.Snapshots); got != 1 {
		t.Fatalf("expected 1 snapshot, got %d", got)
	}
	if resp.Decision == nil || !resp.Decision.WouldDeny {
		t.Fatalf("expected would_deny decision, got %+v", resp.Decision)
	}
}

func TestClientRefreshQuota(t *testing.T) {
	fw := fake.New("token-abc")
	defer fw.Close()

	fw.SetQuotaV2([]kubeadp.QuotaSnapshot{{Engine: "opencode"}}, nil)

	c, err := kubeadp.New(fw.URL(), "token-abc")
	if err != nil {
		t.Fatalf("kubeadp.New: %v", err)
	}

	ctx := context.Background()
	out, err := c.RefreshQuota(ctx, kubeadp.RefreshQuotaRequest{AccountKey: "default"})
	if err != nil {
		t.Fatalf("RefreshQuota: %v", err)
	}
	if len(out.Snapshots) != 1 {
		t.Fatalf("expected 1 snapshot, got %d", len(out.Snapshots))
	}

	// Second refresh within 5s must be rate limited with Retry-After surfaced.
	_, err = c.RefreshQuota(ctx, kubeadp.RefreshQuotaRequest{AccountKey: "default"})
	if !kubeadp.IsRateLimited(err) {
		t.Fatalf("expected rate-limited error, got %v", err)
	}
	var apiErr *kubeadp.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("expected *APIError, got %T", err)
	}
	if apiErr.RetryAfter == "" {
		t.Fatalf("expected Retry-After header to be surfaced, got %+v", apiErr)
	}
}

func TestClientQuotaDecisions(t *testing.T) {
	fw := fake.New("token-abc")
	defer fw.Close()

	fw.SetQuotaDecisions([]kubeadp.QuotaDecision{
		{Mode: "warn", Allowed: false, WouldDeny: true},
	})

	c, err := kubeadp.New(fw.URL(), "token-abc")
	if err != nil {
		t.Fatalf("kubeadp.New: %v", err)
	}

	out, err := c.QuotaDecisions(context.Background())
	if err != nil {
		t.Fatalf("QuotaDecisions: %v", err)
	}
	if len(out.Decisions) != 1 {
		t.Fatalf("expected 1 decision, got %d", len(out.Decisions))
	}
}

func TestIsProviderQuotaDenied(t *testing.T) {
	e := &kubeadp.APIError{Status: 429, Code: "provider_quota_denied", Message: "provider quota exhausted"}
	if !kubeadp.IsProviderQuotaDenied(e) {
		t.Fatalf("expected provider_quota_denied to match")
	}
	if kubeadp.IsProviderQuotaDenied(&kubeadp.APIError{Status: 429, Code: "rate_limited"}) {
		t.Fatalf("rate_limited must not match provider_quota_denied")
	}
	if !kubeadp.IsRateLimited(&kubeadp.APIError{Status: 429, Code: "rate_limited"}) {
		t.Fatalf("expected rate_limited to match ErrRateLimited")
	}
}
