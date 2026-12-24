// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	fakeWorker "github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

// quotaSnapshotV2 builds a single provider snapshot with the given five-hour
// window parameters.
func quotaSnapshotV2(fetchedAt time.Time, fiveHourRemaining float64, fiveHourStatus kubeadp.QuotaProviderStatus) *kubeadp.QuotaSnapshot {
	return &kubeadp.QuotaSnapshot{
		Engine:     "opencode",
		AccountKey: "default",
		Provider:   "test-provider",
		Source:     "native",
		Via:        "probe",
		FetchedAt:  fetchedAt.Format(time.RFC3339),
		Windows: []kubeadp.QuotaWindow{
			{
				Name:             "five_hour",
				Group:            "openai",
				UsedPercent:      40,
				RemainingPercent: fiveHourRemaining,
				ResetsAt:         time.Now().Add(3 * time.Hour).Format(time.RFC3339),
				ProviderStatus:   fiveHourStatus,
			},
		},
	}
}

// quotaGateProvider builds a QuotaProvider with a single five-hour window.
func quotaGateProvider(enforcement kubeadpv1alpha1.QuotaEnforcement) *kubeadpv1alpha1.QuotaProvider {
	enforcement = effectiveEnforcement(&kubeadpv1alpha1.QuotaProvider{Enforcement: enforcement})
	return &kubeadpv1alpha1.QuotaProvider{
		Enforcement: enforcement,
		Windows: &kubeadpv1alpha1.QuotaWindows{
			FiveHour: &kubeadpv1alpha1.QuotaWindow{MinRemainingPercent: int32Ptr(10)},
		},
		AccountKey:         "default",
		StaleAfter:         metav1.Duration{Duration: 6 * time.Hour},
		MinRefreshInterval: metav1.Duration{Duration: 60 * time.Second},
	}
}

// newProviderQuotaJobReconciler builds the objects + reconciler for provider
// quota e2e tests and returns the fake worker server, reconciler and secrets.
func newProviderQuotaJobReconciler(t *testing.T, snap *kubeadp.QuotaSnapshot) (*fakeWorker.Worker, *JobReconciler, *kubeadpv1alpha1.Agent) {
	t.Helper()
	ctx := context.Background()

	fw := fakeWorker.New("token-abc")
	fw.SetQuotaV2([]kubeadp.QuotaSnapshot{*snap}, &kubeadp.QuotaDecision{
		Mode:          "Warn",
		Allowed:       true,
		WouldDeny:     false,
		CanUsePercent: snap.Windows[0].RemainingPercent,
	})

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add core scheme: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add api scheme: %v", err)
	}

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			Projects: []kubeadpv1alpha1.ProjectReference{{Name: "default"}},
			Quota: &kubeadpv1alpha1.QuotaConfig{
				MaxJobStarts:  int32Ptr(10),
				WindowSeconds: int32Ptr(3600),
				Provider:      quotaGateProvider(kubeadpv1alpha1.QuotaEnforcementWarn),
			},
		},
		Status: kubeadpv1alpha1.AgentStatus{
			URL:   fw.URL(),
			Ready: true,
		},
	}

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("test-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("token-abc")},
	}

	project := &kubeadpv1alpha1.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "default"},
		Spec: kubeadpv1alpha1.ProjectSpec{
			Repos: []kubeadpv1alpha1.ProjectRepo{{
				Name: "default",
				Git:  kubeadpv1alpha1.GitContext{Repository: "https://github.com/o/default.git"},
			}},
		},
	}

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-job",
			Namespace: "default",
			Labels: map[string]string{
				AgentLabelKey: "test-agent",
			},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
			Project:  "default",
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, secret, job, project).
		WithStatusSubresource(agent, job).
		Build()

	r := &JobReconciler{
		Client:   cl,
		Scheme:   scheme,
		Recorder: events.NewFakeRecorder(10),
		Gate:     NewQuotaGate(),
	}
	t.Cleanup(fw.Close)

	// Pre-populate the agent reference so initializeJob can resolve it.
	if err := cl.Get(ctx, types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}
	_ = r
	return fw, r, agent
}

