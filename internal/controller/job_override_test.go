// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

// TestInitializeJob_WarnOverrideProceeds asserts that the override annotation
// forces a start in Warn mode and is recorded exactly once (event and Agent
// counter) when the start actually happens.
func TestInitializeJob_WarnOverrideProceeds(t *testing.T) {
	ctx := context.Background()
	fw, r, _ := newProviderQuotaJobReconciler(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 5, kubeadp.QuotaProviderStatusAllowed))

	job := &kubeadpv1alpha1.Job{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-job", Namespace: "default"}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}
	job.Annotations = map[string]string{kubeadpv1alpha1.AnnotationQuotaOverride: "true"}
	if err := r.Update(ctx, job); err != nil {
		t.Fatalf("update job: %v", err)
	}

	if _, err := r.initializeJob(ctx, job); err != nil {
		t.Fatalf("initializeJob: %v", err)
	}
	if job.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Fatalf("expected the override to let the job start, got phase %s", job.Status.Phase)
	}
	if job.Status.QuotaOverridePending {
		t.Fatal("the override flag must be consumed by the start")
	}

	agent := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-agent", Namespace: "default"}, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	if agent.Status.Quota == nil || agent.Status.Quota.OverrideCount != 1 {
		t.Fatalf("expected OverrideCount=1 on the Agent, got %+v", agent.Status.Quota)
	}
	_ = fw
}

// TestInitializeJob_OverrideNotCountedWhenQuotaAllows asserts that the
// override annotation is not recorded at all when the quota would not have
// blocked the start.
func TestInitializeJob_OverrideNotCountedWhenQuotaAllows(t *testing.T) {
	ctx := context.Background()
	fw, r, _ := newProviderQuotaJobReconciler(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 50, kubeadp.QuotaProviderStatusAllowed))

	job := &kubeadpv1alpha1.Job{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-job", Namespace: "default"}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}
	job.Annotations = map[string]string{kubeadpv1alpha1.AnnotationQuotaOverride: "true"}
	if err := r.Update(ctx, job); err != nil {
		t.Fatalf("update job: %v", err)
	}

	if _, err := r.initializeJob(ctx, job); err != nil {
		t.Fatalf("initializeJob: %v", err)
	}
	if job.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Fatalf("expected the job to start, got phase %s", job.Status.Phase)
	}

	agent := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-agent", Namespace: "default"}, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	// A nil quota status or a zero counter means the override was not counted.
	if agent.Status.Quota != nil && agent.Status.Quota.OverrideCount != 0 {
		t.Fatalf("expected OverrideCount=0 (the quota would not have blocked), got %+v", agent.Status.Quota)
	}
	_ = fw
}

// TestInitializeJob_OverrideCountedOncePerStart asserts that the override is
// not recorded on every admission pass: several passes that admit the Job
// record nothing until the start happens, and then exactly once.
func TestInitializeJob_OverrideCountedOncePerStart(t *testing.T) {
	ctx := context.Background()
	fw, r, agent := newProviderQuotaJobReconciler(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 5, kubeadp.QuotaProviderStatusAllowed))

	job := &kubeadpv1alpha1.Job{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-job", Namespace: "default"}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}
	job.Annotations = map[string]string{kubeadpv1alpha1.AnnotationQuotaOverride: "true"}
	if err := r.Update(ctx, job); err != nil {
		t.Fatalf("update job: %v", err)
	}

	// Three admission passes (like requeues while the Agent is busy): the
	// quota still blocks, the override admits, but no start has happened.
	for i := 0; i < 3; i++ {
		if _, err := r.admitJobProviderQuota(ctx, job, "test-agent", agent, agent.Spec.Quota.Provider); err != nil {
			t.Fatalf("admitJobProviderQuota: %v", err)
		}
		if !job.Status.QuotaOverridePending {
			t.Fatalf("pass %d: the override flag must be set (the quota blocks)", i)
		}
	}
	counted := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-agent", Namespace: "default"}, counted); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	// A nil quota status or a zero counter means the retry was not counted.
	if counted.Status.Quota != nil && counted.Status.Quota.OverrideCount != 0 {
		t.Fatalf("no start has happened yet, want OverrideCount=0, got %+v", counted.Status.Quota)
	}

	// The actual start records it once.
	if _, err := r.initializeJob(ctx, job); err != nil {
		t.Fatalf("initializeJob: %v", err)
	}
	if job.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Fatalf("expected the override to let the job start, got phase %s", job.Status.Phase)
	}
	agentAfter := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-agent", Namespace: "default"}, agentAfter); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	if agentAfter.Status.Quota == nil || agentAfter.Status.Quota.OverrideCount != 1 {
		t.Fatalf("expected OverrideCount=1 after the start, got %+v", agentAfter.Status.Quota)
	}
	_ = fw
}

