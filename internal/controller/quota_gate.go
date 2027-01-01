// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/logging"
)

// heldQuotaRefreshInterval bounds provider refreshes for held Jobs per account.
var heldQuotaRefreshInterval = 10 * time.Minute

// SetHeldQuotaRefreshInterval overrides the held-Job refresh interval when positive.
func SetHeldQuotaRefreshInterval(d time.Duration) {
	if d > 0 {
		heldQuotaRefreshInterval = d
	}
}

// QuotaKind identifies which workload is being admitted for Warn semantics.
type QuotaKind string

const (
	QuotaKindJob     QuotaKind = "job"
	QuotaKindRetry   QuotaKind = "retry"
	QuotaKindSession QuotaKind = "session"
)

// quotaWindowSpec is the single table of supported quota windows, defaults, and display names.
type quotaWindowSpec struct {
	name         kubeadp.QuotaWindowName
	display      string
	minRemaining int32
	paced        bool
	get          func(*kubeadpv1alpha1.QuotaWindows) *kubeadpv1alpha1.QuotaWindow
}

var quotaWindowSpecs = []quotaWindowSpec{
	{kubeadp.QuotaWindowFiveHour, "five-hour", 10, false, func(w *kubeadpv1alpha1.QuotaWindows) *kubeadpv1alpha1.QuotaWindow { return w.FiveHour }},
	{kubeadp.QuotaWindowWeekly, "weekly", 5, true, func(w *kubeadpv1alpha1.QuotaWindows) *kubeadpv1alpha1.QuotaWindow { return w.Weekly }},
}

func lookupWindowSpec(name kubeadp.QuotaWindowName) *quotaWindowSpec {
	for i := range quotaWindowSpecs {
		if quotaWindowSpecs[i].name == name {
			return &quotaWindowSpecs[i]
		}
	}
	return nil
}

// QuotaDecision is the operator-side result of evaluating a provider quota.
type QuotaDecision struct {
	Mode          kubeadpv1alpha1.QuotaEnforcement
	Allowed       bool
	WouldDeny     bool
	Held          bool
	Reasons       []string
	CanUsePercent int32
	Stale         bool
	Refreshed     bool
	Unreadable    bool
	ReadError     error
	Snapshot      *kubeadp.QuotaSnapshot
}

type quotaRefreshState struct{ at time.Time }

type submissionState struct {
	ch   chan struct{}
	snap *kubeadp.QuotaSnapshot
	err  error
}

type QuotaGate struct {
	mu                        sync.Mutex
	refresh                   map[string]quotaRefreshState
	heldRefresh, heldReleased map[string]time.Time
	cause                     map[string]error
	subm                      map[string]*submissionState
	submSnap                  map[string]*kubeadp.QuotaSnapshot
	submErr                   map[string]error
	submAt                    map[string]time.Time
}

func NewQuotaGate() *QuotaGate {
	return &QuotaGate{
		refresh: make(map[string]quotaRefreshState), heldRefresh: make(map[string]time.Time),
		cause: make(map[string]error), subm: make(map[string]*submissionState),
		submSnap: make(map[string]*kubeadp.QuotaSnapshot), submErr: make(map[string]error),
		submAt: make(map[string]time.Time), heldReleased: make(map[string]time.Time),
	}
}

func (g *QuotaGate) lastHeldRefresh(accountKey string, floor time.Time) time.Time {
	g.mu.Lock()
	t := g.heldRefresh[accountKey]
	g.mu.Unlock()
	if t.After(floor) {
		return t
	}
	return floor
}

func (g *QuotaGate) rememberHeldRefresh(accountKey string, now time.Time) {
	g.mu.Lock()
	if now.After(g.heldRefresh[accountKey]) {
		g.heldRefresh[accountKey] = now
	}
	g.mu.Unlock()
}

// mayReleaseHeldJob allows at most one held-Job release per agent per JobMaxRequeueInterval.
func (g *QuotaGate) mayReleaseHeldJob(agentKey string, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if t, ok := g.heldReleased[agentKey]; ok && now.Sub(t) < JobMaxRequeueInterval {
		return false
	}
	g.heldReleased[agentKey] = now
	return true
}