func TestInitializeJob_ProviderQuotaWarnHolds(t *testing.T) {
	ctx := context.Background()
	fw, r, _ := newProviderQuotaJobReconciler(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 5, kubeadp.QuotaProviderStatusAllowed))

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "test-job", Namespace: "default", Labels: map[string]string{}},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
		},
	}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-job", Namespace: "default"}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}

	res, err := r.initializeJob(ctx, job)
	if err != nil {
		t.Fatalf("initializeJob failed: %v", err)
	}
	t.Logf("WARN: res=%+v phase=%s labels=%v conds=%v", res, job.Status.Phase, job.Labels, job.Status.Conditions)
	if res.RequeueAfter != heldQuotaRefreshInterval {
		t.Fatalf("expected RequeueAfter=%v, got %v", heldQuotaRefreshInterval, res.RequeueAfter)
	}

	// Warn: phase Pending, held, QuotaWarning condition, no pod created.
	if job.Status.Phase != kubeadpv1alpha1.JobPhasePending {
		t.Fatalf("expected Pending phase for Warn hold, got %s", job.Status.Phase)
	}
	if job.Labels[kubeadpv1alpha1.LabelQuotaWarning] == "" {
		t.Fatalf("expected quota-warning label to be set, got %q", job.Labels[kubeadpv1alpha1.LabelQuotaWarning])
	}
	if !metaIsStatusConditionTrue(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeQuotaWarning) {
		t.Fatalf("expected QuotaWarning condition True")
	}
	_ = fw
}

func TestInitializeJob_ProviderQuotaStrictDenies(t *testing.T) {
	ctx := context.Background()
	_, r, _ := newProviderQuotaJobReconciler(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 5, kubeadp.QuotaProviderStatusAllowed))

	// Switch Agent to Strict mode and force a violation snapshot.
	agent := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-agent", Namespace: "default"}, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	agent.Spec.Quota.Provider.Enforcement = kubeadpv1alpha1.QuotaEnforcementStrict
	// Set in-memory: the reconciler reads from its Client; update the fake client.
	if err := r.Update(ctx, agent); err != nil {
		t.Fatalf("update agent: %v", err)
	}

	job := &kubeadpv1alpha1.Job{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-job", Namespace: "default"}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}

	res, err := r.initializeJob(ctx, job)
	if err != nil {
		t.Fatalf("initializeJob failed: %v", err)
	}
	if res.Requeue {
		t.Fatalf("expected no requeue for Strict denial")
	}

	if job.Status.Phase != kubeadpv1alpha1.JobPhaseFailed {
		t.Fatalf("expected Failed phase for Strict denial, got %s", job.Status.Phase)
	}
	if !metaIsStatusConditionTrue(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeQuotaDenied) {
		t.Fatalf("expected QuotaDenied condition True")
	}
}

func TestInitializeJob_ProviderQuotaAuditProceeds(t *testing.T) {
	ctx := context.Background()
	fw, r, _ := newProviderQuotaJobReconciler(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 5, kubeadp.QuotaProviderStatusAllowed))

	// Switch Agent to Audit mode (would-deny: 5% remaining < 10% min).
	agent := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-agent", Namespace: "default"}, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	agent.Spec.Quota.Provider.Enforcement = kubeadpv1alpha1.QuotaEnforcementAudit
	if err := r.Update(ctx, agent); err != nil {
		t.Fatalf("update agent: %v", err)
	}

	job := &kubeadpv1alpha1.Job{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-job", Namespace: "default"}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}

	res, err := r.initializeJob(ctx, job)
	if err != nil {
		t.Fatalf("initializeJob failed: %v", err)
	}
	_ = res

	// Audit: proceeded (Running), annotation stamped, no hold — the Job is
	// scheduled anyway.
	if job.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Fatalf("expected Running phase for Audit, got %s", job.Status.Phase)
	}
	if job.Annotations[kubeadpv1alpha1.AnnotationQuotaAudit] == "" {
		t.Fatalf("expected quota-audit annotation to be stamped")
	}
	if job.Labels[kubeadpv1alpha1.LabelQuotaWarning] != "" {
		t.Fatalf("expected no quota-warning label in Audit mode")
	}
	_ = fw
}

