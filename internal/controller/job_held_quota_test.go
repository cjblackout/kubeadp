// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"sort"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"k8s.io/utils/clock"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	fakeWorker "github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

// fakeTestClock is a deterministic PassiveClock for held-job simulations.
// It embeds the real clock so the non-time methods behave like production;
// the tests advance the time manually.
type fakeTestClock struct {
	clock.RealClock
	mu  sync.Mutex
	now time.Time
}

func (c *fakeTestClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeTestClock) After(d time.Duration) <-chan time.Time {
	return make(chan time.Time) // never fires; tests advance the clock manually
}

func (c *fakeTestClock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = t
}

// heldQuotaProvider builds the shared-account provider used by the held-job
// simulations (Warn mode, five-hour window with a 10% minimum).
func heldQuotaProvider(staleAfter time.Duration) *kubeadpv1alpha1.QuotaProvider {
	p := quotaGateProvider(kubeadpv1alpha1.QuotaEnforcementWarn)
	p.AccountKey = "shared"
	p.StaleAfter = metav1.Duration{Duration: staleAfter}
	return p
}

// heldSnapshot builds a single five-hour snapshot for the held simulations.
// An empty resetsAt leaves the window active without a known reset time, so
// a held refresh is due only on the per-account interval.
func heldSnapshot(fetchedAt time.Time, remaining float64, resetsAt string) *kubeadp.QuotaSnapshot {
	return &kubeadp.QuotaSnapshot{
		Engine:     "opencode",
		AccountKey: "shared",
		Provider:   "test-provider",
		Source:     "native",
		Via:        "probe",
		FetchedAt:  fetchedAt.Format(time.RFC3339),
		Windows: []kubeadp.QuotaWindow{
			{
				Name:             "five_hour",
				Group:            "openai",
				UsedPercent:      100 - remaining,
				RemainingPercent: remaining,
				ResetsAt:         resetsAt,
				ProviderStatus:   "allowed",
			},
		},
	}
}

type heldFixture struct {
	fw  *fakeWorker.Worker
	cl  client.Client
	r   *JobReconciler
	clk *fakeTestClock
	t0  time.Time
}

// newHeldFixture builds two Agents sharing one provider account and perAgent
// held Jobs per Agent (Warn mode). The worker answers with snap; the mirrored
// agent status carries the same snapshot fetched at mirrorFetchedAt (the
// per-account refresh floor).
func newHeldFixture(t *testing.T, perAgent int, snap *kubeadp.QuotaSnapshot, mirrorFetchedAt time.Time, provider *kubeadpv1alpha1.QuotaProvider) *heldFixture {
	t.Helper()
	f := &heldFixture{t0: time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)}

	f.fw = fakeWorker.New("token-abc")
	t.Cleanup(f.fw.Close)
	f.fw.SetQuotaV2([]kubeadp.QuotaSnapshot{*snap}, &kubeadp.QuotaDecision{Mode: "Warn", Allowed: true, CanUsePercent: snap.Windows[0].RemainingPercent})

	f.clk = &fakeTestClock{now: f.t0}

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add core scheme: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add api scheme: %v", err)
	}

	// The mirrored window mirrors the worker snapshot, reset time included:
	// the held-Job refresh floor and the "no refresh before the next reset"
	// rule both read it.
	mirrorWindow := kubeadpv1alpha1.QuotaWindowStatus{
		Name:             kubeadpv1alpha1.QuotaWindowFiveHour,
		UsedPercent:      int32(100 - snap.Windows[0].RemainingPercent),
		RemainingPercent: int32(snap.Windows[0].RemainingPercent),
		ProviderStatus:   "allowed",
	}
	if snap.Windows[0].ResetsAt != "" {
		if resetAt, err := time.Parse(time.RFC3339, snap.Windows[0].ResetsAt); err == nil {
			mirrorWindow.ResetsAt = &metav1.Time{Time: resetAt}
		}
	}

	objects := []client.Object{}
	for _, name := range []string{"held-agent-a", "held-agent-b"} {
		agent := &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
			Spec: kubeadpv1alpha1.AgentSpec{
				Projects: []kubeadpv1alpha1.ProjectReference{{Name: "default"}},
				Quota:    &kubeadpv1alpha1.QuotaConfig{Provider: provider},
			},
			Status: kubeadpv1alpha1.AgentStatus{
				URL:   f.fw.URL(),
				Ready: true,
				Quota: &kubeadpv1alpha1.QuotaStatus{
					FetchedAt: &metav1.Time{Time: mirrorFetchedAt},
					Snapshots: []kubeadpv1alpha1.QuotaSnapshotStatus{
						{
							Engine:     "opencode",
							AccountKey: "shared",
							FetchedAt:  metav1.Time{Time: mirrorFetchedAt},
							Windows:    []kubeadpv1alpha1.QuotaWindowStatus{mirrorWindow},
						},
					},
				},
			},
		}
		objects = append(objects, agent)
		objects = append(objects, &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName(name), Namespace: "default"},
			Data:       map[string][]byte{KubeadpAPITokenKey: []byte("token-abc")},
		})

		for i := 0; i < perAgent; i++ {
			job := &kubeadpv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					// Distinct UIDs: the held-Job FIFO check skips the Job
					// itself by UID, and the fake client does not assign one.
					UID:       types.UID(name + "-" + fmt.Sprintf("%02d", i)),
					Name:      fmt.Sprintf("held-%s-%02d", name[len("held-agent-"):], i),
					Namespace: "default",
					Labels: map[string]string{
						kubeadpv1alpha1.LabelQuotaWarning: "five_hour",
						AgentLabelKey:                     name,
					},
				},
				Spec: kubeadpv1alpha1.JobSpec{
					AgentRef: &kubeadpv1alpha1.AgentReference{Name: name},
					Project:  "default",
				},
				Status: kubeadpv1alpha1.JobExecutionStatus{
					Phase:    kubeadpv1alpha1.JobPhasePending,
					AgentRef: &kubeadpv1alpha1.AgentReference{Name: name},
					QueuedAt: &metav1.Time{Time: f.t0.Add(time.Duration(i) * 30 * time.Second)},
					Conditions: []metav1.Condition{
						{
							Type:    kubeadpv1alpha1.ConditionTypeQuotaWarning,
							Status:  metav1.ConditionTrue,
							Reason:  kubeadpv1alpha1.ReasonHeldForQuota,
							Message: "held",
						},
					},
				},
			}
			objects = append(objects, job)
		}
	}

	f.cl = fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(objects...).
		WithStatusSubresource(&kubeadpv1alpha1.Agent{}, &kubeadpv1alpha1.Job{}).
		Build()

	f.r = &JobReconciler{
		Client:   f.cl,
		Scheme:   scheme,
		Recorder: events.NewFakeRecorder(1000),
		Gate:     NewQuotaGate(),
		Clock:    f.clk,
	}
	return f
}

