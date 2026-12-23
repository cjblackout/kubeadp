// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"context"
	"net/http"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

func quotaWindow(name kubeadp.QuotaWindowName, group string, used, remaining float64, resetsAt string, status kubeadp.QuotaProviderStatus) kubeadp.QuotaWindow {
	return kubeadp.QuotaWindow{
		Name:             string(name),
		Group:            group,
		UsedPercent:      used,
		RemainingPercent: remaining,
		ResetsAt:         resetsAt,
		ProviderStatus:   status,
	}
}

func quotaFiveHour(name kubeadp.QuotaWindowName) *kubeadpv1alpha1.QuotaWindow {
	return &kubeadpv1alpha1.QuotaWindow{
		MinRemainingPercent: int32Ptr(10),
		ReservePercent:      0,
	}
}

func TestEvaluateQuota_Table(t *testing.T) {
	now := time.Date(2026, 2, 10, 12, 0, 0, 0, time.UTC)
	weeklyResets := now.Add(7 * 24 * time.Hour) // window began 7d ago (resets_at - 7d = now)

	provider := func(five, weekly *kubeadpv1alpha1.QuotaWindow) *kubeadpv1alpha1.QuotaProvider {
		return &kubeadpv1alpha1.QuotaProvider{
			Windows: &kubeadpv1alpha1.QuotaWindows{FiveHour: five, Weekly: weekly},
		}
	}
	snapshot := func(windows ...kubeadp.QuotaWindow) *kubeadp.QuotaSnapshot {
		return &kubeadp.QuotaSnapshot{Windows: windows}
	}

	tests := []struct {
		name       string
		provider   *kubeadpv1alpha1.QuotaProvider
		snapshot   *kubeadp.QuotaSnapshot
		wantCanUse int32
		wantVios   []string
	}{
		{
			name:       "no windows no violation",
			provider:   provider(quotaFiveHour(kubeadp.QuotaWindowFiveHour), nil),
			snapshot:   snapshot(),
			wantCanUse: 0,
		},
		{
			name:       "five_hour room, can use remaining",
			provider:   provider(quotaFiveHour(kubeadp.QuotaWindowFiveHour), nil),
			snapshot:   snapshot(quotaWindow(kubeadp.QuotaWindowFiveHour, "g", 40, 60, "", kubeadp.QuotaProviderStatusAllowed)),
			wantCanUse: 60,
		},
		{
			name:       "five_hour below minimum violates",
			provider:   provider(quotaFiveHour(kubeadp.QuotaWindowFiveHour), nil),
			snapshot:   snapshot(quotaWindow(kubeadp.QuotaWindowFiveHour, "g", 95, 5, "", kubeadp.QuotaProviderStatusAllowed)),
			wantCanUse: 5,
			wantVios:   []string{"five_hour remaining 5% below minimum 10%"},
		},
		{
			name:       "five_hour rejected violates regardless of remaining",
			provider:   provider(quotaFiveHour(kubeadp.QuotaWindowFiveHour), nil),
			snapshot:   snapshot(quotaWindow(kubeadp.QuotaWindowFiveHour, "g", 10, 90, "", kubeadp.QuotaProviderStatusRejected)),
			wantCanUse: 90,
			wantVios:   []string{"five_hour provider reports quota rejected"},
		},
		{
			name: "weekly pacing room equals headroom",
			provider: provider(nil, &kubeadpv1alpha1.QuotaWindow{
				MinRemainingPercent: int32Ptr(5),
				Pacing:              true,
			}),
			// resets_at now, window began 7d ago -> n=8 days? Actually whole days since (resets-7d)=0d -> n=1, allowed=14%.
			// used=0 -> headroom 14.
			snapshot:   snapshot(quotaWindow(kubeadp.QuotaWindowWeekly, "g", 0, 100, weeklyResets.Format(time.RFC3339), kubeadp.QuotaProviderStatusAllowed)),
			wantCanUse: 14,
		},
		{
			name: "weekly pacing exhausted (used over allowed)",
			provider: provider(nil, &kubeadpv1alpha1.QuotaWindow{
				MinRemainingPercent: int32Ptr(5),
				Pacing:              true,
			}),
			snapshot:   snapshot(quotaWindow(kubeadp.QuotaWindowWeekly, "g", 50, 50, weeklyResets.Format(time.RFC3339), kubeadp.QuotaProviderStatusAllowed)),
			wantCanUse: 0,
			wantVios:   []string{"weekly pacing headroom exhausted"},
		},
		{
			name: "weekly without pacing uses remaining and can use",
			provider: provider(nil, &kubeadpv1alpha1.QuotaWindow{
				MinRemainingPercent: int32Ptr(5),
				Pacing:              false,
			}),
			snapshot:   snapshot(quotaWindow(kubeadp.QuotaWindowWeekly, "g", 30, 70, weeklyResets.Format(time.RFC3339), kubeadp.QuotaProviderStatusAllowed)),
			wantCanUse: 70,
		},
		{
			name: "reserve percent reduces can use",
			provider: provider(&kubeadpv1alpha1.QuotaWindow{
				MinRemainingPercent: int32Ptr(10),
				ReservePercent:      20,
			}, nil),
			snapshot:   snapshot(quotaWindow(kubeadp.QuotaWindowFiveHour, "g", 40, 60, "", kubeadp.QuotaProviderStatusAllowed)),
			wantCanUse: 40,
		},
		{
			name: "combined five_hour and weekly take the min",
			provider: provider(&kubeadpv1alpha1.QuotaWindow{
				MinRemainingPercent: int32Ptr(10),
			}, &kubeadpv1alpha1.QuotaWindow{
				MinRemainingPercent: int32Ptr(5),
				Pacing:              true,
			}),
			snapshot: snapshot(
				quotaWindow(kubeadp.QuotaWindowFiveHour, "g", 40, 60, "", kubeadp.QuotaProviderStatusAllowed),
				quotaWindow(kubeadp.QuotaWindowWeekly, "g", 0, 100, weeklyResets.Format(time.RFC3339), kubeadp.QuotaProviderStatusAllowed),
			),
			// five_hour usable 60, weekly headroom 14 -> min = 14
			wantCanUse: 14,
		},
		{
			name:     "ignore non-fivehour weekly windows",
			provider: provider(quotaFiveHour(kubeadp.QuotaWindowFiveHour), nil),
			snapshot: snapshot(
				quotaWindow(kubeadp.QuotaWindowFiveHour, "g", 40, 60, "", kubeadp.QuotaProviderStatusAllowed),
				quotaWindow(kubeadp.QuotaWindowTokensPerMinute, "g", 99, 1, "", kubeadp.QuotaProviderStatusRejected),
			),
			wantCanUse: 60,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			evals, canUse, vios := EvaluateQuota(tt.provider, tt.snapshot, now)
			if canUse != tt.wantCanUse {
				t.Fatalf("canUse = %d, want %d (evals=%+v)", canUse, tt.wantCanUse, evals)
			}
			if len(vios) != len(tt.wantVios) {
				t.Fatalf("violations = %v, want %v", vios, tt.wantVios)
			}
			for i := range tt.wantVios {
				if vios[i] != tt.wantVios[i] {
					t.Fatalf("violation %d = %q, want %q", i, vios[i], tt.wantVios[i])
				}
			}
		})
	}
}