// TestCheckAgentQuotaProviderOnlyIsNoOp asserts that a provider-only quota
// (no maxJobStarts/windowSeconds pair) is admitted by checkAgentQuota even when
// the Agent has a full start history, and that it must not be treated as a
// start-rate limit.
func TestCheckAgentQuotaProviderOnlyIsNoOp(t *testing.T) {
	ctx := context.Background()
	agent := &kubeadpv1alpha1.Agent{
		Status: kubeadpv1alpha1.AgentStatus{
			JobStartHistory: []kubeadpv1alpha1.JobStartRecord{
				{JobName: "a", JobNamespace: "ns", StartTime: metav1.Now()},
				{JobName: "b", JobNamespace: "ns", StartTime: metav1.Now()},
			},
		},
	}
	quota := &kubeadpv1alpha1.QuotaConfig{
		Provider: quotaGateProvider(kubeadpv1alpha1.QuotaEnforcementWarn),
	}

	r := &JobReconciler{}
	has, delay, err := r.checkAgentQuota(ctx, agent, quota)
	if err != nil {
		t.Fatalf("checkAgentQuota: %v", err)
	}
	if !has {
		t.Fatal("provider-only quota must not rate-limit job starts")
	}
	if delay != 0 {
		t.Fatalf("expected no requeue delay for provider-only quota, got %v", delay)
	}
}

// TestRecordJobStartProviderOnlyIsNoOp asserts that a provider-only quota
// records no start history (the sliding-window history only exists when both
// maxJobStarts and windowSeconds are configured).
func TestRecordJobStartProviderOnlyIsNoOp(t *testing.T) {
	ctx := context.Background()
	agent := &kubeadpv1alpha1.Agent{}
	job := &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "ns"}}
	quota := &kubeadpv1alpha1.QuotaConfig{
		Provider: quotaGateProvider(kubeadpv1alpha1.QuotaEnforcementWarn),
	}

	scheme := runtime.NewScheme()
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add scheme: %v", err)
	}
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent).
		WithStatusSubresource(agent).
		Build()
	r := &JobReconciler{Client: c, Scheme: scheme}

	if err := r.recordJobStart(ctx, agent, job, quota); err != nil {
		t.Fatalf("recordJobStart: %v", err)
	}
	var updated kubeadpv1alpha1.Agent
	if err := c.Get(ctx, types.NamespacedName{Name: agent.Name, Namespace: agent.Namespace}, &updated); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	if len(updated.Status.JobStartHistory) != 0 {
		t.Fatalf("provider-only quota must record no start history, got %+v", updated.Status.JobStartHistory)
	}
}

// metaIsStatusConditionTrue is a tiny helper to avoid importing metav1 twice.
func metaIsStatusConditionTrue(conds []metav1.Condition, t string) bool {
	for _, c := range conds {
		if c.Type == t {
			return c.Status == metav1.ConditionTrue
		}
	}
	return false
}

// TestNextStartSuffix_ViolatedWindowsOnly checks that the "next start" text
// names the time at which all VIOLATING windows allow a start: with the
// weekly pace exhausted and a healthy five-hour window, it must name the next
// pace step, not the five-hour reset.
func TestNextStartSuffix_ViolatedWindowsOnly(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	// Weekly window: it began 12 hours ago (resets_at is 6.5 days away), so
	// the pace allows 14% (1/7 day) while 20% is used: the pace is violated
	// and the next pace step is in 12 hours.
	// Five-hour window: healthy (50% remaining), reset in 1 hour.
	snap := &kubeadp.QuotaSnapshot{
		Engine:     "opencode",
		AccountKey: "default",
		Provider:   "test-provider",
		FetchedAt:  now.Format(time.RFC3339),
		Windows: []kubeadp.QuotaWindow{
			{Name: "weekly", UsedPercent: 20, RemainingPercent: 80, ResetsAt: now.Add(6*24*time.Hour + 12*time.Hour).Format(time.RFC3339), ProviderStatus: "allowed"},
			{Name: "five_hour", UsedPercent: 50, RemainingPercent: 50, ResetsAt: now.Add(1 * time.Hour).Format(time.RFC3339), ProviderStatus: "allowed"},
		},
	}
	provider := quotaGateProvider(kubeadpv1alpha1.QuotaEnforcementStrict)
	provider.Windows.Weekly = &kubeadpv1alpha1.QuotaWindow{Pacing: true}

	evals, _, violations := EvaluateQuota(provider, snap, now)
	if len(violations) != 1 {
		t.Fatalf("expected exactly one violation (the weekly pace), got %v", violations)
	}

	want := now.Add(12 * time.Hour).UTC().Format(time.RFC3339)
	unrelated := now.Add(1 * time.Hour).UTC().Format(time.RFC3339)
	suffix := nextStartSuffix(provider, snap, now)
	if !strings.Contains(suffix, want) {
		t.Errorf("suffix %q does not name the next pace step %s", suffix, want)
	}
	if strings.Contains(suffix, unrelated) {
		t.Errorf("suffix %q names the unrelated five-hour reset %s", suffix, unrelated)
	}

	if message, refresh := violatedWindowTimes(evals, now); !message.Equal(now.Add(12*time.Hour)) || !refresh.Equal(now.Add(12*time.Hour)) {
		t.Errorf("violatedWindowTimes = (%v, %v), want (%v, %v)", message, refresh, now.Add(12*time.Hour), now.Add(12*time.Hour))
	}
}