// pass reconciles every currently held Job once (in shuffled order, like the
// work queue) at the clock's current time and returns the released Job names.
func (f *heldFixture) pass(t *testing.T) []string {
	t.Helper()
	ctx := context.Background()

	list := &kubeadpv1alpha1.JobList{}
	if err := f.cl.List(ctx, list, client.InNamespace("default")); err != nil {
		t.Fatalf("list jobs: %v", err)
	}
	var held []*kubeadpv1alpha1.Job
	for i := range list.Items {
		if f.isHeld(&list.Items[i]) {
			held = append(held, &list.Items[i])
		}
	}
	order := rand.New(rand.NewSource(int64(len(held)))).Perm(len(held))

	var released []string
	for _, idx := range order {
		job := held[idx]
		if _, err := f.r.reconcileHeldJob(ctx, job); err != nil {
			t.Fatalf("reconcileHeldJob(%s): %v", job.Name, err)
		}
		after := &kubeadpv1alpha1.Job{}
		if err := f.cl.Get(ctx, client.ObjectKeyFromObject(job), after); err != nil {
			t.Fatalf("get job %s: %v", job.Name, err)
		}
		if !f.isHeld(after) {
			released = append(released, after.Name)
		}
	}
	return released
}

func (f *heldFixture) isHeld(job *kubeadpv1alpha1.Job) bool {
	return job.Labels[kubeadpv1alpha1.LabelQuotaWarning] != "" &&
		meta.IsStatusConditionTrue(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeQuotaWarning)
}

// TestHeldJobs_AtMostOneRefreshPerAccountPerInterval simulates 60 minutes
// with 20 held Jobs on two Agents sharing one provider account: at most six
// provider refreshes (one per 10 minutes), none at the very start (the
// mirrored snapshot is fresh at t0) and no release while the snapshot still
// blocks.
func TestHeldJobs_AtMostOneRefreshPerAccountPerInterval(t *testing.T) {
	violating := heldSnapshot(time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC), 5, "")
	f := newHeldFixture(t, 10, violating, time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC), heldQuotaProvider(6*time.Hour))

	var released []string
	for tick := 0; tick <= 6; tick++ { // t0 .. t0+60m in 10-minute steps
		f.clk.Set(f.t0.Add(time.Duration(tick) * 10 * time.Minute))
		released = append(released, f.pass(t)...)
	}

	if got := f.fw.QuotaRefreshCount(); got > 6 {
		t.Fatalf("expected at most 6 provider refreshes in 60 simulated minutes, got %d", got)
	}
	if len(released) != 0 {
		t.Fatalf("expected no release while the snapshot still blocks, got %v", released)
	}
}

