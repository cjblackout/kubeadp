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

// heldQuotaRefreshInterval bounds the provider refreshes issued for held
// Jobs: at most one refresh per provider account per interval, no matter how
// many held Jobs or how many Agents share the account. It is a var (not a
// const) so tests can shorten it and the controller can override it via the
// --quota-held-refresh-interval flag (set once, before the controllers run).
var heldQuotaRefreshInterval = 10 * time.Minute

// SetHeldQuotaRefreshInterval overrides the interval between held-Job
// provider refreshes per account. Non-positive values keep the default.
func SetHeldQuotaRefreshInterval(d time.Duration) {
	if d > 0 {
		heldQuotaRefreshInterval = d
	}
}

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
	// Unreadable is set when the provider quota cannot be read at all: there is
	// no snapshot yet, or the newest reading is older than staleAfter.
	Unreadable bool
	// ReadError is the error of the failed provider-quota read that made the
	// quota unreadable.
	ReadError error
	// Snapshot is the provider snapshot the decision was evaluated on, so
	// callers can derive when the next start is possible.
	Snapshot *kubeadp.QuotaSnapshot
}

// quotaRefreshState tracks the last explicit refresh per account key so the
// controller refreshes at most once per minRefreshInterval.
type quotaRefreshState struct {
	at time.Time
}

// QuotaGate evaluates provider quota snapshots before a Job or session is
// admitted. It is a separate type so the Job controller can embed it without
// disturbing the existing rate-limit quota path. It is stateless except for the
// in-memory refresh throttling maps.
type QuotaGate struct {
	mu      sync.Mutex
	refresh map[string]quotaRefreshState
	// heldRefresh tracks the last time a held-Job refresh was issued per
	// provider account key (shared across all Agents and Jobs in the cluster).
	// The mirrored snapshot fetch times provide the restart-safe floor.
	heldRefresh map[string]time.Time
	// cause is the last real reason why a quota could not be read, per
	// agent/account key: a rate-limited read says nothing about it.
	cause map[string]error
	// subm tracks in-flight submission reads so concurrent admission calls
	// for the same Agent and account share one provider refresh, submSnap
	// the last read result per key, submErr the error of the last failed
	// read, and submAt the time of the last submission read so calls within
	// the agent's minRefreshInterval share one reading.
	subm     map[string]*submissionState
	submSnap map[string]*kubeadp.QuotaSnapshot
	submErr  map[string]error
	submAt   map[string]time.Time
	// heldReleased tracks the last time a held Job was released per Agent,
	// so a backlog of held Jobs starts one at a time.
	heldReleased map[string]time.Time
}

// submissionState is the in-flight state of one submission read.
type submissionState struct {
	ch   chan struct{}
	snap *kubeadp.QuotaSnapshot
	err  error
}

// NewQuotaGate returns a QuotaGate ready for use.
func NewQuotaGate() *QuotaGate {
	return &QuotaGate{
		refresh:      make(map[string]quotaRefreshState),
		heldRefresh:  make(map[string]time.Time),
		cause:        make(map[string]error),
		subm:         make(map[string]*submissionState),
		submSnap:     make(map[string]*kubeadp.QuotaSnapshot),
		submErr:      make(map[string]error),
		submAt:       make(map[string]time.Time),
		heldReleased: make(map[string]time.Time),
	}
}

// lastHeldRefresh returns when the provider account was last refreshed for a
// held Job: the later of the in-memory timestamp and floor. floor must be the
// newest mirrored snapshot fetch time among all Agents sharing the account, so
// the "one refresh per interval" bound survives controller restarts.
func (g *QuotaGate) lastHeldRefresh(accountKey string, floor time.Time) time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	if t := g.heldRefresh[accountKey]; t.After(floor) {
		return t
	}
	return floor
}

// rememberHeldRefresh records that a held-Job refresh for the account was
// issued at now (monotonic per account).
func (g *QuotaGate) rememberHeldRefresh(accountKey string, now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if t := g.heldRefresh[accountKey]; !now.After(t) {
		return
	}
	g.heldRefresh[accountKey] = now
}

// mayReleaseHeldJob reports whether a held-Job release is allowed for the
// agent at now, at most one per agent per JobMaxRequeueInterval, so a
// backlog of held Jobs starts one at a time. It records the release when it
// is allowed.
func (g *QuotaGate) mayReleaseHeldJob(agentKey string, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if t, ok := g.heldReleased[agentKey]; ok && now.Sub(t) < JobMaxRequeueInterval {
		return false
	}
	g.heldReleased[agentKey] = now
	return true
}