// SubmissionRead returns a submission-time quota snapshot shared by concurrent
// and recent calls for the same Agent and account (separate from held-Job limits).
func (g *QuotaGate) SubmissionRead(ctx context.Context, worker *kubeadp.Client, agent *kubeadpv1alpha1.Agent, provider *kubeadpv1alpha1.QuotaProvider, stored *kubeadp.QuotaSnapshot, dryRun bool, now time.Time) (*kubeadp.QuotaSnapshot, error, bool) {
	if dryRun {
		return nil, nil, false
	}
	accountKey := defaultString(provider.AccountKey, "default")
	key := agent.Namespace + "/" + agent.Name + "/" + accountKey
	engine := agentEngineString(agent)

	g.mu.Lock()
	if s := g.subm[key]; s != nil {
		g.mu.Unlock()
		select {
		case <-s.ch:
			return s.snap, s.err, s.snap != nil
		case <-ctx.Done():
			return nil, ctx.Err(), false
		}
	}
	interval := provider.MinRefreshInterval.Duration
	if interval <= 0 {
		interval = time.Minute
	}
	if at, ok := g.submAt[key]; ok && now.Sub(at) < interval {
		snap, err := newerSubmissionSnapshot(g.submSnap[key], stored), g.submErr[key]
		g.mu.Unlock()
		return snap, err, snap != nil
	}
	s := &submissionState{ch: make(chan struct{})}
	g.subm[key] = s
	g.mu.Unlock()

	defer func() {
		g.mu.Lock()
		delete(g.subm, key)
		g.submAt[key] = now
		if s.snap != nil {
			g.submSnap[key] = s.snap
		}
		if s.err != nil {
			g.submErr[key] = s.err
		} else {
			delete(g.submErr, key)
		}
		g.mu.Unlock()
		close(s.ch)
	}()

	// Detach cancellation so other concurrent callers waiting on s.ch still finish.
	refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), webhookAgentTimeout)
	defer cancel()
	out, err := worker.RefreshQuota(refreshCtx, kubeadp.RefreshQuotaRequest{Engine: engine, AccountKey: accountKey})
	if s.err = g.readCause(key, err); s.err != nil {
		return nil, s.err, false
	}
	s.snap = newerSubmissionSnapshot(selectQuotaSnapshot(out.Snapshots, engine, accountKey), stored)
	return s.snap, s.err, s.snap != nil
}