// TestHeldJobs_ReleaseOldestFirstOnePerPass asserts that once the stored
// snapshot allows the start, held Jobs start one after another, oldest first,
// at most one per Agent per pass — without any provider refresh.
func TestHeldJobs_ReleaseOldestFirstOnePerPass(t *testing.T) {
	ok := heldSnapshot(time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC), 90, "")
	f := newHeldFixture(t, 3, ok, time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC), heldQuotaProvider(6*time.Hour))

	want := [][]string{
		{"held-a-00", "held-b-00"},
		{"held-a-01", "held-b-01"},
		{"held-a-02", "held-b-02"},
	}
	for i, expected := range want {
		f.clk.Set(f.t0.Add(time.Duration(i) * time.Minute))
		released := f.pass(t)
		sort.Strings(released)
		if len(released) != len(expected) {
			t.Fatalf("pass %d: expected %v released, got %v", i, expected, released)
		}
		for j := range expected {
			if released[j] != expected[j] {
				t.Fatalf("pass %d: expected %v released, got %v (oldest first, one per Agent)", i, expected, released)
			}
		}
	}
	if got := f.fw.QuotaRefreshCount(); got != 0 {
		t.Fatalf("expected no provider refresh once the snapshot allows, got %d", got)
	}
}

// TestHeldJobs_NoRefreshBeforeWindowReset asserts that a held Job does not
// issue a provider refresh before the stored snapshot's own window reset.
func TestHeldJobs_NoRefreshBeforeWindowReset(t *testing.T) {
	f := newHeldFixture(t, 2, heldSnapshot(time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC), 5,
		time.Date(2026, 12, 24, 5, 0, 0, 0, time.UTC).Format(time.RFC3339)), time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC), heldQuotaProvider(6*time.Hour))

	for tick := 0; tick < 3; tick++ {
		f.clk.Set(f.t0.Add(time.Duration(tick) * 10 * time.Minute))
		if released := f.pass(t); len(released) != 0 {
			t.Fatalf("expected no release before the window reset, got %v", released)
		}
	}
	if got := f.fw.QuotaRefreshCount(); got != 0 {
		t.Fatalf("expected no refresh before the window reset, got %d", got)
	}
}

// TestHeldJob_StaleSnapshotStaysHeldWhenRefreshFails asserts that a stale
// stored snapshot does not release the Job when the due refresh cannot be
// issued (worker down): the quota is unreadable and the Job stays held until
// a fresh reading allows the start.
func TestHeldJob_StaleSnapshotStaysHeldWhenRefreshFails(t *testing.T) {
	violating := heldSnapshot(time.Date(2026, 12, 23, 11, 45, 0, 0, time.UTC), 5, "")
	f := newHeldFixture(t, 1, violating, time.Date(2026, 12, 23, 11, 45, 0, 0, time.UTC), heldQuotaProvider(30*time.Second))
	ctx := context.Background()
	job := &kubeadpv1alpha1.Job{}
	if err := f.cl.Get(ctx, client.ObjectKey{Namespace: "default", Name: "held-a-00"}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}

	// Worker down: the due refresh cannot be issued.
	agent := &kubeadpv1alpha1.Agent{}
	if err := f.cl.Get(ctx, client.ObjectKey{Namespace: "default", Name: "held-agent-a"}, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	agent.Status.URL = "http://127.0.0.1:9"
	if err := f.cl.Status().Update(ctx, agent); err != nil {
		t.Fatalf("update agent status: %v", err)
	}

	// The mirrored snapshot (fetched 75 minutes ago) is stale, and the
	// per-account interval has elapsed, so the refresh is due and fails:
	// the quota is unreadable and the Job stays held.
	f.clk.Set(f.t0) // t0 is 75 minutes after the snapshot fetch
	if _, err := f.r.reconcileHeldJob(ctx, job); err != nil {
		t.Fatalf("reconcileHeldJob: %v", err)
	}
	after := &kubeadpv1alpha1.Job{}
	if err := f.cl.Get(ctx, client.ObjectKeyFromObject(job), after); err != nil {
		t.Fatalf("get job: %v", err)
	}
	if !f.isHeld(after) {
		t.Fatalf("expected the stale snapshot with a failed refresh to keep the Job held")
	}
	if got := f.fw.QuotaRefreshCount(); got != 0 {
		t.Fatalf("expected no successful refresh, got %d", got)
	}
}

// TestHeldJob_StaleSnapshotReleasesOnSuccessfulRefresh asserts that a held
// Job with a stale stored snapshot is released as soon as the due refresh
// succeeds with a fresh reading that allows the start.
func TestHeldJob_StaleSnapshotReleasesOnSuccessfulRefresh(t *testing.T) {
	mirrored := time.Date(2026, 12, 23, 11, 45, 0, 0, time.UTC)
	// The worker now answers with a fresh, healthy snapshot (t0 of the fixture).
	healthy := heldSnapshot(time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC), 50, "")
	f := newHeldFixture(t, 1, healthy, mirrored, heldQuotaProvider(30*time.Second))
	ctx := context.Background()
	job := &kubeadpv1alpha1.Job{}
	if err := f.cl.Get(ctx, client.ObjectKey{Namespace: "default", Name: "held-a-00"}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}

	// The mirrored snapshot (fetched 75 minutes ago) is stale and the
	// per-account interval has elapsed: the refresh is due and succeeds with
	// a fresh, healthy reading, so the Job is released.
	f.clk.Set(f.t0) // t0 is 75 minutes after the snapshot fetch
	if _, err := f.r.reconcileHeldJob(ctx, job); err != nil {
		t.Fatalf("reconcileHeldJob: %v", err)
	}
	after := &kubeadpv1alpha1.Job{}
	if err := f.cl.Get(ctx, client.ObjectKeyFromObject(job), after); err != nil {
		t.Fatalf("get job: %v", err)
	}
	if f.isHeld(after) {
		t.Fatalf("expected the successful refresh to release the Job")
	}
	if got := f.fw.QuotaRefreshCount(); got != 1 {
		t.Fatalf("expected one successful refresh, got %d", got)
	}
}

