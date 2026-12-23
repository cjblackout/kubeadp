// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// QuotaKind identifies which workload is being admitted so the gate can apply
// the correct Warn semantics (a Job start is held, while a session start or
// retry is allowed with a warning).
type QuotaKind string

const (
	// QuotaKindJob is a first-time Job start.
	QuotaKindJob QuotaKind = "job"
	// QuotaKindRetry is a retry of a finished Job.
	QuotaKindRetry QuotaKind = "retry"
	// QuotaKindSession is an AgentSession start.
	QuotaKindSession QuotaKind = "session"
)

// QuotaDecision is the operator-side result of evaluating a provider quota
// before admitting a workload.
type QuotaDecision struct {
	Mode          kubeadpv1alpha1.QuotaEnforcement
	Allowed       bool
	WouldDeny     bool
	Held          bool
	Reasons       []string
	CanUsePercent int32
	Stale         bool
	Refreshed     bool
}

// quotaRefreshState tracks the last explicit refresh per account key so the
// controller refreshes at most once per minRefreshInterval.
type quotaRefreshState struct {
	at       time.Time
	snapshot *kubeadp.QuotaRefreshResponse
}

// QuotaGate evaluates provider quota snapshots before a Job or session is
// admitted. It is a separate type so the Job controller can embed it without
// disturbing the existing rate-limit quota path. It is stateless except for the
// in-memory refresh throttling map.
type QuotaGate struct {
	mu      sync.Mutex
	refresh map[string]quotaRefreshState
}

// NewQuotaGate returns a QuotaGate ready for use.
func NewQuotaGate() *QuotaGate {
	return &QuotaGate{refresh: make(map[string]quotaRefreshState)}
}

// QuotaWindowEvaluation is the per-window result of EvaluateQuota.
type QuotaWindowEvaluation struct {
	Name                string
	Group               string
	UsedPercent         int32
	RemainingPercent    int32
	MinRemainingPercent int32
	Usable              int32
	ReservePercent      int32
	Pacing              bool
	PaceHeadroom        int32
	ProviderStatus      kubeadp.QuotaProviderStatus
	ResetsAt            *metav1.Time
	Violation           bool
	Reason              string
}

