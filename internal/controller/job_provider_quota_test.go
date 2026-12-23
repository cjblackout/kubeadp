// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"context"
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
		OnStale:            kubeadpv1alpha1.QuotaOnStaleAllow,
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
	if res.RequeueAfter != heldQuotaRecheckInterval {
		t.Fatalf("expected RequeueAfter=%v, got %v", heldQuotaRecheckInterval, res.RequeueAfter)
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