// A quota that was never readable leaves no snapshot on the Agent: the held Job
// asks for a reading itself and starts once the provider answers.
func TestHeldJob_WithoutAnySnapshotReleasesOnSuccessfulRefresh(t *testing.T) {
	healthy := heldSnapshot(time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC), 50, "")
	f := newHeldFixture(t, 1, healthy, time.Date(2026, 12, 23, 11, 45, 0, 0, time.UTC), heldQuotaProvider(30*time.Second))
	ctx := context.Background()
	agents := &kubeadpv1alpha1.AgentList{}
	if err := f.cl.List(ctx, agents); err != nil {
		t.Fatalf("list agents: %v", err)
	}
	for i := range agents.Items {
		agents.Items[i].Status.Quota = nil
		if err := f.cl.Status().Update(ctx, &agents.Items[i]); err != nil {
			t.Fatalf("clear the mirrored quota: %v", err)
		}
	}
	job := &kubeadpv1alpha1.Job{}
	if err := f.cl.Get(ctx, client.ObjectKey{Namespace: "default", Name: "held-a-00"}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}
	f.clk.Set(f.t0)
	if _, err := f.r.reconcileHeldJob(ctx, job); err != nil {
		t.Fatalf("reconcileHeldJob: %v", err)
	}
	if err := f.cl.Get(ctx, client.ObjectKeyFromObject(job), job); err != nil {
		t.Fatalf("get job: %v", err)
	}
	if f.isHeld(job) {
		t.Fatalf("expected the first successful reading to release the Job")
	}
}

// TestHeldJob_KeptHeldBeforeRefreshInterval asserts that a stale violating
// snapshot does not release the Job while the per-account refresh interval
// has not elapsed (the floor comes from the mirrored fetch time).
func TestHeldJob_KeptHeldBeforeRefreshInterval(t *testing.T) {
	mirrored := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC).Add(-40 * time.Second)
	violating := heldSnapshot(mirrored, 5, "")
	f := newHeldFixture(t, 1, violating, mirrored, heldQuotaProvider(30*time.Second))
	ctx := context.Background()

	job := &kubeadpv1alpha1.Job{}
	if err := f.cl.Get(ctx, client.ObjectKey{Namespace: "default", Name: "held-a-00"}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}
	agent := &kubeadpv1alpha1.Agent{}
	if err := f.cl.Get(ctx, client.ObjectKey{Namespace: "default", Name: "held-agent-a"}, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	agent.Status.URL = "http://127.0.0.1:9"
	if err := f.cl.Status().Update(ctx, agent); err != nil {
		t.Fatalf("update agent status: %v", err)
	}

	// 40 seconds after the last mirrored read: the snapshot is stale (30s)
	// but the shared account may not refresh again for 10 minutes.
	f.clk.Set(f.t0)
	if _, err := f.r.reconcileHeldJob(ctx, job); err != nil {
		t.Fatalf("reconcileHeldJob: %v", err)
	}
	after := &kubeadpv1alpha1.Job{}
	if err := f.cl.Get(ctx, client.ObjectKeyFromObject(job), after); err != nil {
		t.Fatalf("get job: %v", err)
	}
	if !f.isHeld(after) {
		t.Fatalf("expected the Job to stay held before the refresh interval elapsed")
	}
	if got := f.fw.QuotaRefreshCount(); got != 0 {
		t.Fatalf("expected no refresh before the interval elapsed, got %d", got)
	}
}