// EvaluateQuota is the single pure calculation shared between a snapshot's
// windows. It computes the usable percentage and can-use percentage for a
// snapshot, mirroring the worker's evaluation:
//
//   - used%/remaining% per window come straight from the snapshot.
//   - weekly pacing: n = 1 + whole days elapsed since (resets_at - 7d);
//     allowed_used = min(100, n*100/7); pace_headroom = max(0, allowed_used - used).
//   - usable per window: five_hour = remaining;
//     weekly = pace_headroom when pacing is enabled, else remaining.
//   - can_use% = max(0, min over windows of (usable - reserve)).
//   - violation when remaining < minRemainingPercent, or pacing and headroom
//     is zero, or provider_status is rejected.
//   - Only five_hour/weekly windows can violate.
//
// It returns the per-window evaluations, the combined can-use percent and the
// list of violation reasons. `now` is supplied so the pacing math is testable.
func EvaluateQuota(provider *kubeadpv1alpha1.QuotaProvider, snapshot *kubeadp.QuotaSnapshot, now time.Time) ([]QuotaWindowEvaluation, int32, []string) {
	if provider == nil || snapshot == nil {
		return nil, 0, nil
	}
	var windows []QuotaWindowEvaluation
	var violations []string
	canUse := int32(-1)
	for _, w := range snapshot.Windows {
		name := kubeadp.QuotaWindowName(w.Name)
		if name != kubeadp.QuotaWindowFiveHour && name != kubeadp.QuotaWindowWeekly {
			continue
		}
		win := windowFor(provider, name)
		minRemaining := int32(10)
		if name == kubeadp.QuotaWindowWeekly {
			minRemaining = 5
		}
		if win != nil && win.MinRemainingPercent != nil {
			minRemaining = *win.MinRemainingPercent
		}
		used := int32(math.Round(w.UsedPercent))
		remaining := int32(math.Round(w.RemainingPercent))
		resetsAt := parseTimePtr(w.ResetsAt)

		eval := QuotaWindowEvaluation{
			Name:                string(name),
			Group:               w.Group,
			UsedPercent:         used,
			RemainingPercent:    remaining,
			MinRemainingPercent: minRemaining,
			ProviderStatus:      w.ProviderStatus,
			ResetsAt:            resetsAt,
		}
		if win != nil {
			eval.ReservePercent = win.ReservePercent
			eval.Pacing = win.Pacing
		}
		switch name {
		case kubeadp.QuotaWindowFiveHour:
			eval.Usable = remaining
		case kubeadp.QuotaWindowWeekly:
			if eval.Pacing {
				allowedUsed := weeklyAllowedUsed(resetsAt, now)
				headroom := allowedUsed - used
				if headroom < 0 {
					headroom = 0
				}
				eval.PaceHeadroom = headroom
				eval.Usable = headroom
			} else {
				eval.Usable = remaining
			}
		}

		usable := int32(-1)
		if eval.Usable >= 0 {
			usable = eval.Usable
		}
		if usable >= 0 {
			v := usable - eval.ReservePercent
			if v < 0 {
				v = 0
			}
			if canUse < 0 || v < canUse {
				canUse = v
			}
		}

		switch {
		case w.ProviderStatus == kubeadp.QuotaProviderStatusRejected:
			eval.Violation = true
			eval.Reason = fmt.Sprintf("%s provider reports quota rejected", name)
		case remaining < minRemaining:
			eval.Violation = true
			eval.Reason = fmt.Sprintf("%s remaining %d%% below minimum %d%%", name, remaining, minRemaining)
		case eval.Pacing && eval.PaceHeadroom == 0:
			eval.Violation = true
			eval.Reason = fmt.Sprintf("%s pacing headroom exhausted", name)
		}
		windows = append(windows, eval)
		if eval.Violation {
			violations = append(violations, eval.Reason)
		}
	}
	if canUse < 0 {
		canUse = 0
	}
	return windows, canUse, violations
}

func windowFor(provider *kubeadpv1alpha1.QuotaProvider, name kubeadp.QuotaWindowName) *kubeadpv1alpha1.QuotaWindow {
	if provider == nil || provider.Windows == nil {
		return nil
	}
	switch name {
	case kubeadp.QuotaWindowFiveHour:
		return provider.Windows.FiveHour
	case kubeadp.QuotaWindowWeekly:
		return provider.Windows.Weekly
	}
	return nil
}

// weeklyAllowedUsed computes min(100, n*100/7) where n = 1 + whole days since
// the weekly window began (resets_at - 7d).
func weeklyAllowedUsed(resetsAt *metav1.Time, now time.Time) int32 {
	if resetsAt == nil {
		return 100
	}
	windowStart := resetsAt.Time.Add(-7 * 24 * time.Hour)
	days := math.Floor(now.Sub(windowStart).Hours() / 24)
	n := int32(days) + 1
	if n < 1 {
		n = 1
	}
	allowed := n * 100 / 7
	if allowed > 100 {
		allowed = 100
	}
	return allowed
}

func parseTimePtr(s string) *metav1.Time {
	if s == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return nil
	}
	mt := metav1.NewTime(t)
	return &mt
}

// effectiveEnforcement returns the mode applied when a provider is configured,
// defaulting to Warn per the spec.
func effectiveEnforcement(provider *kubeadpv1alpha1.QuotaProvider) kubeadpv1alpha1.QuotaEnforcement {
	if provider == nil {
		return kubeadpv1alpha1.QuotaEnforcementOff
	}
	if provider.Enforcement == "" {
		return kubeadpv1alpha1.QuotaEnforcementWarn
	}
	return provider.Enforcement
}