// TestViolatedWindowTimes_AllViolatedWindows checks the two directions at
// once: the message names the latest time of the violated windows (both must
// allow a start), the refresh is scheduled at the earliest one (a new reading
// can improve from there).
func TestViolatedWindowTimes_AllViolatedWindows(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	snap := &kubeadp.QuotaSnapshot{
		Engine:     "opencode",
		AccountKey: "default",
		Provider:   "test-provider",
		FetchedAt:  now.Format(time.RFC3339),
		Windows: []kubeadp.QuotaWindow{
			// Below its 10% minimum, reset in 5 hours.
			{Name: "five_hour", UsedPercent: 96, RemainingPercent: 4, ResetsAt: now.Add(5 * time.Hour).Format(time.RFC3339), ProviderStatus: "allowed"},
			// Pace exhausted, next pace step in 12 hours.
			{Name: "weekly", UsedPercent: 20, RemainingPercent: 80, ResetsAt: now.Add(6*24*time.Hour + 12*time.Hour).Format(time.RFC3339), ProviderStatus: "allowed"},
		},
	}
	provider := quotaGateProvider(kubeadpv1alpha1.QuotaEnforcementStrict)
	provider.Windows.Weekly = &kubeadpv1alpha1.QuotaWindow{Pacing: true}

	evals, _, violations := EvaluateQuota(provider, snap, now)
	if len(violations) != 2 {
		t.Fatalf("expected two violations, got %v", violations)
	}
	message, refresh := violatedWindowTimes(evals, now)
	if !message.Equal(now.Add(12 * time.Hour)) {
		t.Errorf("messageTime = %v, want %v (the latest violated window)", message, now.Add(12*time.Hour))
	}
	if !refresh.Equal(now.Add(5 * time.Hour)) {
		t.Errorf("refreshTime = %v, want %v (the earliest violated window)", refresh, now.Add(5*time.Hour))
	}
}

// TestSubmissionRead_PrefersNewerStoredAfterFailedRead checks that a
// submission read within the shared window returns the newer of the last
// good in-memory snapshot and the stored snapshot: after a failed read, the
// stored snapshot (mirrored by a later worker sync) wins when it is newer,
// and the in-memory one wins when it is.
func TestSubmissionRead_PrefersNewerStoredAfterFailedRead(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	fw := fakeWorker.New("token-abc")
	t.Cleanup(fw.Close)

	fresh := *quotaSnapshotV2(t0, 50, kubeadp.QuotaProviderStatusAllowed)
	fw.SetQuotaV2([]kubeadp.QuotaSnapshot{fresh}, nil)

	worker, err := kubeadp.New(fw.URL(), "token-abc")
	if err != nil {
		t.Fatalf("new client: %v", err)
	}
	agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"}}
	provider := quotaGateProvider(kubeadpv1alpha1.QuotaEnforcementWarn)
	g := NewQuotaGate()
	ctx := context.Background()

	// A successful read fills the in-memory shared window.
	snap, rerr, ok := g.SubmissionRead(ctx, worker, agent, provider, nil, false, t0)
	if !ok || rerr != nil || snap.FetchedAt != fresh.FetchedAt {
		t.Fatalf("first read: got (%v, %v, %v), want the fresh snapshot", snap, rerr, ok)
	}

	// The mirror is now newer (a periodic worker sync ran), then the worker
	// stops answering the refresh.
	stored := *quotaSnapshotV2(t0.Add(30*time.Second), 50, kubeadp.QuotaProviderStatusAllowed)
	fw.InjectFailure("POST /api/v1/quota/refresh", fakeWorker.InjectedFailure{Status: 500, Code: "internal", Message: "boom"})

	// Past the interval, the read is issued and fails: the read error is
	// reported so the caller can name it.
	if snap, rerr, ok := g.SubmissionRead(ctx, worker, agent, provider, &stored, false, t0.Add(70*time.Second)); ok || rerr == nil {
		t.Fatalf("expected the failed read to report no snapshot and an error, got (%v, %v, %v)", snap, rerr, ok)
	}

	// The next submission within the interval gets the newer stored
	// snapshot, not the older in-memory one.
	snap, _, ok = g.SubmissionRead(ctx, worker, agent, provider, &stored, false, t0.Add(80*time.Second))
	if !ok {
		t.Fatal("expected a shared snapshot")
	}
	if snap.FetchedAt != stored.FetchedAt {
		t.Fatalf("shared snapshot fetched at %s, want the newer stored one at %s", snap.FetchedAt, stored.FetchedAt)
	}

	// When the stored one is older, the in-memory one wins.
	older := *quotaSnapshotV2(t0.Add(-10*time.Second), 50, kubeadp.QuotaProviderStatusAllowed)
	snap, _, ok = g.SubmissionRead(ctx, worker, agent, provider, &older, false, t0.Add(90*time.Second))
	if !ok || snap.FetchedAt != fresh.FetchedAt {
		t.Fatalf("shared snapshot = %v, want the newer in-memory one", snap)
	}
}