// TestHeldJobs_UnresolvableTemplateRetries checks that a held Job is not
// released just because its Agent's template cannot be resolved right now:
// the template may define the provider quota, so the error must be retried.
func TestHeldJobs_UnresolvableTemplateRetries(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	snap := heldSnapshot(t0, 5, "")
	f := newHeldFixture(t, 1, snap, t0, heldQuotaProvider(time.Hour))
	ctx := context.Background()

	agent := &kubeadpv1alpha1.Agent{}
	if err := f.cl.Get(ctx, types.NamespacedName{Name: "held-agent-a", Namespace: "default"}, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	agent.Spec.Quota = nil
	agent.Spec.TemplateRef = &kubeadpv1alpha1.AgentTemplateReference{Name: "missing"}
	if err := f.cl.Update(ctx, agent); err != nil {
		t.Fatalf("update agent: %v", err)
	}

	job := &kubeadpv1alpha1.Job{}
	if err := f.cl.Get(ctx, types.NamespacedName{Name: "held-a-00", Namespace: "default"}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}
	if _, err := f.r.reconcileHeldJob(ctx, job); err == nil {
		t.Fatal("expected the template resolution error to be returned, got nil")
	}
	after := &kubeadpv1alpha1.Job{}
	if err := f.cl.Get(ctx, types.NamespacedName{Name: "held-a-00", Namespace: "default"}, after); err != nil {
		t.Fatalf("get job after: %v", err)
	}
	if !f.isHeld(after) {
		t.Error("job was released although its provider quota cannot be resolved")
	}
}

// TestHeldJobs_GoneAgentReleases checks that a held Job is released (without
// an error) when its Agent is deleted: nothing can block it anymore.
func TestHeldJobs_GoneAgentReleases(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	snap := heldSnapshot(t0, 5, "")
	f := newHeldFixture(t, 1, snap, t0, heldQuotaProvider(time.Hour))
	ctx := context.Background()

	agent := &kubeadpv1alpha1.Agent{}
	if err := f.cl.Get(ctx, types.NamespacedName{Name: "held-agent-a", Namespace: "default"}, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	if err := f.cl.Delete(ctx, agent); err != nil {
		t.Fatalf("delete agent: %v", err)
	}

	job := &kubeadpv1alpha1.Job{}
	if err := f.cl.Get(ctx, types.NamespacedName{Name: "held-a-00", Namespace: "default"}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}
	if _, err := f.r.reconcileHeldJob(ctx, job); err != nil {
		t.Fatalf("reconcileHeldJob: %v", err)
	}
	after := &kubeadpv1alpha1.Job{}
	if err := f.cl.Get(ctx, types.NamespacedName{Name: "held-a-00", Namespace: "default"}, after); err != nil {
		t.Fatalf("get job after: %v", err)
	}
	if f.isHeld(after) {
		t.Error("job still held after its Agent was deleted")
	}
}

// TestHeldJobs_TemporalAgentReadErrorRetries checks that a held Job is not
// released when the Agent cannot be read for a transient reason: the error is
// returned and retried.
func TestHeldJobs_TemporalAgentReadErrorRetries(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add core scheme: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add api scheme: %v", err)
	}
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "held-agent-a", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Projects: []kubeadpv1alpha1.ProjectReference{{Name: "default"}},
			Quota:    &kubeadpv1alpha1.QuotaConfig{Provider: heldQuotaProvider(time.Hour)},
		},
	}
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "held-a-00",
			Namespace: "default",
			Labels:    map[string]string{kubeadpv1alpha1.LabelQuotaWarning: "five_hour"},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:    kubeadpv1alpha1.JobPhasePending,
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "held-agent-a"},
			Conditions: []metav1.Condition{{
				Type:    kubeadpv1alpha1.ConditionTypeQuotaWarning,
				Status:  metav1.ConditionTrue,
				Reason:  kubeadpv1alpha1.ReasonHeldForQuota,
				Message: "held",
			}},
		},
	}
	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, job).
		WithStatusSubresource(&kubeadpv1alpha1.Agent{}, &kubeadpv1alpha1.Job{}).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if key.Namespace == "default" && key.Name == "held-agent-a" {
					return errors.New("etcdserver: request timed out")
				}
				return c.Get(ctx, key, obj, opts...)
			},
		}).
		Build()
	r := &JobReconciler{Client: cl, Scheme: scheme, Gate: NewQuotaGate(), Clock: &fakeTestClock{now: t0}}
	ctx := context.Background()

	fresh := &kubeadpv1alpha1.Job{}
	if err := cl.Get(ctx, types.NamespacedName{Name: "held-a-00", Namespace: "default"}, fresh); err != nil {
		t.Fatalf("get job: %v", err)
	}
	if _, err := r.reconcileHeldJob(ctx, fresh); err == nil {
		t.Fatal("expected the transient Agent read error to be returned, got nil")
	}
	after := &kubeadpv1alpha1.Job{}
	if err := cl.Get(ctx, types.NamespacedName{Name: "held-a-00", Namespace: "default"}, after); err != nil {
		t.Fatalf("get job after: %v", err)
	}
	if after.Labels[kubeadpv1alpha1.LabelQuotaWarning] == "" ||
		!meta.IsStatusConditionTrue(after.Status.Conditions, kubeadpv1alpha1.ConditionTypeQuotaWarning) {
		t.Error("job was released on a transient Agent read error")
	}
}