// Check evaluates the provider quota for the given workload kind and returns
// the decision. Refresh happens first (at most once per minRefreshInterval per
// account key, tracked in-memory). A failed or rate-limited refresh falls back
// to the cached snapshot via the worker's GET /quota, applying the staleness
// rules (snapshot older than staleAfter -> onStale Allow|Deny, default Allow).
func (g *QuotaGate) Check(ctx context.Context, worker *kubeadp.Client, agent *kubeadpv1alpha1.Agent, provider *kubeadpv1alpha1.QuotaProvider, kind QuotaKind, recorder events.EventRecorder) (QuotaDecision, error) {
	dec := QuotaDecision{Mode: effectiveEnforcement(provider)}
	if provider == nil || worker == nil || agent == nil || dec.Mode == kubeadpv1alpha1.QuotaEnforcementOff {
		dec.Allowed = true
		return dec, nil
	}
	logger := log.FromContext(ctx)

	accountKey := provider.AccountKey
	if accountKey == "" {
		accountKey = "default"
	}
	refreshKey := fmt.Sprintf("%s/%s/%s", agent.Namespace, agent.Name, accountKey)

	var snap *kubeadp.QuotaSnapshot
	var decision *kubeadp.QuotaDecision

	// Refresh before deciding: at most once per minRefreshInterval per agent/account key.
	if g.refreshDue(ctx, refreshKey, provider) {
		out, err := worker.RefreshQuota(ctx, kubeadp.RefreshQuotaRequest{Engine: "", AccountKey: accountKey})
		if err == nil && out != nil {
			dec.Refreshed = true
			g.rememberRefresh(refreshKey, provider, out)
			snap = selectQuotaSnapshot(out.Snapshots, agentEngineString(agent), provider.AccountKey)
			decision = out.Decision
		} else {
			// Failed refresh falls back to the cached snapshot below.
			logger.V(1).Info("quota refresh failed, falling back to cached snapshot", "agent", agent.Name, "error", err)
		}
	}

	// Fetch the cached snapshot when the refresh did not produce one.
	if snap == nil || decision == nil {
		cached, cachedDecision, err := g.cachedSnapshot(ctx, worker, agent, provider.AccountKey)
		if err != nil {
			return dec, err
		}
		if snap == nil {
			snap = cached
		}
		if decision == nil {
			decision = cachedDecision
		}
	}
	if decision != nil {
		dec.Stale = decision.Stale
		dec.Refreshed = dec.Refreshed || decision.Refreshed
	}

	if snap == nil {
		// No snapshot at all; without data we cannot deny, record as stale.
		dec.Stale = true
		dec.Allowed = true
		return dec, nil
	}
	now := time.Now()
	dec.Stale = dec.Stale || snapshotIsStale(snap, provider)
	expired := anyWindowResetPassed(snap, now)

	// Staleness rules on the cached path.
	if dec.Stale {
		if expired {
			// A snapshot whose window has already been reset describes a
			// finished period: it is never used for pacing or admission. The
			// onStale policy decides between allowing the unmeasured start and
			// denying it; a fresh snapshot arrives with the next refresh.
			switch provider.OnStale {
			case kubeadpv1alpha1.QuotaOnStaleDeny:
				dec.WouldDeny = true
				dec.Allowed = false
				dec.Reasons = append(dec.Reasons, "snapshot is stale (window reset passed) and onStale=Deny")
				recordQuotaEvent(recorder, agent, "QuotaStale", string(kind), "provider quota snapshot is past its window reset; onStale=Deny")
				return dec, nil
			default: // Allow (default)
				dec.Allowed = true
				dec.Reasons = append(dec.Reasons, "snapshot is stale (window reset passed); refresh pending")
				recordQuotaEvent(recorder, agent, "QuotaStale", string(kind), "provider quota snapshot is past its window reset; refresh pending")
				return dec, nil
			}
		}
		staleAfter := quotaStaleAfter(provider)
		if snapshotAge(snap) > staleAfter {
			switch provider.OnStale {
			case kubeadpv1alpha1.QuotaOnStaleDeny:
				dec.WouldDeny = true
				dec.Allowed = false
				dec.Reasons = append(dec.Reasons, "snapshot is stale and onStale=Deny")
				recordQuotaEvent(recorder, agent, "QuotaStale", string(kind), "provider quota snapshot is stale; onStale=Deny")
				return dec, nil
			default: // Allow (default)
				recordQuotaEvent(recorder, agent, "QuotaStale", string(kind), "provider quota snapshot is stale; onStale=Allow")
			}
		}
	}

	evals, canUse, violations := EvaluateQuota(provider, snap, now)
	dec.CanUsePercent = canUse
	dec.Reasons = violations
	dec.WouldDeny = len(violations) > 0
	dec.Allowed = true
	if dec.WouldDeny {
		switch dec.Mode {
		case kubeadpv1alpha1.QuotaEnforcementStrict:
			dec.Allowed = false
		case kubeadpv1alpha1.QuotaEnforcementWarn:
			if kind == QuotaKindJob {
				dec.Allowed = false
				dec.Held = true
			}
		case kubeadpv1alpha1.QuotaEnforcementAudit:
			dec.Allowed = true
		default: // Off
			dec.Allowed = true
		}
	}

	recordQuotaDecision(agent, kind, dec, evals)
	return dec, nil
}