// SubmissionRead returns a provider quota snapshot read at submission time,
// shared by concurrent and recent calls for the same Agent and account.
//
// It is independent from the start-gate refresh map and the held-Job refresh
// map: admission reads never count against the held-Job refresh bound. The
// fresh reading still reaches held Jobs, because the worker caches it and the
// periodic worker sync mirrors it into Agent status.
//
// Semantics:
//   - dry-run requests never trigger a provider refresh and get no snapshot;
//   - a refresh already in flight for the key is awaited, not re-issued;
//   - a reading taken less than provider.MinRefreshInterval ago is returned
//     as-is, so several submissions share one reading; when a recent read
//     failed and left no fresh in-memory snapshot, the newer of the last
//     good in-memory snapshot and the stored snapshot is returned;
//   - otherwise one provider refresh is issued and its result is shared.
//
// The returned error is the error of the last failed read for the key (nil
// when the reading succeeded or there is none to report); the third return
// value reports whether a snapshot (fresh or shared) is available, false
// means the caller must fall back to the stored snapshot.
func (g *QuotaGate) SubmissionRead(ctx context.Context, worker *kubeadp.Client, agent *kubeadpv1alpha1.Agent, provider *kubeadpv1alpha1.QuotaProvider, stored *kubeadp.QuotaSnapshot, dryRun bool, now time.Time) (*kubeadp.QuotaSnapshot, error, bool) {
	if dryRun {
		return nil, nil, false
	}
	accountKey := provider.AccountKey
	if accountKey == "" {
		accountKey = "default"
	}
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
		snap := g.submSnap[key]
		err := g.submErr[key]
		g.mu.Unlock()
		// A recent failed read leaves the last good in-memory snapshot,
		// which may be older than the stored one: use the newer of the two.
		snap = newerSubmissionSnapshot(snap, stored)
		return snap, err, snap != nil
	}
	s := &submissionState{ch: make(chan struct{})}
	g.subm[key] = s
	g.mu.Unlock()

	defer func() {
		g.mu.Lock()
		delete(g.subm, key)
		g.submAt[key] = now
		if snap := s.snap; snap != nil {
			g.submSnap[key] = snap
		}
		if s.err != nil {
			g.submErr[key] = s.err
		} else {
			delete(g.submErr, key)
		}
		g.mu.Unlock()
		close(s.ch)
	}()

	// The refresh is shared by all concurrent and recent submissions: it must
	// not be cancelled when the first caller goes away, so it runs on a
	// context without cancellation (bounded by the timeout).
	refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), webhookAgentTimeout)
	defer cancel()
	out, err := worker.RefreshQuota(refreshCtx, kubeadp.RefreshQuotaRequest{
		Engine:     engine,
		AccountKey: accountKey,
	})
	if s.err = g.readCause(key, err); s.err != nil {
		return nil, s.err, false
	}
	// The worker may answer with its cached snapshot, which can be older
	// than the stored one: use the newer of the two.
	s.snap = newerSubmissionSnapshot(selectQuotaSnapshot(out.Snapshots, engine, accountKey), stored)
	return s.snap, s.err, s.snap != nil
}