// TestInitializeJob_StrictOverrideStillFails asserts that the override
// annotation has no effect in Strict mode and the denial names when the next
// start is possible, not the annotation.
func TestInitializeJob_StrictOverrideStillFails(t *testing.T) {
	ctx := context.Background()
	_, r, _ := newProviderQuotaJobReconciler(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 5, kubeadp.QuotaProviderStatusAllowed))

	agent := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-agent", Namespace: "default"}, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	agent.Spec.Quota.Provider.Enforcement = kubeadpv1alpha1.QuotaEnforcementStrict
	if err := r.Update(ctx, agent); err != nil {
		t.Fatalf("update agent: %v", err)
	}

	job := &kubeadpv1alpha1.Job{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-job", Namespace: "default"}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}
	job.Annotations = map[string]string{kubeadpv1alpha1.AnnotationQuotaOverride: "true"}
	if err := r.Update(ctx, job); err != nil {
		t.Fatalf("update job: %v", err)
	}

	if _, err := r.initializeJob(ctx, job); err != nil {
		t.Fatalf("initializeJob: %v", err)
	}
	if job.Status.Phase != kubeadpv1alpha1.JobPhaseFailed {
		t.Fatalf("expected Strict to fail the job despite the override, got %s", job.Status.Phase)
	}
	cond := findStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeQuotaDenied)
	if cond == nil {
		t.Fatal("expected a QuotaDenied condition")
	}
	if !strings.Contains(cond.Message, "The next start is possible") {
		t.Fatalf("Strict denial should name when the next start is possible, got %q", cond.Message)
	}
	if strings.Contains(cond.Message, "quota-override") {
		t.Fatalf("Strict denial must not name the override annotation, got %q", cond.Message)
	}
	agentAfter := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-agent", Namespace: "default"}, agentAfter); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	if agentAfter.Status.Quota != nil && agentAfter.Status.Quota.OverrideCount != 0 {
		t.Fatalf("Strict must not count the override, got %+v", agentAfter.Status.Quota)
	}
}

// TestAdmitRetry_WarnOverrideAdmits asserts that a retry of a Warn-mode Agent
// is admitted with the override annotation.
func TestAdmitRetry_WarnOverrideAdmits(t *testing.T) {
	ctx := context.Background()
	fw, r, _ := newProviderQuotaJobReconciler(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 5, kubeadp.QuotaProviderStatusAllowed))

	job := &kubeadpv1alpha1.Job{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-job", Namespace: "default"}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}
	job.Annotations = map[string]string{kubeadpv1alpha1.AnnotationQuotaOverride: "true"}

	adm, err := r.admitRetry(ctx, job)
	if err != nil {
		t.Fatalf("admitRetry: %v", err)
	}
	if !adm.ok {
		t.Fatalf("expected the Warn override to admit the retry, got %+v", adm)
	}
	_ = fw
}

// TestAdmitRetry_OverrideFlagOnlyWhenWouldDeny asserts that the retry
// admission flags the override for recording only when the quota would have
// blocked the start, and not when the quota allows it.
func TestAdmitRetry_OverrideFlagOnlyWhenWouldDeny(t *testing.T) {
	ctx := context.Background()

	// Blocking quota: the retry is admitted and the flag is set.
	_, r, _ := newProviderQuotaJobReconciler(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 5, kubeadp.QuotaProviderStatusAllowed))
	job := &kubeadpv1alpha1.Job{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-job", Namespace: "default"}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}
	job.Annotations = map[string]string{kubeadpv1alpha1.AnnotationQuotaOverride: "true"}
	if adm, err := r.admitRetry(ctx, job); err != nil || !adm.ok {
		t.Fatalf("expected the Warn override to admit the retry, got %+v (%v)", adm, err)
	}
	if !job.Status.QuotaOverridePending {
		t.Fatal("the override flag must be set when the quota would have blocked the retry")
	}

	// Allowing quota: the retry is admitted and the flag stays clear.
	_, r2, _ := newProviderQuotaJobReconciler(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 50, kubeadp.QuotaProviderStatusAllowed))
	job2 := &kubeadpv1alpha1.Job{}
	if err := r2.Get(ctx, types.NamespacedName{Name: "test-job", Namespace: "default"}, job2); err != nil {
		t.Fatalf("get job: %v", err)
	}
	job2.Annotations = map[string]string{kubeadpv1alpha1.AnnotationQuotaOverride: "true"}
	if adm, err := r2.admitRetry(ctx, job2); err != nil || !adm.ok {
		t.Fatalf("expected the retry to be admitted, got %+v (%v)", adm, err)
	}
	if job2.Status.QuotaOverridePending {
		t.Fatal("the override flag must stay clear when the quota would not have blocked the retry")
	}
}

// TestAdmitRetry_StrictOverrideDenied asserts that a retry of a Strict-mode
// Agent is denied even with the override annotation, naming when the next
// start is possible.
func TestAdmitRetry_StrictOverrideDenied(t *testing.T) {
	ctx := context.Background()
	_, r, _ := newProviderQuotaJobReconciler(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 5, kubeadp.QuotaProviderStatusAllowed))

	agent := &kubeadpv1alpha1.Agent{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-agent", Namespace: "default"}, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	agent.Spec.Quota.Provider.Enforcement = kubeadpv1alpha1.QuotaEnforcementStrict
	if err := r.Update(ctx, agent); err != nil {
		t.Fatalf("update agent: %v", err)
	}

	job := &kubeadpv1alpha1.Job{}
	if err := r.Get(ctx, types.NamespacedName{Name: "test-job", Namespace: "default"}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}
	job.Annotations = map[string]string{kubeadpv1alpha1.AnnotationQuotaOverride: "true"}

	adm, err := r.admitRetry(ctx, job)
	if err != nil {
		t.Fatalf("admitRetry: %v", err)
	}
	if adm.ok {
		t.Fatal("expected Strict to deny the retry despite the override")
	}
	if !strings.Contains(adm.message, "The next start is possible") {
		t.Fatalf("denied retry should name when the next start is possible, got %q", adm.message)
	}
	if strings.Contains(adm.message, "quota-override") {
		t.Fatalf("denied retry must not name the override annotation, got %q", adm.message)
	}
}

func findStatusCondition(conds []metav1.Condition, condType string) *metav1.Condition {
	for i := range conds {
		if conds[i].Type == condType {
			return &conds[i]
		}
	}
	return nil
}