// recordQuotaEvent emits an event against the Agent when a recorder is
// available. The controllers surface the QuotaHeld/QuotaDenied events on the
// Job/session instead; this records staleness on the Agent object.
func recordQuotaEvent(r events.EventRecorder, agent *kubeadpv1alpha1.Agent, reason, kind, msg string) {
	if r != nil {
		r.Eventf(agent, nil, corev1.EventTypeWarning, reason, kind, "%s", msg)
	}
}

// cachedSnapshot fetches the provider quota via the worker's GET /quota (cache
// only, never calls a provider).
func (g *QuotaGate) cachedSnapshot(ctx context.Context, worker *kubeadp.Client, agent *kubeadpv1alpha1.Agent, accountKey string) (*kubeadp.QuotaSnapshot, *kubeadp.QuotaDecision, error) {
	q, err := worker.Quota(ctx, false)
	if err != nil {
		return nil, nil, err
	}
	if q == nil {
		return nil, nil, nil
	}
	return selectQuotaSnapshot(q.Snapshots, agentEngineString(agent), accountKey), q.Decision, nil
}

func agentEngineString(agent *kubeadpv1alpha1.Agent) string {
	if agent == nil || agent.Spec.Engine == nil {
		return ""
	}
	return string(*agent.Spec.Engine)
}

// selectQuotaSnapshot picks the snapshot matching engine and accountKey when available,
// falling back to engine-only, accountKey-only, or the first snapshot.
func selectQuotaSnapshot(snaps []kubeadp.QuotaSnapshot, engine, accountKey string) *kubeadp.QuotaSnapshot {
	if len(snaps) == 0 {
		return nil
	}
	if engine != "" && accountKey != "" {
		for i := range snaps {
			if snaps[i].Engine == engine && snaps[i].AccountKey == accountKey {
				s := snaps[i]
				return &s
			}
		}
	}
	if accountKey != "" {
		for i := range snaps {
			if snaps[i].AccountKey == accountKey {
				s := snaps[i]
				return &s
			}
		}
	}
	if engine != "" {
		for i := range snaps {
			if snaps[i].Engine == engine {
				s := snaps[i]
				return &s
			}
		}
	}
	s := snaps[0]
	return &s
}