// gateTestCase builds an agent + fake worker snapshot and exercises quotaGate.Check
// across enforcement modes x staleness x provider status.
func TestQuotaGateCheck_ModesStaleSource(t *testing.T) {
	now := time.Now()
	freshFetched := now.Add(-time.Minute).Format(time.RFC3339)
	staleFetched := now.Add(-7 * 24 * time.Hour).Format(time.RFC3339)

	enforcements := []kubeadpv1alpha1.QuotaEnforcement{
		kubeadpv1alpha1.QuotaEnforcementOff,
		kubeadpv1alpha1.QuotaEnforcementAudit,
		kubeadpv1alpha1.QuotaEnforcementWarn,
		kubeadpv1alpha1.QuotaEnforcementStrict,
	}
	stales := []bool{false, true}
	sources := []kubeadp.QuotaProviderStatus{
		kubeadp.QuotaProviderStatusAllowed,
		kubeadp.QuotaProviderStatusRejected,
	}

	for _, mode := range enforcements {
		for _, stale := range stales {
			for _, source := range sources {
				name := string(mode) + "/stale=" + boolToStr(stale) + "/src=" + string(source)
				t.Run(name, func(t *testing.T) {
					fetched := freshFetched
					if stale {
						fetched = staleFetched
					}
					used := 40.0
					remaining := 60.0
					fw := fake.New("token-abc")
					defer fw.Close()
					fw.SetQuotaV2([]kubeadp.QuotaSnapshot{
						{
							Engine:    "opencode",
							FetchedAt: fetched,
							Windows: []kubeadp.QuotaWindow{
								quotaWindow(kubeadp.QuotaWindowFiveHour, "g", used, remaining, "", source),
							},
						},
					}, &kubeadp.QuotaDecision{
						Mode:          string(mode),
						Allowed:       true,
						WouldDeny:     false,
						CanUsePercent: 60,
					})

					worker, err := kubeadp.New(fw.URL(), "token-abc")
					if err != nil {
						t.Fatalf("kubeadp.New: %v", err)
					}
					agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"}}
					provider := &kubeadpv1alpha1.QuotaProvider{
						Enforcement: mode,
						Windows: &kubeadpv1alpha1.QuotaWindows{
							FiveHour: &kubeadpv1alpha1.QuotaWindow{MinRemainingPercent: int32Ptr(10)},
						},
						StaleAfter: metav1.Duration{Duration: 6 * time.Hour},
						OnStale:    kubeadpv1alpha1.QuotaOnStaleAllow,
					}

					gate := NewQuotaGate()
					dec, err := gate.Check(context.Background(), worker, agent, provider, QuotaKindRetry, nil)
					if err != nil {
						t.Fatalf("Check: %v", err)
					}

					wantDenied := mode == kubeadpv1alpha1.QuotaEnforcementStrict && source == kubeadp.QuotaProviderStatusRejected
					if dec.Allowed == wantDenied {
						t.Fatalf("Allowed = %v, want %v (dec=%+v)", dec.Allowed, !wantDenied, dec)
					}
				})
			}
		}
	}
}