// TestHeldJobs_FinishedJobAheadDoesNotBlock checks that a Job which finished
// while still carrying the held label and condition (a stop while held leaves
// both behind) no longer blocks the Jobs behind it in the FIFO order.
func TestHeldJobs_FinishedJobAheadDoesNotBlock(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	// 50% remaining: no violation, so the release path is taken.
	snap := heldSnapshot(t0, 50, "")
	f := newHeldFixture(t, 2, snap, t0, heldQuotaProvider(time.Hour))
	ctx := context.Background()

	first := &kubeadpv1alpha1.Job{}
	if err := f.cl.Get(ctx, types.NamespacedName{Name: "held-a-00", Namespace: "default"}, first); err != nil {
		t.Fatalf("get job: %v", err)
	}
	first.Status.Phase = kubeadpv1alpha1.JobPhaseCompleted
	if err := f.cl.Status().Update(ctx, first); err != nil {
		t.Fatalf("status update: %v", err)
	}

	behind := &kubeadpv1alpha1.Job{}
	if err := f.cl.Get(ctx, types.NamespacedName{Name: "held-a-01", Namespace: "default"}, behind); err != nil {
		t.Fatalf("get job: %v", err)
	}
	if _, err := f.r.reconcileHeldJob(ctx, behind); err != nil {
		t.Fatalf("reconcileHeldJob: %v", err)
	}
	after := &kubeadpv1alpha1.Job{}
	if err := f.cl.Get(ctx, types.NamespacedName{Name: "held-a-01", Namespace: "default"}, after); err != nil {
		t.Fatalf("get job after: %v", err)
	}
	if f.isHeld(after) {
		t.Error("job behind a finished held job is not released")
	}
}

// TestHeldJobs_StoppedJobAheadDoesNotBlock is the stop variant of
// TestHeldJobs_FinishedJobAheadDoesNotBlock: a held Job that was stopped by
// the user never starts through the held path, so it must not hold up the
// queue.
func TestHeldJobs_StoppedJobAheadDoesNotBlock(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	snap := heldSnapshot(t0, 50, "")
	f := newHeldFixture(t, 2, snap, t0, heldQuotaProvider(time.Hour))
	ctx := context.Background()

	first := &kubeadpv1alpha1.Job{}
	if err := f.cl.Get(ctx, types.NamespacedName{Name: "held-a-00", Namespace: "default"}, first); err != nil {
		t.Fatalf("get job: %v", err)
	}
	if first.Annotations == nil {
		first.Annotations = map[string]string{}
	}
	first.Annotations[AnnotationStop] = "true"
	if err := f.cl.Update(ctx, first); err != nil {
		t.Fatalf("update job: %v", err)
	}

	behind := &kubeadpv1alpha1.Job{}
	if err := f.cl.Get(ctx, types.NamespacedName{Name: "held-a-01", Namespace: "default"}, behind); err != nil {
		t.Fatalf("get job: %v", err)
	}
	if _, err := f.r.reconcileHeldJob(ctx, behind); err != nil {
		t.Fatalf("reconcileHeldJob: %v", err)
	}
	after := &kubeadpv1alpha1.Job{}
	if err := f.cl.Get(ctx, types.NamespacedName{Name: "held-a-01", Namespace: "default"}, after); err != nil {
		t.Fatalf("get job after: %v", err)
	}
	if f.isHeld(after) {
		t.Error("job behind a stopped held job is not released")
	}
}