// refreshDue reports whether an explicit refresh should be issued now given
// the recorded refresh timestamps.
func (g *QuotaGate) refreshDue(ctx context.Context, accountKey string, provider *kubeadpv1alpha1.QuotaProvider) bool {
	_ = ctx
	interval := provider.MinRefreshInterval.Duration
	if interval <= 0 {
		interval = 60 * time.Second
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	prev, ok := g.refresh[accountKey]
	if !ok {
		return true
	}
	return time.Since(prev.at) >= interval
}

// rememberRefresh stores the last refresh per account key.
func (g *QuotaGate) rememberRefresh(accountKey string, provider *kubeadpv1alpha1.QuotaProvider, out *kubeadp.QuotaRefreshResponse) {
	_ = provider
	g.mu.Lock()
	defer g.mu.Unlock()
	g.refresh[accountKey] = quotaRefreshState{at: time.Now(), snapshot: out}
}

// snapshotIsStale reports whether the snapshot's fetched_at exceeds staleAfter
// (or 3 refresh intervals when staleAfter is unset) or any window's resets_at is in the past.
func snapshotIsStale(snap *kubeadp.QuotaSnapshot, provider *kubeadpv1alpha1.QuotaProvider) bool {
	if snap == nil || snap.FetchedAt == "" {
		return true
	}
	return snapshotFetchedStale(snap, quotaStaleAfter(provider), time.Now()) ||
		anyWindowResetPassed(snap, time.Now())
}

// quotaStaleAfter returns the configured stale threshold: staleAfter when set,
// otherwise 3 * minRefreshInterval capped at the 6h default.
func quotaStaleAfter(provider *kubeadpv1alpha1.QuotaProvider) time.Duration {
	staleAfter := 6 * time.Hour
	if provider != nil && provider.StaleAfter.Duration > 0 {
		staleAfter = provider.StaleAfter.Duration
	} else if provider != nil && provider.MinRefreshInterval.Duration > 0 {
		if three := 3 * provider.MinRefreshInterval.Duration; three < staleAfter {
			staleAfter = three
		}
	}
	return staleAfter
}

// snapshotFetchedStale reports whether the snapshot's fetched_at exceeds
// staleAfter (or the snapshot carries no usable fetch time).
func snapshotFetchedStale(snap *kubeadp.QuotaSnapshot, staleAfter time.Duration, now time.Time) bool {
	if snap == nil || snap.FetchedAt == "" {
		return true
	}
	ft, err := time.Parse(time.RFC3339, snap.FetchedAt)
	if err != nil {
		return true
	}
	return now.Sub(ft) > staleAfter
}

// anyWindowResetPassed reports whether any window's resets_at has already
// passed. A snapshot past a window reset is stale regardless of its age: the
// usage values describe a finished period.
func anyWindowResetPassed(snap *kubeadp.QuotaSnapshot, now time.Time) bool {
	if snap == nil {
		return false
	}
	for _, w := range snap.Windows {
		if w.ResetsAt == "" {
			continue
		}
		if rt, err := time.Parse(time.RFC3339, w.ResetsAt); err == nil && now.After(rt) {
			return true
		}
	}
	return false
}

func snapshotAge(snap *kubeadp.QuotaSnapshot) time.Duration {
	if snap == nil || snap.FetchedAt == "" {
		return time.Duration(1<<63 - 1)
	}
	ft, err := time.Parse(time.RFC3339, snap.FetchedAt)
	if err != nil {
		return time.Duration(1<<63 - 1)
	}
	return time.Since(ft)
}

// recordQuotaDecision updates metrics for the decision and any per-window
// remaining-percent gauges.
func recordQuotaDecision(agent *kubeadpv1alpha1.Agent, kind QuotaKind, dec QuotaDecision, evals []QuotaWindowEvaluation) {
	engine := ""
	if agent.Spec.Engine != nil {
		engine = string(*agent.Spec.Engine)
	}
	result := "allowed"
	switch {
	case dec.Held:
		result = "held"
	case dec.WouldDeny:
		result = "denied"
	}
	quotaDecisionsTotal := QuotaDecisionsTotal
	quotaCanUsePercent := QuotaCanUsePercent
	quotaRemainingPercent := QuotaRemainingPercent
	quotaDecisionsTotal.WithLabelValues(string(dec.Mode), result).Inc()
	quotaCanUsePercent.WithLabelValues(agent.Name, string(kind)).Set(float64(dec.CanUsePercent))
	for _, e := range evals {
		quotaRemainingPercent.WithLabelValues(agent.Name, engine, e.Name, e.Group).Set(float64(e.RemainingPercent))
	}
}

// mirrorQuotaStatus converts a worker QuotaResponse into the Agent status
// quota block (used by the Agent sync and the REST handler).
func mirrorQuotaStatus(q *kubeadp.QuotaResponse, provider *kubeadpv1alpha1.QuotaProvider, now time.Time) *kubeadpv1alpha1.QuotaStatus {
	if q == nil {
		return nil
	}
	nowMeta := metav1.NewTime(now)
	status := &kubeadpv1alpha1.QuotaStatus{
		Enforcement: effectiveEnforcement(provider),
		FetchedAt:   &nowMeta,
	}
	if q.Decision != nil {
		status.CanUsePercent = int32(math.Round(q.Decision.CanUsePercent))
		status.LastDecision = &kubeadpv1alpha1.QuotaDecisionStatus{
			Time:      nowMeta,
			Allowed:   q.Decision.Allowed,
			WouldDeny: q.Decision.WouldDeny,
			Reason:    strings.Join(q.Decision.Reasons, "; "),
		}
	}
	staleAfter := quotaStaleAfter(provider)
	for _, s := range q.Snapshots {
		ss := kubeadpv1alpha1.QuotaSnapshotStatus{
			Engine:     s.Engine,
			AccountKey: s.AccountKey,
			Provider:   s.Provider,
			Source:     s.Source,
			Via:        s.Via,
			Note:       s.Note,
			// Stale is taken from the worker when it computes it, and derived
			// here for older workers: expired by age or by a passed window
			// reset. A stale snapshot is never used for pacing or admission.
			Stale: s.Stale || snapshotFetchedStale(&s, staleAfter, now) || anyWindowResetPassed(&s, now),
		}
		if ft, err := time.Parse(time.RFC3339, s.FetchedAt); err == nil {
			ss.FetchedAt = metav1.NewTime(ft)
		} else {
			ss.FetchedAt = nowMeta
		}
		for _, w := range s.Windows {
			ws := kubeadpv1alpha1.QuotaWindowStatus{
				Name:             kubeadpv1alpha1.QuotaWindowName(w.Name),
				Group:            w.Group,
				UsedPercent:      int32(math.Round(w.UsedPercent)),
				RemainingPercent: int32(math.Round(w.RemainingPercent)),
				ProviderStatus:   kubeadpv1alpha1.QuotaProviderStatus(w.ProviderStatus),
				// A window of a stale snapshot is stale too: its usage values
				// are as old as the snapshot.
				Stale: ss.Stale || w.Stale,
			}
			if rt := parseTimePtr(w.ResetsAt); rt != nil {
				ws.ResetsAt = rt
				if now.After(rt.Time) {
					ws.Stale = true
				}
			}
			ss.Windows = append(ss.Windows, ws)
		}
		status.Snapshots = append(status.Snapshots, ss)
	}
	return status
}

// workerQuotaFromSnapshots derives the status.worker.quota entries from the
// worker's provider quota snapshots (current workers report an empty bucket
// list). Each entry carries the window's reset time and whether it is stale
// (reset time already passed), so consumers never present a finished period
// as current.
func workerQuotaFromSnapshots(snaps []kubeadp.QuotaSnapshot, provider *kubeadpv1alpha1.QuotaProvider, now time.Time) []kubeadpv1alpha1.WorkerQuotaStatus {
	var out []kubeadpv1alpha1.WorkerQuotaStatus
	staleAfter := quotaStaleAfter(provider)
	for _, s := range snaps {
		snapStale := s.Stale || snapshotFetchedStale(&s, staleAfter, now)
		for _, w := range s.Windows {
			ws := kubeadpv1alpha1.WorkerQuotaStatus{
				Group:            w.Group,
				Window:           w.Name,
				RemainingPercent: int32(math.Round(w.RemainingPercent)),
				Stale:            snapStale || w.Stale,
			}
			if rt := parseTimePtr(w.ResetsAt); rt != nil {
				ws.ResetsAt = rt
				if now.After(rt.Time) {
					ws.Stale = true
				}
			}
			out = append(out, ws)
		}
	}
	return out
}