func TestQuotaGateCheck_NoDataAllows(t *testing.T) {
	fw := fake.New("token-abc")
	defer fw.Close()
	worker, err := kubeadp.New(fw.URL(), "token-abc")
	if err != nil {
		t.Fatalf("kubeadp.New: %v", err)
	}
	agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"}}
	gate := NewQuotaGate()
	dec, err := gate.Check(context.Background(), worker, agent, &kubeadpv1alpha1.QuotaProvider{Enforcement: kubeadpv1alpha1.QuotaEnforcementStrict}, QuotaKindJob, nil)
	if err != nil {
		t.Fatalf("Check: %v", err)
	}
	if !dec.Allowed {
		t.Fatalf("expected Allowed with no snapshot, got %+v", dec)
	}
	if !dec.Stale {
		t.Fatalf("expected stale with no snapshot, got %+v", dec)
	}
}

func TestQuotaGateCheck_ExpiredWindowNeverUsedForPacingOrAdmission(t *testing.T) {
	now := time.Now()
	// A snapshot fetched a minute ago whose weekly window reset two days ago:
	// its 27% remaining and "day 7 of 7" pace describe a finished period.
	fetched := now.Add(-time.Minute).Format(time.RFC3339)
	expiredReset := now.Add(-48 * time.Hour).Format(time.RFC3339)
	liveReset := now.Add(3 * time.Hour).Format(time.RFC3339)

	for _, tc := range []struct {
		name    string
		onStale kubeadpv1alpha1.QuotaOnStale
		wantOK  bool
	}{
		{name: "onStale=Allow allows the unmeasured start", onStale: kubeadpv1alpha1.QuotaOnStaleAllow, wantOK: true},
		{name: "onStale=Deny denies", onStale: kubeadpv1alpha1.QuotaOnStaleDeny, wantOK: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fw := fake.New("token-abc")
			defer fw.Close()
			fw.SetQuotaV2([]kubeadp.QuotaSnapshot{
				{
					Engine:    "opencode",
					FetchedAt: fetched,
					Windows: []kubeadp.QuotaWindow{
						quotaWindow(kubeadp.QuotaWindowWeekly, "g", 73, 27, expiredReset, kubeadp.QuotaProviderStatusAllowed),
						quotaWindow(kubeadp.QuotaWindowFiveHour, "g", 40, 60, liveReset, kubeadp.QuotaProviderStatusAllowed),
					},
				},
			}, &kubeadp.QuotaDecision{
				Mode: string(kubeadpv1alpha1.QuotaEnforcementStrict), Allowed: true, WouldDeny: false, CanUsePercent: 27, Stale: true,
			})

			worker, err := kubeadp.New(fw.URL(), "token-abc")
			if err != nil {
				t.Fatalf("kubeadp.New: %v", err)
			}
			agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"}}
			provider := &kubeadpv1alpha1.QuotaProvider{
				Enforcement: kubeadpv1alpha1.QuotaEnforcementStrict,
				Windows: &kubeadpv1alpha1.QuotaWindows{
					FiveHour: quotaFiveHour(kubeadp.QuotaWindowFiveHour),
					Weekly:   &kubeadpv1alpha1.QuotaWindow{MinRemainingPercent: int32Ptr(5), Pacing: true},
				},
				StaleAfter: metav1.Duration{Duration: 6 * time.Hour},
				OnStale:    tc.onStale,
			}

			gate := NewQuotaGate()
			dec, err := gate.Check(context.Background(), worker, agent, provider, QuotaKindRetry, nil)
			if err != nil {
				t.Fatalf("Check: %v", err)
			}
			if dec.Allowed != tc.wantOK {
				t.Fatalf("Allowed = %v, want %v (dec=%+v)", dec.Allowed, tc.wantOK, dec)
			}
			if !dec.Stale {
				t.Fatalf("expected the expired snapshot to be marked stale (dec=%+v)", dec)
			}
			if tc.wantOK && dec.WouldDeny {
				t.Fatalf("the expired weekly window must not deny (dec=%+v)", dec)
			}
			if tc.wantOK && len(dec.Reasons) == 0 {
				t.Fatalf("expected the decision to note the expired snapshot")
			}
		})
	}
}