// TestHeldJobs_FloorSkipsUnresolvableTemplates checks that the per-account
// refresh floor neither panics nor counts Agents whose provider quota cannot
// be resolved: one Agent with an unresolvable template and one with a
// template without provider quota must be skipped, leaving the floor set by
// the Agent with its own provider.
func TestHeldJobs_FloorSkipsUnresolvableTemplates(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add core scheme: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add api scheme: %v", err)
	}
	provider := heldQuotaProvider(time.Hour)
	ownerEngine := kubeadpv1alpha1.AgentEngine("opencode")
	owner := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "floor-owner", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Projects: []kubeadpv1alpha1.ProjectReference{{Name: "default"}},
			Quota:    &kubeadpv1alpha1.QuotaConfig{Provider: provider},
			Engine:   &ownerEngine,
		},
		Status: kubeadpv1alpha1.AgentStatus{
			Quota: &kubeadpv1alpha1.QuotaStatus{
				Snapshots: []kubeadpv1alpha1.QuotaSnapshotStatus{{
					Engine:     "opencode",
					AccountKey: "shared",
					FetchedAt:  metav1.Time{Time: t0.Add(time.Hour)},
				}},
			},
		},
	}
	unresolvable := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "floor-broken", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Projects:    []kubeadpv1alpha1.ProjectReference{{Name: "default"}},
			TemplateRef: &kubeadpv1alpha1.AgentTemplateReference{Name: "missing"},
		},
		Status: kubeadpv1alpha1.AgentStatus{
			Quota: &kubeadpv1alpha1.QuotaStatus{
				Snapshots: []kubeadpv1alpha1.QuotaSnapshotStatus{{
					Engine:     "opencode",
					AccountKey: "shared",
					FetchedAt:  metav1.Time{Time: t0.Add(2 * time.Hour)},
				}},
			},
		},
	}
	plain := &kubeadpv1alpha1.AgentTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "plain", Namespace: "default"},
	}
	plainAgent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "floor-plain", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Projects:    []kubeadpv1alpha1.ProjectReference{{Name: "default"}},
			TemplateRef: &kubeadpv1alpha1.AgentTemplateReference{Name: "plain"},
		},
		Status: kubeadpv1alpha1.AgentStatus{
			Quota: &kubeadpv1alpha1.QuotaStatus{
				Snapshots: []kubeadpv1alpha1.QuotaSnapshotStatus{{
					Engine:     "opencode",
					AccountKey: "shared",
					FetchedAt:  metav1.Time{Time: t0.Add(3 * time.Hour)},
				}},
			},
		},
	}
	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(owner, unresolvable, plain, plainAgent).
		Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}

	floor := r.heldAccountRefreshFloor(context.Background(), "opencode", "shared")
	if !floor.Equal(t0.Add(time.Hour)) {
		t.Errorf("floor = %v, want %v (only the Agent with its own provider counts)", floor, t0.Add(time.Hour))
	}
}

// TestHeldJobs_FloorIsPerEngineAndKey checks that the per-account refresh
// floor only counts Agents with the same engine and account key: an Agent on
// a different engine with the same key is a different provider account.
func TestHeldJobs_FloorIsPerEngineAndKey(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add core scheme: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add api scheme: %v", err)
	}
	provider := heldQuotaProvider(time.Hour)
	opencodeEngine := kubeadpv1alpha1.AgentEngine("opencode")
	otherEngine := kubeadpv1alpha1.AgentEngine("claude-code")
	fresh := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "floor-fresh", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Projects: []kubeadpv1alpha1.ProjectReference{{Name: "default"}},
			Quota:    &kubeadpv1alpha1.QuotaConfig{Provider: provider},
			Engine:   &opencodeEngine,
		},
		Status: kubeadpv1alpha1.AgentStatus{
			Quota: &kubeadpv1alpha1.QuotaStatus{
				Snapshots: []kubeadpv1alpha1.QuotaSnapshotStatus{{
					Engine:     "opencode",
					AccountKey: "shared",
					FetchedAt:  metav1.Time{Time: t0.Add(2 * time.Hour)},
				}},
			},
		},
	}
	other := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "floor-other-engine", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Projects: []kubeadpv1alpha1.ProjectReference{{Name: "default"}},
			Quota:    &kubeadpv1alpha1.QuotaConfig{Provider: provider},
			Engine:   &otherEngine,
		},
		Status: kubeadpv1alpha1.AgentStatus{
			Quota: &kubeadpv1alpha1.QuotaStatus{
				Snapshots: []kubeadpv1alpha1.QuotaSnapshotStatus{{
					Engine:     "claude-code",
					AccountKey: "shared",
					FetchedAt:  metav1.Time{Time: t0},
				}},
			},
		},
	}
	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(fresh, other).
		Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}

	// The other engine's fresher reading must not set this account's floor.
	if floor := r.heldAccountRefreshFloor(context.Background(), "claude-code", "shared"); !floor.Equal(t0) {
		t.Errorf("floor for claude-code = %v, want %v", floor, t0)
	}
	if floor := r.heldAccountRefreshFloor(context.Background(), "opencode", "shared"); !floor.Equal(t0.Add(2 * time.Hour)) {
		t.Errorf("floor for opencode = %v, want %v", floor, t0.Add(2*time.Hour))
	}
}