// TestNextStartSuffix_UnknownWhenProviderRejected checks that a rejected
// provider (no known lift time) yields the generic "once the quota allows
// again" text.
func TestNextStartSuffix_UnknownWhenProviderRejected(t *testing.T) {
	now := time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)
	snap := &kubeadp.QuotaSnapshot{
		Engine:     "opencode",
		AccountKey: "default",
		Provider:   "test-provider",
		FetchedAt:  now.Format(time.RFC3339),
		Windows: []kubeadp.QuotaWindow{
			{Name: "five_hour", UsedPercent: 100, RemainingPercent: 0, ResetsAt: now.Add(2 * time.Hour).Format(time.RFC3339), ProviderStatus: "rejected"},
		},
	}
	provider := quotaGateProvider(kubeadpv1alpha1.QuotaEnforcementStrict)

	suffix := nextStartSuffix(provider, snap, now)
	if !strings.Contains(suffix, "once the quota allows again") {
		t.Errorf("suffix = %q, want the generic wording", suffix)
	}
}

// quotaCondition finds the QuotaWarning condition of a Job.
func quotaCondition(conds []metav1.Condition) *metav1.Condition {
	for i := range conds {
		if conds[i].Type == string(kubeadpv1alpha1.ConditionTypeQuotaWarning) {
			return &conds[i]
		}
	}
	return nil
}

// TestInitializeJob_ProviderQuotaUnreadableHoldsInStrictAndWarn asserts that
// an unreadable provider quota (the worker does not answer) holds the Job in
// both Warn and Strict mode — it is not failed and not admitted — with the
// quota-unreadable label and reason.
func TestInitializeJob_ProviderQuotaUnreadableHoldsInStrictAndWarn(t *testing.T) {
	ctx := context.Background()

	for _, enforcement := range []kubeadpv1alpha1.QuotaEnforcement{
		kubeadpv1alpha1.QuotaEnforcementWarn,
		kubeadpv1alpha1.QuotaEnforcementStrict,
	} {
		t.Run(string(enforcement), func(t *testing.T) {
			_, r, agent := newProviderQuotaJobReconciler(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 50, kubeadp.QuotaProviderStatusAllowed))

			agent = &kubeadpv1alpha1.Agent{}
			if err := r.Get(ctx, types.NamespacedName{Name: "test-agent", Namespace: "default"}, agent); err != nil {
				t.Fatalf("get agent: %v", err)
			}
			agent.Spec.Quota.Provider.Enforcement = enforcement
			agent.Status.URL = "http://127.0.0.1:9" // closed port: no reading possible
			if err := r.Update(ctx, agent); err != nil {
				t.Fatalf("update agent: %v", err)
			}
			agent.Status.URL = "http://127.0.0.1:9"
			if err := r.Status().Update(ctx, agent); err != nil {
				t.Fatalf("update agent status: %v", err)
			}

			job := &kubeadpv1alpha1.Job{}
			if err := r.Get(ctx, types.NamespacedName{Name: "test-job", Namespace: "default"}, job); err != nil {
				t.Fatalf("get job: %v", err)
			}

			res, err := r.initializeJob(ctx, job)
			if err != nil {
				t.Fatalf("initializeJob failed: %v", err)
			}
			if res.RequeueAfter != heldQuotaRefreshInterval {
				t.Fatalf("expected RequeueAfter=%v, got %v", heldQuotaRefreshInterval, res.RequeueAfter)
			}

			// Held (not failed, not admitted) in both modes.
			if job.Status.Phase != kubeadpv1alpha1.JobPhasePending {
				t.Fatalf("expected Pending (held) phase for unreadable quota in %s, got %s", enforcement, job.Status.Phase)
			}
			if job.Labels[kubeadpv1alpha1.LabelQuotaWarning] != kubeadpv1alpha1.LabelQuotaWarningUnreadable {
				t.Fatalf("expected the quota-unreadable label, got %q", job.Labels[kubeadpv1alpha1.LabelQuotaWarning])
			}
			cond := quotaCondition(job.Status.Conditions)
			if cond == nil || cond.Reason != string(kubeadpv1alpha1.ReasonQuotaUnreadable) {
				t.Fatalf("expected a QuotaWarning condition with reason %s, got %+v", kubeadpv1alpha1.ReasonQuotaUnreadable, cond)
			}
			if !strings.Contains(cond.Message, "cannot be read") {
				t.Fatalf("condition message should say the quota cannot be read, got %q", cond.Message)
			}
			// The override annotation is offered in Warn mode only.
			if (enforcement == kubeadpv1alpha1.QuotaEnforcementWarn) != strings.Contains(cond.Message, "quota-override") {
				t.Fatalf("override annotation should be named in Warn mode only, got %q", cond.Message)
			}
		})
	}
}