func TestEvaluateQuotaSkipsOnlyTheExpiredWindow(t *testing.T) {
	now := time.Now()
	snap := &kubeadp.QuotaSnapshot{Windows: []kubeadp.QuotaWindow{
		quotaWindow(kubeadp.QuotaWindowFiveHour, "g", 100, 0, now.Add(-time.Minute).Format(time.RFC3339), kubeadp.QuotaProviderStatusRejected),
		quotaWindow(kubeadp.QuotaWindowWeekly, "g", 98, 2, now.Add(72*time.Hour).Format(time.RFC3339), kubeadp.QuotaProviderStatusAllowed),
	}}
	evals, _, violations := EvaluateQuota(&kubeadpv1alpha1.QuotaProvider{}, snap, now)
	if len(evals) != 1 || evals[0].Name != string(kubeadp.QuotaWindowWeekly) {
		t.Fatalf("expected only the weekly window, got %+v", evals)
	}
	if len(violations) != 1 {
		t.Fatalf("an exhausted weekly window must still deny after the five-hour reset, got %v", violations)
	}
}

func TestMirrorQuotaStatusMarksStale(t *testing.T) {
	now := time.Now()
	q := &kubeadp.QuotaResponse{
		Snapshots: []kubeadp.QuotaSnapshot{
			{
				// Fresh snapshot with one live and one expired window: stale
				// as a whole (a window reset passed), only the expired window
				// is marked per-window.
				Engine:    "opencode",
				FetchedAt: now.Add(-time.Minute).Format(time.RFC3339),
				Windows: []kubeadp.QuotaWindow{
					// Live window: reset in the future, not stale.
					{Name: "five_hour", Group: "g", UsedPercent: 40, RemainingPercent: 60, ResetsAt: now.Add(3 * time.Hour).Format(time.RFC3339)},
					// Expired window: reset in the past, stale.
					{Name: "weekly", Group: "g", UsedPercent: 73, RemainingPercent: 27, ResetsAt: now.Add(-48 * time.Hour).Format(time.RFC3339)},
				},
			},
			{
				// Snapshot older than the stale threshold with a live window:
				// stale by age, the window inherits it.
				Engine:    "claude-code",
				FetchedAt: now.Add(-8 * 24 * time.Hour).Format(time.RFC3339),
				Windows: []kubeadp.QuotaWindow{
					{Name: "five_hour", Group: "g", UsedPercent: 10, RemainingPercent: 90, ResetsAt: now.Add(3 * time.Hour).Format(time.RFC3339)},
				},
			},
			{
				// Fresh snapshot, only live windows: not stale.
				Engine:    "antigravity",
				FetchedAt: now.Add(-time.Minute).Format(time.RFC3339),
				Windows: []kubeadp.QuotaWindow{
					{Name: "five_hour", Group: "g", UsedPercent: 10, RemainingPercent: 90, ResetsAt: now.Add(3 * time.Hour).Format(time.RFC3339)},
				},
			},
		},
	}
	status := mirrorQuotaStatus(q, &kubeadpv1alpha1.QuotaProvider{}, now)
	if status == nil || len(status.Snapshots) != 3 {
		t.Fatalf("expected three mirrored snapshots, got %+v", status)
	}
	mixed := status.Snapshots[0]
	if !mixed.Stale {
		t.Fatalf("snapshot with an expired window must be marked stale: %+v", mixed)
	}
	if mixed.Windows[0].Stale {
		t.Fatalf("a window that is still running stays current: %+v", mixed.Windows[0])
	}
	if !mixed.Windows[1].Stale {
		t.Fatalf("window past its reset must be stale: %+v", mixed.Windows[1])
	}
	if mixed.Windows[1].ResetsAt == nil {
		t.Fatalf("expected the reset time to be mirrored")
	}
	old := status.Snapshots[1]
	if !old.Stale {
		t.Fatalf("snapshot older than the stale threshold must be stale: %+v", old)
	}
	if !old.Windows[0].Stale {
		t.Fatalf("window of an age-stale snapshot must be stale: %+v", old.Windows[0])
	}
	fresh := status.Snapshots[2]
	if fresh.Stale {
		t.Fatalf("fresh snapshot with live windows must not be stale: %+v", fresh)
	}
	if fresh.Windows[0].Stale {
		t.Fatalf("live window of a fresh snapshot must not be stale: %+v", fresh.Windows[0])
	}
}