// TestHeldJobs_FailedRefreshCountsAgainstBound simulates 60 minutes with 20
// held Jobs sharing one provider account while the worker answers the
// refresh with an error: at most six provider requests (one per
// heldQuotaRefreshInterval), because a failed attempt counts against the
// bound too.
func TestHeldJobs_FailedRefreshCountsAgainstBound(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	snap := heldSnapshot(t0, 5, "")
	f := newHeldFixture(t, 10, snap, t0, heldQuotaProvider(time.Hour))

	f.fw.InjectFailure("POST /api/v1/quota/refresh", fakeWorker.InjectedFailure{Status: 500, Code: "internal", Message: "boom"})
	for i := 1; i <= 6; i++ {
		f.clk.Set(t0.Add(time.Duration(i) * 10 * time.Minute))
		f.pass(t)
	}
	if got := f.fw.QuotaRefreshCount(); got > 6 {
		t.Errorf("expected at most 6 provider refreshes in 60 minutes with a failing worker, got %d", got)
	}
}

// TestHeldJobs_RefreshKeyIncludesEngine checks that two Agents on different
// engines with the same account key get independent refresh slots: the
// second Agent's held Job issues its own refresh although the first one was
// refreshed in the same minute.
func TestHeldJobs_RefreshKeyIncludesEngine(t *testing.T) {
	t0 := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	snap := heldSnapshot(t0, 5, "")
	f := newHeldFixture(t, 1, snap, t0, heldQuotaProvider(time.Hour))
	ctx := context.Background()

	// The fake worker refuses a second refresh within five seconds, so the
	// second Agent gets its own worker.
	fwB := fakeWorker.New("token-abc")
	t.Cleanup(fwB.Close)
	fwB.SetQuotaV2([]kubeadp.QuotaSnapshot{*snap}, &kubeadp.QuotaDecision{Mode: "Warn", Allowed: true})

	otherEngine := kubeadpv1alpha1.AgentEngine("claude-code")
	agentB := &kubeadpv1alpha1.Agent{}
	if err := f.cl.Get(ctx, types.NamespacedName{Name: "held-agent-b", Namespace: "default"}, agentB); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	agentB.Spec.Engine = &otherEngine
	// The agent controller records the effective engine in the status; the
	// quota account keys on that status engine.
	agentB.Status.Engine = otherEngine
	agentB.Status.URL = fwB.URL()
	agentB.Status.Quota.Snapshots[0].Engine = string(otherEngine)
	// The status update comes first: a plain Update on a status-subresource
	// client keeps the stored status and writes it back onto the object, so
	// it would wipe the in-memory status engine change before it is persisted.
	if err := f.cl.Status().Update(ctx, agentB); err != nil {
		t.Fatalf("status update: %v", err)
	}
	if err := f.cl.Update(ctx, agentB); err != nil {
		t.Fatalf("update agent b: %v", err)
	}

	// Past the mirrored floor, both accounts may refresh.
	f.clk.Set(t0.Add(10 * time.Minute))
	for _, name := range []string{"held-a-00", "held-b-00"} {
		job := &kubeadpv1alpha1.Job{}
		if err := f.cl.Get(ctx, types.NamespacedName{Name: name, Namespace: "default"}, job); err != nil {
			t.Fatalf("get job: %v", err)
		}
		if _, err := f.r.reconcileHeldJob(ctx, job); err != nil {
			t.Fatalf("reconcileHeldJob(%s): %v", name, err)
		}
	}
	if a, b := f.fw.QuotaRefreshCount(), fwB.QuotaRefreshCount(); a != 1 || b != 1 {
		t.Errorf("expected one refresh per engine/account, got %d and %d", a, b)
	}
}