// TestInitializeJob_ProviderQuotaSignedOutHolds asserts that a signed-out
// worker (401 on every quota read) holds the Job and the condition names the
// read error.
func TestInitializeJob_ProviderQuotaSignedOutHolds(t *testing.T) {
	ctx := context.Background()
	fw, r, _ := newProviderQuotaJobReconciler(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 50, kubeadp.QuotaProviderStatusAllowed))

	fw.InjectFailure("POST /api/v1/quota/refresh", fakeWorker.InjectedFailure{Status: 401, Code: "unauthorized", Message: "signed out"})
	fw.InjectFailure("GET /api/v1/quota", fakeWorker.InjectedFailure{Status: 401, Code: "unauthorized", Message: "signed out"})

	job := &kubeadpv1alpha1.Job{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-job", Namespace: "default"}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}

	res, err := r.initializeJob(ctx, job)
	if err != nil {
		t.Fatalf("initializeJob failed: %v", err)
	}
	if res.RequeueAfter != heldQuotaRefreshInterval {
		t.Fatalf("expected RequeueAfter=%v, got %v", heldQuotaRefreshInterval, res.RequeueAfter)
	}
	if job.Status.Phase != kubeadpv1alpha1.JobPhasePending {
		t.Fatalf("expected Pending (held) phase, got %s", job.Status.Phase)
	}
	cond := quotaCondition(job.Status.Conditions)
	if cond == nil || cond.Reason != string(kubeadpv1alpha1.ReasonQuotaUnreadable) {
		t.Fatalf("expected a QuotaWarning condition with reason %s, got %+v", kubeadpv1alpha1.ReasonQuotaUnreadable, cond)
	}
	if !strings.Contains(cond.Message, "cannot be read") {
		t.Fatalf("condition message should say the quota cannot be read, got %q", cond.Message)
	}
	if !strings.Contains(cond.Message, "signed out") {
		t.Fatalf("condition message should name the read error, got %q", cond.Message)
	}
}