func TestWorkerQuotaFromSnapshotsMarksStale(t *testing.T) {
	now := time.Now()
	snaps := []kubeadp.QuotaSnapshot{
		{
			Engine:    "opencode",
			FetchedAt: now.Add(-time.Minute).Format(time.RFC3339),
			Windows: []kubeadp.QuotaWindow{
				{Name: "five_hour", Group: "g", RemainingPercent: 60, ResetsAt: now.Add(3 * time.Hour).Format(time.RFC3339)},
				{Name: "weekly", Group: "g", RemainingPercent: 27, ResetsAt: now.Add(-48 * time.Hour).Format(time.RFC3339)},
			},
		},
	}
	out := workerQuotaFromSnapshots(snaps, &kubeadpv1alpha1.QuotaProvider{}, now)
	if len(out) != 2 {
		t.Fatalf("expected one entry per window, got %+v", out)
	}
	if out[0].Group != "g" || out[0].Window != "five_hour" || out[0].RemainingPercent != 60 || out[0].Stale {
		t.Fatalf("live window mirrored wrong: %+v", out[0])
	}
	if out[0].ResetsAt == nil {
		t.Fatalf("expected the reset time to be mirrored")
	}
	if !out[1].Stale {
		t.Fatalf("window past its reset must be stale: %+v", out[1])
	}
}

func boolToStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