// newerSubmissionSnapshot returns the snapshot with the newer fetch time,
// keeping the first when the second is nil or both are equally fresh.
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
		if windowResetPassed(w, now) {
			// The values describe a finished period.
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

// quotaWindowDisplayName is the user-facing name of a provider window.
func quotaWindowDisplayName(name string) string {
	if name == string(kubeadp.QuotaWindowFiveHour) {
		return "five-hour"
	}
	return name
}

// windowViolationParts names every violation of one violating window (both,
// when the window is below its minimum AND over the weekly pace) and returns
// the earliest time a start is possible again: the later of the window reset
// and the next pace step.
func windowViolationParts(agentName string, e QuotaWindowEvaluation, now time.Time) (parts []string, nextStart time.Time) {
	if e.ProviderStatus == kubeadp.QuotaProviderStatusRejected {
		return []string{fmt.Sprintf("Agent %q is over its %s quota: the provider reports the window exhausted", agentName, quotaWindowDisplayName(e.Name))}, time.Time{}
	}
	if e.Pacing && e.PaceHeadroom == 0 {
		allowed := weeklyAllowedUsed(e.ResetsAt, now)
		msg := fmt.Sprintf("Agent %q is over its weekly pace: %d%% used, %d%% allowed today", agentName, e.UsedPercent, allowed)
		if step := weeklyNextPaceStep(e.ResetsAt, now); !step.IsZero() {
			msg += ", next allowance " + step.UTC().Format(time.RFC3339)
			nextStart = step
		}
		parts = append(parts, msg)
	}
	if e.RemainingPercent < e.MinRemainingPercent {
		msg := fmt.Sprintf("Agent %q is below its %s minimum: %d%% remaining (minimum %d%%)", agentName, quotaWindowDisplayName(e.Name), e.RemainingPercent, e.MinRemainingPercent)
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

// quotaBlockedMessage builds the human-readable "why is a start blocked" text
// for an Agent from the violating windows of an EvaluateQuota result, with the
// current numbers. Every violation of a window is named: a window below its
// minimum AND over the weekly pace names both. It is the single source of the
// message shown on the Agent (status.quota.blockedMessage), at Job admission,
// and in the admission webhook's refusal/warning.
func quotaBlockedMessage(agentName string, evals []QuotaWindowEvaluation, now time.Time) string {
	var parts []string
	for _, e := range evals {
		if !e.Violation {
			continue
		}
		windowParts, _ := windowViolationParts(agentName, e, now)
		parts = append(parts, windowParts...)
	}
	return strings.Join(parts, "; ")
}

// weeklyNextPaceStep returns when the weekly pace allowance next grows: the
// next whole day since the weekly window began. Zero time when the window has
// no known reset time.
func weeklyNextPaceStep(resetsAt *metav1.Time, now time.Time) time.Time {
	if resetsAt == nil {
		return time.Time{}
	}
	windowStart := resetsAt.Time.Add(-7 * 24 * time.Hour)
	days := math.Floor(now.Sub(windowStart).Hours() / 24)
	n := int(days) + 1
	if n < 1 {
		n = 1
	}
	return windowStart.Add(time.Duration(n) * 24 * time.Hour)
}

// violatedWindowTimes computes, from the violating windows of an
// EvaluateQuota result, when a start is possible again:
//
//   - messageTime is the time at which ALL violating windows allow a start
//     (the latest per-window time); it is the zero time when one of the
//     violating windows has no known such time.
//   - refreshTime is the earliest per-window time: a new reading can only
//     improve from that point on, so it is when a refresh makes sense.
func violatedWindowTimes(evals []QuotaWindowEvaluation, now time.Time) (messageTime, refreshTime time.Time) {
	unknown := false
	for _, e := range evals {
		if !e.Violation {
			continue
		}
		t := violatedWindowNextStart(e, now)
		if t.IsZero() {
			unknown = true
			continue
		}
		if messageTime.IsZero() || t.After(messageTime) {
			messageTime = t
		}
		if refreshTime.IsZero() || t.Before(refreshTime) {
			refreshTime = t
		}
	}
	if unknown {
		return time.Time{}, time.Time{}
	}
	return messageTime, refreshTime
}

// violatedWindowNextStart returns when the violating window allows a start
// again: the later of its reset and the next pace step, for a window below
// its minimum and/or over the weekly pace. It is the zero time when that
// moment is unknown (the provider rejects the account, or the window has no
// known reset).
func violatedWindowNextStart(e QuotaWindowEvaluation, now time.Time) time.Time {
	_, nextStart := windowViolationParts("", e, now)
	return nextStart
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
// to the cached snapshot via the worker's GET /quota. When the quota cannot be
// read (no snapshot, or the newest reading is older than staleAfter), the
// start is refused in Strict and Warn alike — Jobs held, not failed — until a
// fresh reading succeeds and allows it; Audit and Off are never blocked.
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
	var readErr error

	// Refresh before deciding: at most once per minRefreshInterval per agent/account key.
	if g.refreshDue(ctx, refreshKey, provider) {
		out, err := worker.RefreshQuota(ctx, kubeadp.RefreshQuotaRequest{Engine: "", AccountKey: accountKey})
		err = g.readCause(refreshKey, err)
		if err == nil && out != nil {
			dec.Refreshed = true
			g.rememberRefresh(refreshKey)
			snap = selectQuotaSnapshot(out.Snapshots, agentEngineString(agent), provider.AccountKey)
			decision = out.Decision
		} else {
			// Failed refresh falls back to the cached snapshot below; release
			// the claim so a later admit in this interval may retry it.
			readErr = err
			g.forgetRefresh(refreshKey)
			logging.Fail(logger, logging.LevelWarn, "quota-refresh:"+agent.Namespace+"/"+agent.Name, "refresh the provider quota", err,
				logging.Object("Agent", agent.Namespace, agent.Name), logging.Str("accountKey", provider.AccountKey), logging.Action("degraded"),
				logging.Hint("admission continues with the cached snapshot until the quota can be read again"))
		}
	}

	// Fetch the cached snapshot when the refresh did not produce one.
	if snap == nil || decision == nil {
		cached, cachedDecision, err := g.cachedSnapshot(ctx, worker, agent, provider.AccountKey)
		if err != nil {
			// A failed read does not fail the admission: it makes the quota
			// unreadable, which is decided below.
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

	// A snapshot without windows means the engine has no provider quota at
	// all: nothing can be violated, so the start proceeds in every mode and
	// the snapshot's age is irrelevant. The Agent's QuotaOK condition reports
	// the missing source.
	if snap != nil && len(snap.Windows) == 0 {
		dec.Stale = false
		dec.Allowed = true
		return dec, nil
	}

	// The provider quota is unreadable when there is no snapshot at all or the
	// newest reading is stale (older than staleAfter, or a window reset has
	// passed). If the quota cannot be read again, something is wrong and no
	// start is possible: in Strict and Warn the start is refused, and Jobs are
	// held (not failed) so they start by themselves once a reading succeeds
	// and allows it. Audit and Off are never blocked.
	if snap == nil || dec.Stale {
		dec.Unreadable = true
		dec.ReadError = readErr
		if dec.Mode == kubeadpv1alpha1.QuotaEnforcementStrict || dec.Mode == kubeadpv1alpha1.QuotaEnforcementWarn {
			dec.WouldDeny = true
			dec.Allowed = false
			if kind == QuotaKindJob {
				dec.Held = true
			}
			dec.Reasons = append(dec.Reasons, quotaUnreadableReason(agent.Name, readErr, snap))
			recordQuotaEvent(recorder, agent, "QuotaUnreadable", string(kind), "provider quota cannot be read; the start is held until a fresh reading allows it")
		} else {
			dec.Allowed = true
		}
		return dec, nil
	}

	evals, canUse, violations := EvaluateQuota(provider, snap, now)
	dec.CanUsePercent = canUse
	dec.Snapshot = snap
	dec.Reasons = append(dec.Reasons, violations...)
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

// quotaReadErrorInterval limits how often the same failure is written again.
const quotaReadErrorInterval = time.Minute

// recordQuotaReadError keeps the reason of a quota that could not be read on
// start in the status of the Agent, where the console shows it. The Agent sync
// reads the cached snapshot only and does not see this failure.
func recordQuotaReadError(ctx context.Context, c client.Client, agent *kubeadpv1alpha1.Agent, readErr error, now time.Time) {
	if readErr == nil {
		return
	}
	message := readErr.Error()
	if q := agent.Status.Quota; q != nil && q.LastReadError == message &&
		q.LastFailedReadAt != nil && now.Sub(q.LastFailedReadAt.Time) < quotaReadErrorInterval {
		return
	}
	updated := agent.DeepCopy()
	if updated.Status.Quota == nil {
		updated.Status.Quota = &kubeadpv1alpha1.QuotaStatus{}
	}
	updated.Status.Quota.LastReadError = message
	updated.Status.Quota.LastFailedReadAt = &metav1.Time{Time: now}
	if err := c.Status().Patch(ctx, updated, client.MergeFrom(agent)); err != nil && !apierrors.IsNotFound(err) {
		logReconcileFailure(log.FromContext(ctx), err, "record the quota read error", agent, logging.Action("ignored"))
	}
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

// agentEngineString is the engine name the provider quota account keys on
// (engine/key). It is the engine the worker actually runs, which the controller
// records in the Agent status (ResolveEffectiveEngine): for an Agent whose
// engine comes from its AgentTemplate, spec.engine is empty.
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
// the recorded refresh timestamps. A caller that receives true claims the key
// for the interval, so concurrent admits fall back to the cached snapshot
// instead of issuing duplicate refreshes.
func (g *QuotaGate) refreshDue(ctx context.Context, accountKey string, provider *kubeadpv1alpha1.QuotaProvider) bool {
	_ = ctx
	interval := provider.MinRefreshInterval.Duration
	if interval <= 0 {
		interval = 60 * time.Second
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	prev, ok := g.refresh[accountKey]
	if ok && time.Since(prev.at) < interval {
		return false
	}
	g.refresh[accountKey] = quotaRefreshState{at: time.Now()}
	return true
}

// rememberRefresh stores the last refresh time per account key.
func (g *QuotaGate) rememberRefresh(accountKey string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.refresh[accountKey] = quotaRefreshState{at: time.Now()}
}

// readCause returns the reason of a failed read. The worker refuses a read that
// follows another one too closely; the reason of the earlier read is returned
// then, when there is one. A successful read forgets it.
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

// forgetRefresh releases a refresh claim after a failed refresh so a later
// admit within the interval may retry it.
func (g *QuotaGate) forgetRefresh(accountKey string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.refresh, accountKey)
}

// snapshotIsStale reports whether the snapshot's fetched_at exceeds staleAfter
// (6 hours by default, or 3x minRefreshInterval when that is shorter) or any
// window's resets_at is in the past.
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
// passed. A snapshot past a window reset is stale regardless of its age.
func anyWindowResetPassed(snap *kubeadp.QuotaSnapshot, now time.Time) bool {
	return snap != nil && slices.ContainsFunc(snap.Windows, func(w kubeadp.QuotaWindow) bool {
		return windowResetPassed(w, now)
	})
}

// windowResetPassed reports whether the usage values of a window describe a
// finished period.
func windowResetPassed(w kubeadp.QuotaWindow, now time.Time) bool {
	resetsAt := parseTimePtr(w.ResetsAt)
	return resetsAt != nil && now.After(resetsAt.Time)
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

// quotaUnreadableReason builds the reason shown when the provider quota cannot
// be read: it names the agent, the error of the last reading (or that the
// snapshot is stale, or that there is no reading so far) and how old the last
// reading is.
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
		if a := snapshotAge(snap); a < time.Duration(1<<62) {
			msg += ", last reading " + a.Round(time.Second).String() + " old"
		}
	} else if readErr != nil {
		msg += ", no reading so far"
	}
	return msg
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
// quota block (used by the Agent sync and the REST handler). It also derives
// the mode-independent blocked fact and message from the Agent's own snapshot
// using the single shared calculation, so a start is blocked in the status
// exactly when a fresh, non-stale snapshot shows a violation now — also when
// only time has passed (the pace grows daily, windows reset).
func mirrorQuotaStatus(q *kubeadp.QuotaResponse, provider *kubeadpv1alpha1.QuotaProvider, engine, agentName string, now time.Time) *kubeadpv1alpha1.QuotaStatus {
	if q == nil {
		return nil
	}
	nowMeta := metav1.NewTime(now)
	status := &kubeadpv1alpha1.QuotaStatus{
		Enforcement: effectiveEnforcement(provider),
		FetchedAt:   &nowMeta,
	}
	if provider != nil {
		if snap := selectQuotaSnapshot(q.Snapshots, engine, provider.AccountKey); snap != nil &&
			!snapshotFetchedStale(snap, quotaStaleAfter(provider), now) && !anyWindowResetPassed(snap, now) {
			if evals, _, violations := EvaluateQuota(provider, snap, now); len(violations) > 0 {
				status.Blocked = true
				status.BlockedMessage = quotaBlockedMessage(agentName, evals, now)
			}
		}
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
		tooOld := snapshotFetchedStale(&s, staleAfter, now)
		ss := kubeadpv1alpha1.QuotaSnapshotStatus{
			Engine:     s.Engine,
			AccountKey: s.AccountKey,
			Provider:   s.Provider,
			Source:     s.Source,
			Via:        s.Via,
			Note:       s.Note,
			Stale:      tooOld || anyWindowResetPassed(&s, now),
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
				Stale:            tooOld || windowResetPassed(w, now),
			}
			if rt := parseTimePtr(w.ResetsAt); rt != nil {
				ws.ResetsAt = rt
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
		tooOld := snapshotFetchedStale(&s, staleAfter, now)
		for _, w := range s.Windows {
			ws := kubeadpv1alpha1.WorkerQuotaStatus{
				Group:            w.Group,
				Window:           w.Name,
				RemainingPercent: int32(math.Round(w.RemainingPercent)),
				Stale:            tooOld || windowResetPassed(w, now),
			}
			if rt := parseTimePtr(w.ResetsAt); rt != nil {
				ws.ResetsAt = rt
			}
			out = append(out, ws)
		}
	}
	return out
}