func newerSubmissionSnapshot(a, b *kubeadp.QuotaSnapshot) *kubeadp.QuotaSnapshot {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	ta, aErr := time.Parse(time.RFC3339, a.FetchedAt)
	tb, bErr := time.Parse(time.RFC3339, b.FetchedAt)
	if aErr != nil || bErr != nil || !ta.Before(tb) {
		return a
	}
	return b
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

// EvaluateQuota computes per-window evaluations, combined can-use%, and violation
// reasons from a snapshot and provider config at now.
func EvaluateQuota(provider *kubeadpv1alpha1.QuotaProvider, snapshot *kubeadp.QuotaSnapshot, now time.Time) ([]QuotaWindowEvaluation, int32, []string) {
	if provider == nil || snapshot == nil {
		return nil, 0, nil
	}
	var windows []QuotaWindowEvaluation
	var violations []string
	canUse := int32(-1)
	for _, w := range snapshot.Windows {
		spec := lookupWindowSpec(kubeadp.QuotaWindowName(w.Name))
		if spec == nil || windowResetPassed(w, now) {
			continue
		}
		win := windowFor(provider, spec.name)
		minRemaining := spec.minRemaining
		if win != nil && win.MinRemainingPercent != nil {
			minRemaining = *win.MinRemainingPercent
		}
		used := int32(math.Round(w.UsedPercent))
		remaining := int32(math.Round(w.RemainingPercent))
		resetsAt := parseTimePtr(w.ResetsAt)

		eval := QuotaWindowEvaluation{
			Name: string(spec.name), Group: w.Group, UsedPercent: used, RemainingPercent: remaining,
			MinRemainingPercent: minRemaining, ProviderStatus: w.ProviderStatus, ResetsAt: resetsAt, Usable: remaining,
		}
		if win != nil {
			eval.ReservePercent, eval.Pacing = win.ReservePercent, win.Pacing
		}
		if spec.paced && eval.Pacing {
			headroom := max(0, weeklyAllowedUsed(resetsAt, now)-used)
			eval.PaceHeadroom, eval.Usable = headroom, headroom
		}
		if eval.Usable >= 0 {
			if v := max(0, eval.Usable-eval.ReservePercent); canUse < 0 || v < canUse {
				canUse = v
			}
		}

		switch {
		case w.ProviderStatus == kubeadp.QuotaProviderStatusRejected:
			eval.Violation, eval.Reason = true, fmt.Sprintf("%s provider reports quota rejected", spec.name)
		case remaining < minRemaining:
			eval.Violation, eval.Reason = true, fmt.Sprintf("%s remaining %d%% below minimum %d%%", spec.name, remaining, minRemaining)
		case eval.Pacing && eval.PaceHeadroom == 0:
			eval.Violation, eval.Reason = true, fmt.Sprintf("%s pacing headroom exhausted", spec.name)
		}
		windows = append(windows, eval)
		if eval.Violation {
			violations = append(violations, eval.Reason)
		}
	}
	return windows, max(0, canUse), violations
}

func windowFor(p *kubeadpv1alpha1.QuotaProvider, name kubeadp.QuotaWindowName) *kubeadpv1alpha1.QuotaWindow {
	if p == nil || p.Windows == nil {
		return nil
	}
	if s := lookupWindowSpec(name); s != nil {
		return s.get(p.Windows)
	}
	return nil
}

func weeklyAllowedUsed(resetsAt *metav1.Time, now time.Time) int32 {
	if resetsAt == nil {
		return 100
	}
	return min(100, max(1, int32(math.Floor(now.Sub(resetsAt.Time.Add(-7*24*time.Hour)).Hours()/24))+1)*100/7)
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

func quotaWindowDisplayName(name string) string {
	if s := lookupWindowSpec(kubeadp.QuotaWindowName(name)); s != nil {
		return s.display
	}
	return name
}

// windowViolationParts names every violation on one window and returns the
// earliest time a start is allowed again (later of reset and next pace step).
func windowViolationParts(agentName string, e QuotaWindowEvaluation, now time.Time) (parts []string, nextStart time.Time) {
	display := quotaWindowDisplayName(e.Name)
	if e.ProviderStatus == kubeadp.QuotaProviderStatusRejected {
		return []string{fmt.Sprintf("Agent %q is over its %s quota: the window is exhausted", agentName, display)}, time.Time{}
	}
	if e.Pacing && e.PaceHeadroom == 0 {
		msg := fmt.Sprintf("Agent %q is over its weekly pace: %d%% used, %d%% allowed today", agentName, e.UsedPercent, weeklyAllowedUsed(e.ResetsAt, now))
		if step := weeklyNextPaceStep(e.ResetsAt, now); !step.IsZero() {
			msg += ", next allowance " + step.UTC().Format(time.RFC3339)
			nextStart = step
		}
		parts = append(parts, msg)
	}
	if e.RemainingPercent < e.MinRemainingPercent {
		msg := fmt.Sprintf("Agent %q is below its %s minimum: %d%% remaining (minimum %d%%)", agentName, display, e.RemainingPercent, e.MinRemainingPercent)
		if e.ResetsAt != nil {
			msg += fmt.Sprintf(", window resets at %s", e.ResetsAt.UTC().Format(time.RFC3339))
			if e.ResetsAt.After(now) && (nextStart.IsZero() || e.ResetsAt.Time.After(nextStart)) {
				nextStart = e.ResetsAt.Time
			}
		}
		parts = append(parts, msg)
	}
	if len(parts) == 0 {
		parts = append(parts, fmt.Sprintf("Agent %q: %s", agentName, e.Reason))
	}
	return parts, nextStart
}

func quotaBlockedMessage(agentName string, evals []QuotaWindowEvaluation, now time.Time) string {
	var parts []string
	for _, e := range evals {
		if e.Violation {
			wp, _ := windowViolationParts(agentName, e, now)
			parts = append(parts, wp...)
		}
	}
	return strings.Join(parts, "; ")
}

func weeklyNextPaceStep(resetsAt *metav1.Time, now time.Time) time.Time {
	if resetsAt == nil {
		return time.Time{}
	}
	windowStart := resetsAt.Time.Add(-7 * 24 * time.Hour)
	n := max(1, int32(math.Floor(now.Sub(windowStart).Hours()/24))+1)
	return windowStart.Add(time.Duration(n) * 24 * time.Hour)
}

// violatedWindowTimes returns the latest (all clear) and earliest (next refresh)
// recovery times across violating windows; both are zero if any is unknown.
func violatedWindowTimes(evals []QuotaWindowEvaluation, now time.Time) (messageTime, refreshTime time.Time) {
	for _, e := range evals {
		if !e.Violation {
			continue
		}
		t := violatedWindowNextStart(e, now)
		if t.IsZero() {
			return time.Time{}, time.Time{}
		}
		if messageTime.IsZero() || t.After(messageTime) {
			messageTime = t
		}
		if refreshTime.IsZero() || t.Before(refreshTime) {
			refreshTime = t
		}
	}
	return messageTime, refreshTime
}

func violatedWindowNextStart(e QuotaWindowEvaluation, now time.Time) time.Time {
	_, nextStart := windowViolationParts("", e, now)
	return nextStart
}

func effectiveEnforcement(p *kubeadpv1alpha1.QuotaProvider) kubeadpv1alpha1.QuotaEnforcement {
	if p == nil {
		return kubeadpv1alpha1.QuotaEnforcementOff
	}
	if p.Enforcement == "" {
		return kubeadpv1alpha1.QuotaEnforcementWarn
	}
	return p.Enforcement
}

// Check evaluates the provider quota before admitting a workload, refreshing at
// most once per minRefreshInterval per account key.
func (g *QuotaGate) Check(ctx context.Context, worker *kubeadp.Client, agent *kubeadpv1alpha1.Agent, provider *kubeadpv1alpha1.QuotaProvider, kind QuotaKind, recorder events.EventRecorder) (QuotaDecision, error) {
	dec := QuotaDecision{Mode: effectiveEnforcement(provider)}
	if provider == nil || worker == nil || agent == nil || dec.Mode == kubeadpv1alpha1.QuotaEnforcementOff {
		dec.Allowed = true
		return dec, nil
	}
	logger := log.FromContext(ctx)
	accountKey := defaultString(provider.AccountKey, "default")
	refreshKey := fmt.Sprintf("%s/%s/%s", agent.Namespace, agent.Name, accountKey)

	var snap *kubeadp.QuotaSnapshot
	var decision *kubeadp.QuotaDecision
	var readErr error

	if g.refreshDue(ctx, refreshKey, provider) {
		out, err := worker.RefreshQuota(ctx, kubeadp.RefreshQuotaRequest{Engine: "", AccountKey: accountKey})
		err = g.readCause(refreshKey, err)
		if err == nil && out != nil {
			dec.Refreshed = true
			g.mu.Lock()
			g.refresh[refreshKey] = quotaRefreshState{at: time.Now()}
			g.mu.Unlock()
			snap = selectQuotaSnapshot(out.Snapshots, agentEngineString(agent), provider.AccountKey)
			decision = out.Decision
		} else {
			readErr = err
			g.mu.Lock()
			delete(g.refresh, refreshKey)
			g.mu.Unlock()
			logging.Fail(logger, logging.LevelWarn, "quota-refresh:"+agent.Namespace+"/"+agent.Name, "refresh the provider quota", err,
				logging.Object("Agent", agent.Namespace, agent.Name), logging.Str("accountKey", provider.AccountKey), logging.Action("degraded"),
				logging.Hint("admission continues with the cached snapshot until the quota can be read again"))
		}
	}

	if snap == nil || decision == nil {
		cached, cachedDecision, err := g.cachedSnapshot(ctx, worker, agent, provider.AccountKey)
		if err != nil {
			if readErr == nil {
				readErr = err
			}
			logging.Fail(logger, logging.LevelWarn, "quota-cached-read:"+agent.Namespace+"/"+agent.Name, "read the cached quota snapshot", err,
				logging.Object("Agent", agent.Namespace, agent.Name), logging.Str("accountKey", provider.AccountKey), logging.Action("degraded"),
				logging.Hint("admission continues treating the quota as unreadable"))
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

	now := time.Now()
	dec.Stale = dec.Stale || snapshotIsStale(snap, provider)

	// Empty windows means the engine has no provider quota source to enforce.
	if snap != nil && len(snap.Windows) == 0 {
		dec.Stale, dec.Allowed = false, true
		return dec, nil
	}

	if snap == nil || dec.Stale {
		dec.Unreadable, dec.ReadError = true, readErr
		if dec.Mode == kubeadpv1alpha1.QuotaEnforcementStrict || dec.Mode == kubeadpv1alpha1.QuotaEnforcementWarn {
			dec.WouldDeny, dec.Allowed = true, false
			dec.Held = kind == QuotaKindJob
			dec.Reasons = append(dec.Reasons, quotaUnreadableReason(agent.Name, readErr, snap))
			if recorder != nil {
				recorder.Eventf(agent, nil, corev1.EventTypeWarning, "QuotaUnreadable", string(kind), "%s", "provider quota cannot be read; the start is held until a fresh reading allows it")
			}
		} else {
			dec.Allowed = true
		}
		return dec, nil
	}

	evals, canUse, violations := EvaluateQuota(provider, snap, now)
	dec.CanUsePercent, dec.Snapshot = canUse, snap
	dec.Reasons = append(dec.Reasons, violations...)
	dec.WouldDeny = len(violations) > 0
	dec.Allowed = true
	if dec.WouldDeny {
		switch dec.Mode {
		case kubeadpv1alpha1.QuotaEnforcementStrict:
			dec.Allowed = false
		case kubeadpv1alpha1.QuotaEnforcementWarn:
			if kind == QuotaKindJob {
				dec.Allowed, dec.Held = false, true
			}
		}
	}

	recordQuotaDecision(agent, kind, dec, evals)
	return dec, nil
}

const quotaReadErrorInterval = time.Minute

func recordQuotaReadError(ctx context.Context, c client.Client, agent *kubeadpv1alpha1.Agent, readErr error, now time.Time) {
	if readErr == nil {
		return
	}
	msg := readErr.Error()
	if q := agent.Status.Quota; q != nil && q.LastReadError == msg && q.LastFailedReadAt != nil && now.Sub(q.LastFailedReadAt.Time) < quotaReadErrorInterval {
		return
	}
	updated := agent.DeepCopy()
	if updated.Status.Quota == nil {
		updated.Status.Quota = &kubeadpv1alpha1.QuotaStatus{}
	}
	updated.Status.Quota.LastReadError = msg
	updated.Status.Quota.LastFailedReadAt = &metav1.Time{Time: now}
	if err := c.Status().Patch(ctx, updated, client.MergeFrom(agent)); err != nil && !apierrors.IsNotFound(err) {
		logReconcileFailure(log.FromContext(ctx), err, "record the quota read error", agent, logging.Action("ignored"))
	}
}

func (g *QuotaGate) cachedSnapshot(ctx context.Context, worker *kubeadp.Client, agent *kubeadpv1alpha1.Agent, accountKey string) (*kubeadp.QuotaSnapshot, *kubeadp.QuotaDecision, error) {
	q, err := worker.Quota(ctx, false)
	if err != nil || q == nil {
		return nil, nil, err
	}
	return selectQuotaSnapshot(q.Snapshots, agentEngineString(agent), accountKey), q.Decision, nil
}

func agentEngineString(agent *kubeadpv1alpha1.Agent) string {
	if agent == nil {
		return ""
	}
	if agent.Status.Engine != "" {
		return string(agent.Status.Engine)
	}
	if agent.Spec.Engine != nil {
		return string(*agent.Spec.Engine)
	}
	return ""
}

// selectQuotaSnapshot picks the best matching snapshot: engine+account, account, engine, then first.
func selectQuotaSnapshot(snaps []kubeadp.QuotaSnapshot, engine, accountKey string) *kubeadp.QuotaSnapshot {
	if len(snaps) == 0 {
		return nil
	}
	for _, match := range []func(kubeadp.QuotaSnapshot) bool{
		func(s kubeadp.QuotaSnapshot) bool {
			return engine != "" && accountKey != "" && s.Engine == engine && s.AccountKey == accountKey
		},
		func(s kubeadp.QuotaSnapshot) bool { return accountKey != "" && s.AccountKey == accountKey },
		func(s kubeadp.QuotaSnapshot) bool { return engine != "" && s.Engine == engine },
	} {
		for i := range snaps {
			if match(snaps[i]) {
				s := snaps[i]
				return &s
			}
		}
	}
	s := snaps[0]
	return &s
}

func (g *QuotaGate) refreshDue(_ context.Context, accountKey string, provider *kubeadpv1alpha1.QuotaProvider) bool {
	interval := provider.MinRefreshInterval.Duration
	if interval <= 0 {
		interval = 60 * time.Second
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if prev, ok := g.refresh[accountKey]; ok && time.Since(prev.at) < interval {
		return false
	}
	g.refresh[accountKey] = quotaRefreshState{at: time.Now()}
	return true
}

func (g *QuotaGate) readCause(key string, err error) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if errors.Is(err, kubeadp.ErrRateLimited) {
		if cause := g.cause[key]; cause != nil {
			return cause
		}
		return err
	}
	if err == nil {
		delete(g.cause, key)
	} else {
		g.cause[key] = err
	}
	return err
}

func snapshotIsStale(snap *kubeadp.QuotaSnapshot, provider *kubeadpv1alpha1.QuotaProvider) bool {
	if snap == nil || snap.FetchedAt == "" {
		return true
	}
	now := time.Now()
	return snapshotFetchedStale(snap, quotaStaleAfter(provider), now) || anyWindowResetPassed(snap, now)
}

func quotaStaleAfter(provider *kubeadpv1alpha1.QuotaProvider) time.Duration {
	staleAfter := 6 * time.Hour
	if provider != nil && provider.StaleAfter.Duration > 0 {
		return provider.StaleAfter.Duration
	}
	if provider != nil && provider.MinRefreshInterval.Duration > 0 {
		return min(staleAfter, 3*provider.MinRefreshInterval.Duration)
	}
	return staleAfter
}

func snapshotFetchedStale(snap *kubeadp.QuotaSnapshot, staleAfter time.Duration, now time.Time) bool {
	if snap == nil || snap.FetchedAt == "" {
		return true
	}
	ft, err := time.Parse(time.RFC3339, snap.FetchedAt)
	return err != nil || now.Sub(ft) > staleAfter
}

func anyWindowResetPassed(snap *kubeadp.QuotaSnapshot, now time.Time) bool {
	return snap != nil && slices.ContainsFunc(snap.Windows, func(w kubeadp.QuotaWindow) bool {
		return windowResetPassed(w, now)
	})
}

func windowResetPassed(w kubeadp.QuotaWindow, now time.Time) bool {
	rt := parseTimePtr(w.ResetsAt)
	return rt != nil && now.After(rt.Time)
}

func quotaUnreadableReason(agentName string, readErr error, snap *kubeadp.QuotaSnapshot) string {
	msg := "Provider quota of agent " + agentName + " cannot be read"
	switch {
	case readErr != nil:
		msg += ": " + readErr.Error()
	case snap != nil && snap.FetchedAt != "":
		msg += ": snapshot is stale"
	default:
		msg += ": no reading so far"
	}
	if snap != nil && snap.FetchedAt != "" {
		if ft, err := time.Parse(time.RFC3339, snap.FetchedAt); err == nil {
			msg += ", last reading " + time.Since(ft).Round(time.Second).String() + " old"
		}
	} else if readErr != nil {
		msg += ", no reading so far"
	}
	return msg
}

func recordQuotaDecision(agent *kubeadpv1alpha1.Agent, kind QuotaKind, dec QuotaDecision, evals []QuotaWindowEvaluation) {
	engine := ""
	if agent.Spec.Engine != nil {
		engine = string(*agent.Spec.Engine)
	}
	result := "allowed"
	if dec.Held {
		result = "held"
	} else if dec.WouldDeny {
		result = "denied"
	}
	QuotaDecisionsTotal.WithLabelValues(string(dec.Mode), result).Inc()
	QuotaCanUsePercent.WithLabelValues(agent.Name, string(kind)).Set(float64(dec.CanUsePercent))
	for _, e := range evals {
		QuotaRemainingPercent.WithLabelValues(agent.Name, engine, e.Name, e.Group).Set(float64(e.RemainingPercent))
	}
}

func mirrorQuotaStatus(q *kubeadp.QuotaResponse, provider *kubeadpv1alpha1.QuotaProvider, engine, agentName string, now time.Time) *kubeadpv1alpha1.QuotaStatus {
	if q == nil {
		return nil
	}
	nowMeta := metav1.NewTime(now)
	staleAfter := quotaStaleAfter(provider)
	status := &kubeadpv1alpha1.QuotaStatus{Enforcement: effectiveEnforcement(provider), FetchedAt: &nowMeta}
	if provider != nil {
		if snap := selectQuotaSnapshot(q.Snapshots, engine, provider.AccountKey); snap != nil &&
			!snapshotFetchedStale(snap, staleAfter, now) && !anyWindowResetPassed(snap, now) {
			if evals, _, violations := EvaluateQuota(provider, snap, now); len(violations) > 0 {
				status.Blocked, status.BlockedMessage = true, quotaBlockedMessage(agentName, evals, now)
			}
		}
	}
	if q.Decision != nil {
		status.CanUsePercent = int32(math.Round(q.Decision.CanUsePercent))
		status.LastDecision = &kubeadpv1alpha1.QuotaDecisionStatus{
			Time: nowMeta, Allowed: q.Decision.Allowed, WouldDeny: q.Decision.WouldDeny,
			Reason: strings.Join(q.Decision.Reasons, "; "),
		}
	}
	for _, s := range q.Snapshots {
		tooOld := snapshotFetchedStale(&s, staleAfter, now)
		ss := kubeadpv1alpha1.QuotaSnapshotStatus{
			Engine: s.Engine, AccountKey: s.AccountKey, Provider: s.Provider,
			Source: s.Source, Via: s.Via, Note: s.Note,
			Stale:     tooOld || anyWindowResetPassed(&s, now),
			FetchedAt: nowMeta,
		}
		if ft, err := time.Parse(time.RFC3339, s.FetchedAt); err == nil {
			ss.FetchedAt = metav1.NewTime(ft)
		}
		for _, w := range s.Windows {
			ss.Windows = append(ss.Windows, kubeadpv1alpha1.QuotaWindowStatus{
				Name: kubeadpv1alpha1.QuotaWindowName(w.Name), Group: w.Group,
				UsedPercent: int32(math.Round(w.UsedPercent)), RemainingPercent: int32(math.Round(w.RemainingPercent)),
				ProviderStatus: kubeadpv1alpha1.QuotaProviderStatus(w.ProviderStatus),
				Stale:          tooOld || windowResetPassed(w, now), ResetsAt: parseTimePtr(w.ResetsAt),
			})
		}
		status.Snapshots = append(status.Snapshots, ss)
	}
	return status
}

func workerQuotaFromSnapshots(snaps []kubeadp.QuotaSnapshot, provider *kubeadpv1alpha1.QuotaProvider, now time.Time) []kubeadpv1alpha1.WorkerQuotaStatus {
	var out []kubeadpv1alpha1.WorkerQuotaStatus
	staleAfter := quotaStaleAfter(provider)
	for _, s := range snaps {
		tooOld := snapshotFetchedStale(&s, staleAfter, now)
		for _, w := range s.Windows {
			out = append(out, kubeadpv1alpha1.WorkerQuotaStatus{
				Group: w.Group, Window: w.Name, RemainingPercent: int32(math.Round(w.RemainingPercent)),
				Stale: tooOld || windowResetPassed(w, now), ResetsAt: parseTimePtr(w.ResetsAt),
			})
		}
	}
	return out
}