// TestInitializeJob_ProviderQuotaOverrideWarnStartsUnreadable asserts that the
// override annotation starts an unreadable-quota Job in Warn mode and records
// the override.
func TestInitializeJob_ProviderQuotaOverrideWarnStartsUnreadable(t *testing.T) {
	ctx := context.Background()
	fw, r, _ := newProviderQuotaJobReconciler(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 50, kubeadp.QuotaProviderStatusAllowed))

	// The quota is unreadable (both quota endpoints answer with an error) while
	// the worker stays reachable for the start itself.
	fw.InjectFailure("POST /api/v1/quota/refresh", fakeWorker.InjectedFailure{Status: 500, Code: "internal", Message: "boom"})
	fw.InjectFailure("GET /api/v1/quota", fakeWorker.InjectedFailure{Status: 500, Code: "internal", Message: "boom"})

	job := &kubeadpv1alpha1.Job{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-job", Namespace: "default"}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}
	job.Annotations = map[string]string{kubeadpv1alpha1.AnnotationQuotaOverride: "true"}
	if err := r.Update(ctx, job); err != nil {
		t.Fatalf("update job: %v", err)
	}

	if _, err := r.initializeJob(ctx, job); err != nil {
		t.Fatalf("initializeJob failed: %v", err)
	}
	if job.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Fatalf("expected the Warn override to start the Job, got %s", job.Status.Phase)
	}
	agent := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-agent", Namespace: "default"}, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	if agent.Status.Quota == nil || agent.Status.Quota.OverrideCount != 1 {
		t.Fatalf("expected the override to be counted once at the start, got %+v", agent.Status.Quota)
	}
	if job.Labels[kubeadpv1alpha1.LabelQuotaWarning] != "" {
		t.Fatalf("expected no hold label for the overridden Job, got %q", job.Labels[kubeadpv1alpha1.LabelQuotaWarning])
	}
}

// TestInitializeJob_ProviderQuotaOverrideStrictStaysHeld asserts that the
// override annotation has no effect in Strict mode: an unreadable quota still
// holds the Job.
func TestInitializeJob_ProviderQuotaOverrideStrictStaysHeld(t *testing.T) {
	ctx := context.Background()
	fw, r, _ := newProviderQuotaJobReconciler(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 50, kubeadp.QuotaProviderStatusAllowed))

	agent := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-agent", Namespace: "default"}, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	agent.Spec.Quota.Provider.Enforcement = kubeadpv1alpha1.QuotaEnforcementStrict
	if err := r.Update(ctx, agent); err != nil {
		t.Fatalf("update agent: %v", err)
	}
	// The quota is unreadable while the worker stays reachable.
	fw.InjectFailure("POST /api/v1/quota/refresh", fakeWorker.InjectedFailure{Status: 500, Code: "internal", Message: "boom"})
	fw.InjectFailure("GET /api/v1/quota", fakeWorker.InjectedFailure{Status: 500, Code: "internal", Message: "boom"})

	job := &kubeadpv1alpha1.Job{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-job", Namespace: "default"}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}
	job.Annotations = map[string]string{kubeadpv1alpha1.AnnotationQuotaOverride: "true"}
	if err := r.Update(ctx, job); err != nil {
		t.Fatalf("update job: %v", err)
	}

	res, err := r.initializeJob(ctx, job)
	if err != nil {
		t.Fatalf("initializeJob failed: %v", err)
	}
	if res.RequeueAfter != heldQuotaRefreshInterval {
		t.Fatalf("expected the Strict override to stay held (RequeueAfter=%v), got %v", heldQuotaRefreshInterval, res.RequeueAfter)
	}
	if job.Status.Phase != kubeadpv1alpha1.JobPhasePending {
		t.Fatalf("expected Pending (held) phase, got %s", job.Status.Phase)
	}
	if job.Labels[kubeadpv1alpha1.LabelQuotaWarning] != kubeadpv1alpha1.LabelQuotaWarningUnreadable {
		t.Fatalf("expected the quota-unreadable label, got %q", job.Labels[kubeadpv1alpha1.LabelQuotaWarning])
	}
}

// TestSubmissionRead_SurvivesCallerCancellation: the refresh is shared by all
// concurrent submissions, so it must not run on the first caller's context:
// a caller whose context is already gone still obtains the snapshot for the
// others.
func TestSubmissionRead_SurvivesCallerCancellation(t *testing.T) {
	fw, r, agent := newProviderQuotaJobReconciler(t, quotaSnapshotV2(time.Now(), 50, kubeadp.QuotaProviderStatusAllowed))
	defer fw.Close()
	worker, err := buildWorkerClientForAgent(context.Background(), r.Client, agent)
	if err != nil {
		t.Fatalf("buildWorkerClientForAgent: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // the first caller is already gone
	snap, rerr, ok := r.Gate.SubmissionRead(ctx, worker, agent, agent.Spec.Quota.Provider, nil, false, time.Now())
	if !ok || snap == nil || rerr != nil {
		t.Fatalf("the shared refresh must survive the first caller's cancellation (snap=%v err=%v ok=%v)", snap, rerr, ok)
	}
}