func TestEvaluateQuotaZeroUsableWindowSetsCanUseZero(t *testing.T) {
	now := time.Now()
	snap := &kubeadp.QuotaSnapshot{
		Engine:    "claude-code",
		FetchedAt: now.Format(time.RFC3339),
		Windows: []kubeadp.QuotaWindow{
			{Name: string(kubeadp.QuotaWindowFiveHour), RemainingPercent: 0, UsedPercent: 100, ProviderStatus: kubeadp.QuotaProviderStatusRejected},
			{Name: string(kubeadp.QuotaWindowWeekly), RemainingPercent: 80, UsedPercent: 20, ProviderStatus: kubeadp.QuotaProviderStatusAllowed},
		},
	}
	_, canUse, violations := EvaluateQuota(&kubeadpv1alpha1.QuotaProvider{}, snap, now)
	if canUse != 0 {
		t.Fatalf("canUse = %d, want 0 when five_hour is exhausted", canUse)
	}
	if len(violations) == 0 {
		t.Fatalf("expected violations for exhausted five_hour window")
	}
}

func TestAdoptionConfigNilEnabledDefaultsTrue(t *testing.T) {
	orch := &kubeadpv1alpha1.Agent{
		Spec: kubeadpv1alpha1.AgentSpec{
			Role: kubeadpv1alpha1.AgentRoleOrchestrator,
			Orchestrator: &kubeadpv1alpha1.OrchestratorConfig{
				Adoption: &kubeadpv1alpha1.OrchestratorAdoptionConfig{
					MaxActiveJobs: 50,
				},
			},
		},
	}
	cfg := adoptionConfig([]*kubeadpv1alpha1.Agent{orch})
	if cfg.Enabled == nil || !*cfg.Enabled {
		t.Fatalf("expected Enabled=true when Adoption.Enabled is nil, got %v", cfg.Enabled)
	}
	if cfg.MaxActiveJobs != 50 {
		t.Fatalf("MaxActiveJobs = %d, want 50", cfg.MaxActiveJobs)
	}
}

// TestQuotaWindowMinRemainingPercentPointer verifies the pointer semantics of
// QuotaWindow.MinRemainingPercent: an unset (nil) field uses the built-in
// defaults (10 for five_hour, 5 for weekly), while an explicit 0 means 0 and
// must not fall back to the default.
func TestQuotaWindowMinRemainingPercentPointer(t *testing.T) {
	now := time.Now()
	win := func(group string, remaining float64) kubeadp.QuotaWindow {
		return kubeadp.QuotaWindow{
			Name:             group,
			Group:            group,
			UsedPercent:      100 - remaining,
			RemainingPercent: remaining,
			ProviderStatus:   kubeadp.QuotaProviderStatusAllowed,
		}
	}

	// Unset (nil) keeps the defaults: five_hour 10, weekly 5.
	evalFive, _, _ := EvaluateQuota(
		&kubeadpv1alpha1.QuotaProvider{Windows: &kubeadpv1alpha1.QuotaWindows{FiveHour: &kubeadpv1alpha1.QuotaWindow{}}},
		&kubeadp.QuotaSnapshot{Windows: []kubeadp.QuotaWindow{win(string(kubeadp.QuotaWindowFiveHour), 50)}},
		now,
	)
	foundFive := false
	for _, e := range evalFive {
		if e.Name == string(kubeadp.QuotaWindowFiveHour) {
			foundFive = true
			if e.MinRemainingPercent != 10 {
				t.Errorf("unset five_hour MinRemainingPercent = %d, want default 10", e.MinRemainingPercent)
			}
		}
	}
	if !foundFive {
		t.Fatalf("expected a five_hour evaluation")
	}

	evalWeekly, _, _ := EvaluateQuota(
		&kubeadpv1alpha1.QuotaProvider{Windows: &kubeadpv1alpha1.QuotaWindows{Weekly: &kubeadpv1alpha1.QuotaWindow{}}},
		&kubeadp.QuotaSnapshot{Windows: []kubeadp.QuotaWindow{win(string(kubeadp.QuotaWindowWeekly), 50)}},
		now,
	)
	for _, e := range evalWeekly {
		if e.Name == string(kubeadp.QuotaWindowWeekly) && e.MinRemainingPercent != 5 {
			t.Errorf("unset weekly MinRemainingPercent = %d, want default 5", e.MinRemainingPercent)
		}
	}

	// Explicit 0 means 0, not the default.
	zero := int32(0)
	evalZero, _, _ := EvaluateQuota(
		&kubeadpv1alpha1.QuotaProvider{Windows: &kubeadpv1alpha1.QuotaWindows{FiveHour: &kubeadpv1alpha1.QuotaWindow{MinRemainingPercent: &zero}}},
		&kubeadp.QuotaSnapshot{Windows: []kubeadp.QuotaWindow{win(string(kubeadp.QuotaWindowFiveHour), 100)}},
		now,
	)
	for _, e := range evalZero {
		if e.Name == string(kubeadp.QuotaWindowFiveHour) {
			if e.MinRemainingPercent != 0 {
				t.Errorf("explicit 0 five_hour MinRemainingPercent = %d, want 0 (not the default 10)", e.MinRemainingPercent)
			}
			// With minRemaining 0 and 100% remaining there must be no violation.
			if e.Violation {
				t.Errorf("expected no violation with minRemaining=0 and 100%% remaining, got %q", e.Reason)
			}
		}
	}

	// An explicit 0 that would otherwise violate if the default applied: five_hour
	// at 5% remaining is a violation with the default 10 but not with minRemaining 0.
	evalZeroViolation, _, _ := EvaluateQuota(
		&kubeadpv1alpha1.QuotaProvider{Windows: &kubeadpv1alpha1.QuotaWindows{FiveHour: &kubeadpv1alpha1.QuotaWindow{MinRemainingPercent: &zero}}},
		&kubeadp.QuotaSnapshot{Windows: []kubeadp.QuotaWindow{win(string(kubeadp.QuotaWindowFiveHour), 5)}},
		now,
	)
	for _, e := range evalZeroViolation {
		if e.Name == string(kubeadp.QuotaWindowFiveHour) && e.Violation {
			t.Errorf("explicit minRemaining 0 must not flag 5%% remaining as a violation (default 10 would), got %q", e.Reason)
		}
	}
}

func TestQuotaGateRefreshDueClaimsWithinInterval(t *testing.T) {
	gate := NewQuotaGate()
	ctx := context.Background()
	provider := &kubeadpv1alpha1.QuotaProvider{MinRefreshInterval: metav1.Duration{Duration: time.Minute}}
	key := "default/test-agent/default"
	if !gate.refreshDue(ctx, key, provider) {
		t.Fatal("first refreshDue = false, want true")
	}
	if gate.refreshDue(ctx, key, provider) {
		t.Fatal("second refreshDue within the interval = true, want false (the first caller must claim the key)")
	}
}

func TestQuotaGateConcurrentAdmitsRefreshOnce(t *testing.T) {
	fetched := time.Now().Add(-time.Minute).Format(time.RFC3339)
	fw := fake.New("token-abc")
	defer fw.Close()
	fw.SetQuotaV2([]kubeadp.QuotaSnapshot{{
		Engine:    "opencode",
		FetchedAt: fetched,
		Windows:   []kubeadp.QuotaWindow{quotaWindow(kubeadp.QuotaWindowFiveHour, "g", 40, 60, "", kubeadp.QuotaProviderStatusAllowed)},
	}}, &kubeadp.QuotaDecision{Mode: "warn", Allowed: true, CanUsePercent: 60})
	worker, err := kubeadp.New(fw.URL(), "token-abc")
	if err != nil {
		t.Fatalf("kubeadp.New: %v", err)
	}
	agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"}}
	provider := &kubeadpv1alpha1.QuotaProvider{
		Enforcement:        kubeadpv1alpha1.QuotaEnforcementWarn,
		AccountKey:         "default",
		MinRefreshInterval: metav1.Duration{Duration: time.Minute},
		StaleAfter:         metav1.Duration{Duration: 6 * time.Hour},
		OnStale:            kubeadpv1alpha1.QuotaOnStaleAllow,
	}
	gate := NewQuotaGate()
	const n = 8
	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, errs[i] = gate.Check(context.Background(), worker, agent, provider, QuotaKindJob, nil)
		}(i)
	}
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("admit %d: %v", i, err)
		}
	}
	refreshes := 0
	for _, r := range fw.Requests() {
		if r.Method == http.MethodPost && r.Path == "/api/v1/quota/refresh" {
			refreshes++
		}
	}
	if refreshes != 1 {
		t.Fatalf("concurrent admits issued %d quota refreshes, want 1", refreshes)
	}
}
