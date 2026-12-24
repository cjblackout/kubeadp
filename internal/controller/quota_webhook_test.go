// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	admissionv1 "k8s.io/api/admission/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	cradmission "sigs.k8s.io/controller-runtime/pkg/webhook/admission"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	fakeWorker "github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

// newWebhookTest builds a JobQuotaWebhook backed by a fake client (Agent +
// its API secret) and a fake worker that answers quota refreshes with the
// given snapshot.
func newWebhookTest(t *testing.T, snap *kubeadp.QuotaSnapshot, enforcement kubeadpv1alpha1.QuotaEnforcement) (*fakeWorker.Worker, *JobQuotaWebhook) {
	t.Helper()

	fw := fakeWorker.New("token-abc")
	fw.SetQuotaV2([]kubeadp.QuotaSnapshot{*snap}, &kubeadp.QuotaDecision{
		Mode:          "Warn",
		Allowed:       true,
		WouldDeny:     false,
		CanUsePercent: snap.Windows[0].RemainingPercent,
	})

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add core scheme: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add api scheme: %v", err)
	}

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "wh-agent", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Projects: []kubeadpv1alpha1.ProjectReference{{Name: "default"}},
			Quota:    &kubeadpv1alpha1.QuotaConfig{Provider: quotaGateProvider(enforcement)},
		},
		Status: kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("wh-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("token-abc")},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, secret).
		WithStatusSubresource(agent).
		Build()

	t.Cleanup(fw.Close)
	return fw, &JobQuotaWebhook{Client: cl, Gate: NewQuotaGate()}
}

// webhookCreateRequest wraps the Job into a CREATE admission request.
func webhookCreateRequest(t *testing.T, job *kubeadpv1alpha1.Job) cradmission.Request {
	t.Helper()
	return cradmission.Request{
		AdmissionRequest: admissionv1.AdmissionRequest{
			Operation: admissionv1.Create,
			Object:    runtime.RawExtension{Object: job},
		},
	}
}

// storedQuotaStatus builds the mirrored quota status used as the webhook's
// stored-snapshot fallback.
func storedQuotaStatus(remaining int32, fetchedAt, resetsAt time.Time) *kubeadpv1alpha1.QuotaStatus {
	return &kubeadpv1alpha1.QuotaStatus{
		FetchedAt: &metav1.Time{Time: fetchedAt},
		Snapshots: []kubeadpv1alpha1.QuotaSnapshotStatus{
			{
				Engine:     "opencode",
				AccountKey: "default",
				FetchedAt:  metav1.Time{Time: fetchedAt},
				Windows: []kubeadpv1alpha1.QuotaWindowStatus{
					{
						Name:             kubeadpv1alpha1.QuotaWindowFiveHour,
						UsedPercent:      95,
						RemainingPercent: remaining,
						ResetsAt:         &metav1.Time{Time: resetsAt},
						ProviderStatus:   "allowed",
					},
				},
			},
		},
	}
}

// TestWebhook_NoProviderQuota_AllowsWithoutCall asserts that a Job for an
// Agent without provider quota passes without any call to the worker.
func TestWebhook_NoProviderQuota_AllowsWithoutCall(t *testing.T) {
	ctx := context.Background()
	fw, w := newWebhookTest(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 5, kubeadp.QuotaProviderStatusAllowed), kubeadpv1alpha1.QuotaEnforcementWarn)

	agent := &kubeadpv1alpha1.Agent{}
	if err := w.Client.Get(ctx, types.NamespacedName{Name: "wh-agent", Namespace: "default"}, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	agent.Spec.Quota = nil
	if err := w.Client.Update(ctx, agent); err != nil {
		t.Fatalf("update agent: %v", err)
	}

	resp := w.Handle(ctx, webhookCreateRequest(t, webhookTestJob(t, nil, nil)))
	if !resp.Allowed {
		t.Fatalf("expected allow without provider quota, got %+v", resp.Result)
	}
	if fw.QuotaRefreshCount() != 0 {
		t.Fatalf("expected no quota call without provider quota, got %d refreshes", fw.QuotaRefreshCount())
	}
}

// TestWebhook_WarnViolation_Warns asserts that a Warn-mode violation is
// admitted with an admission warning naming the override annotation.
func TestWebhook_WarnViolation_Warns(t *testing.T) {
	ctx := context.Background()
	fw, w := newWebhookTest(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 5, kubeadp.QuotaProviderStatusAllowed), kubeadpv1alpha1.QuotaEnforcementWarn)

	resp := w.Handle(ctx, webhookCreateRequest(t, webhookTestJob(t, nil, nil)))
	if !resp.Allowed {
		t.Fatalf("expected Warn violation to be admitted, got %+v", resp.Result)
	}
	if len(resp.Warnings) != 1 {
		t.Fatalf("expected exactly one admission warning, got %d: %v", len(resp.Warnings), resp.Warnings)
	}
	if !strings.Contains(resp.Warnings[0], "five-hour minimum") {
		t.Fatalf("warning should name the violated window, got %q", resp.Warnings[0])
	}
	if !strings.Contains(resp.Warnings[0], "kubeadp.io/quota-override=true") {
		t.Fatalf("warning should name the override annotation, got %q", resp.Warnings[0])
	}
	if fw.QuotaRefreshCount() != 1 {
		t.Fatalf("expected the quota to be read again at submission, got %d refreshes", fw.QuotaRefreshCount())
	}
}

// TestWebhook_StrictViolation_DeniesWithNextStart asserts that a Strict-mode
// violation is refused and the refusal says when the next start is possible.
func TestWebhook_StrictViolation_DeniesWithNextStart(t *testing.T) {
	ctx := context.Background()
	fw, w := newWebhookTest(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 5, kubeadp.QuotaProviderStatusAllowed), kubeadpv1alpha1.QuotaEnforcementStrict)

	resp := w.Handle(ctx, webhookCreateRequest(t, webhookTestJob(t, nil, nil)))
	if resp.Allowed {
		t.Fatalf("expected Strict violation to be denied, got %+v", resp.Result)
	}
	msg := resp.Result.Message
	if !strings.Contains(msg, "five-hour minimum") {
		t.Fatalf("denial should name the violated window, got %q", msg)
	}
	if !strings.Contains(msg, "The next start is possible at") {
		t.Fatalf("denial should say when the next start is possible, got %q", msg)
	}
	if strings.Contains(msg, "quota-override") {
		t.Fatalf("Strict denial must not name the override annotation, got %q", msg)
	}
	if fw.QuotaRefreshCount() != 1 {
		t.Fatalf("expected the quota to be read again at submission, got %d refreshes", fw.QuotaRefreshCount())
	}
}

// TestWebhook_WorkerUnreachable_UsesStoredSnapshot asserts that when the
// agent does not answer, the decision falls back to the stored snapshot.
func TestWebhook_WorkerUnreachable_UsesStoredSnapshot(t *testing.T) {
	ctx := context.Background()
	fw, w := newWebhookTest(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 5, kubeadp.QuotaProviderStatusAllowed), kubeadpv1alpha1.QuotaEnforcementStrict)

	agent := &kubeadpv1alpha1.Agent{}
	if err := w.Client.Get(ctx, types.NamespacedName{Name: "wh-agent", Namespace: "default"}, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	agent.Status.URL = "http://127.0.0.1:9" // closed port: the call fails fast
	agent.Status.Quota = storedQuotaStatus(5, time.Now().Add(-time.Minute), time.Now().Add(3*time.Hour))
	if err := w.Client.Status().Update(ctx, agent); err != nil {
		t.Fatalf("update agent status: %v", err)
	}

	resp := w.Handle(ctx, webhookCreateRequest(t, webhookTestJob(t, nil, nil)))
	if resp.Allowed {
		t.Fatalf("expected denial from the stored snapshot, got %+v", resp.Result)
	}
	if !strings.Contains(resp.Result.Message, "five-hour minimum") {
		t.Fatalf("denial should be based on the stored snapshot, got %q", resp.Result.Message)
	}
	if fw.QuotaRefreshCount() != 0 {
		t.Fatalf("expected no refresh when the worker is unreachable, got %d", fw.QuotaRefreshCount())
	}
}

// TestWebhook_DryRun_DoesNotRefresh asserts that a dry-run submission never
// issues a provider refresh but still applies the decision from the stored
// snapshot.
func TestWebhook_DryRun_DoesNotRefresh(t *testing.T) {
	ctx := context.Background()
	fw, w := newWebhookTest(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 5, kubeadp.QuotaProviderStatusAllowed), kubeadpv1alpha1.QuotaEnforcementStrict)

	agent := &kubeadpv1alpha1.Agent{}
	if err := w.Client.Get(ctx, types.NamespacedName{Name: "wh-agent", Namespace: "default"}, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	agent.Status.Quota = storedQuotaStatus(5, time.Now().Add(-time.Minute), time.Now().Add(3*time.Hour))
	if err := w.Client.Status().Update(ctx, agent); err != nil {
		t.Fatalf("update agent status: %v", err)
	}

	req := webhookCreateRequest(t, webhookTestJob(t, nil, nil))
	dryRun := true
	req.DryRun = &dryRun
	resp := w.Handle(ctx, req)
	if resp.Allowed {
		t.Fatalf("expected dry-run denial from the stored snapshot, got %+v", resp.Result)
	}
	if fw.QuotaRefreshCount() != 0 {
		t.Fatalf("dry run must not refresh the quota, got %d refreshes", fw.QuotaRefreshCount())
	}
}

// TestWebhook_ConcurrentSubmissions_ShareOneRead asserts that concurrent
// submissions of the same account share one provider read.
func TestWebhook_ConcurrentSubmissions_ShareOneRead(t *testing.T) {
	ctx := context.Background()
	fw, w := newWebhookTest(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 5, kubeadp.QuotaProviderStatusAllowed), kubeadpv1alpha1.QuotaEnforcementStrict)

	const n = 8
	var wg sync.WaitGroup
	denied := make(chan bool, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp := w.Handle(ctx, webhookCreateRequest(t, webhookTestJob(t, nil, nil)))
			denied <- !resp.Allowed
		}()
	}
	wg.Wait()
	close(denied)
	for ok := range denied {
		if !ok {
			t.Fatal("expected every concurrent Strict submission to be denied")
		}
	}
	if got := fw.QuotaRefreshCount(); got != 1 {
		t.Fatalf("expected concurrent submissions to share one read, got %d refreshes", got)
	}
}

// TestWebhook_CronJobJobs asserts that Jobs created by a CronJob are only
// refused at submission when the CronJob opted in via spec.skipOnFailure.
func TestWebhook_CronJobJobs(t *testing.T) {
	ctx := context.Background()
	snap := quotaSnapshotV2(time.Now().Add(-time.Minute), 5, kubeadp.QuotaProviderStatusAllowed)

	t.Run("skipOnFailureFalseAllowsWithoutCall", func(t *testing.T) {
		fw, w := newWebhookTest(t, snap, kubeadpv1alpha1.QuotaEnforcementStrict)
		cronJob := &kubeadpv1alpha1.CronJob{
			ObjectMeta: metav1.ObjectMeta{Name: "wh-cron", Namespace: "default"},
			Spec:       kubeadpv1alpha1.CronJobSpec{SkipOnFailure: false},
		}
		if err := w.Client.Create(ctx, cronJob); err != nil {
			t.Fatalf("create cronjob: %v", err)
		}
		labels := map[string]string{kubeadpv1alpha1.CronJobLabelKey: "wh-cron"}
		resp := w.Handle(ctx, webhookCreateRequest(t, webhookTestJob(t, labels, nil)))
		if !resp.Allowed {
			t.Fatalf("expected allow for skipOnFailure=false, got %+v", resp.Result)
		}
		if fw.QuotaRefreshCount() != 0 {
			t.Fatalf("expected no quota call for skipOnFailure=false, got %d", fw.QuotaRefreshCount())
		}
	})

	t.Run("skipOnFailureTrueDenies", func(t *testing.T) {
		fw, w := newWebhookTest(t, snap, kubeadpv1alpha1.QuotaEnforcementStrict)
		cronJob := &kubeadpv1alpha1.CronJob{
			ObjectMeta: metav1.ObjectMeta{Name: "wh-cron", Namespace: "default"},
			Spec:       kubeadpv1alpha1.CronJobSpec{SkipOnFailure: true},
		}
		if err := w.Client.Create(ctx, cronJob); err != nil {
			t.Fatalf("create cronjob: %v", err)
		}
		labels := map[string]string{kubeadpv1alpha1.CronJobLabelKey: "wh-cron"}
		resp := w.Handle(ctx, webhookCreateRequest(t, webhookTestJob(t, labels, nil)))
		if resp.Allowed {
			t.Fatalf("expected denial for skipOnFailure=true, got %+v", resp.Result)
		}
		if fw.QuotaRefreshCount() != 1 {
			t.Fatalf("expected one refresh for skipOnFailure=true, got %d", fw.QuotaRefreshCount())
		}
	})
}

// TestWebhook_OverrideAppliesInWarnOnly asserts that the override annotation
// bypasses the submission read in Warn mode only.
func TestWebhook_OverrideAppliesInWarnOnly(t *testing.T) {
	ctx := context.Background()
	snap := quotaSnapshotV2(time.Now().Add(-time.Minute), 5, kubeadp.QuotaProviderStatusAllowed)

	t.Run("warnOverrideAllowsWithoutCall", func(t *testing.T) {
		fw, w := newWebhookTest(t, snap, kubeadpv1alpha1.QuotaEnforcementWarn)
		annotations := map[string]string{kubeadpv1alpha1.AnnotationQuotaOverride: "true"}
		resp := w.Handle(ctx, webhookCreateRequest(t, webhookTestJob(t, nil, annotations)))
		if !resp.Allowed {
			t.Fatalf("expected Warn override to be allowed, got %+v", resp.Result)
		}
		if fw.QuotaRefreshCount() != 0 {
			t.Fatalf("override must not trigger a quota call, got %d", fw.QuotaRefreshCount())
		}
	})

	t.Run("strictOverrideStillDenies", func(t *testing.T) {
		fw, w := newWebhookTest(t, snap, kubeadpv1alpha1.QuotaEnforcementStrict)
		annotations := map[string]string{kubeadpv1alpha1.AnnotationQuotaOverride: "true"}
		resp := w.Handle(ctx, webhookCreateRequest(t, webhookTestJob(t, nil, annotations)))
		if resp.Allowed {
			t.Fatalf("expected Strict to ignore the override, got allow")
		}
		if fw.QuotaRefreshCount() != 1 {
			t.Fatalf("expected one refresh despite the override, got %d", fw.QuotaRefreshCount())
		}
	})
}

// TestWebhook_NonCreateOperationsPass asserts that non-CREATE operations are
// allowed without any call.
func TestWebhook_NonCreateOperationsPass(t *testing.T) {
	ctx := context.Background()
	fw, w := newWebhookTest(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 5, kubeadp.QuotaProviderStatusAllowed), kubeadpv1alpha1.QuotaEnforcementStrict)

	req := webhookCreateRequest(t, webhookTestJob(t, nil, nil))
	req.Operation = admissionv1.Update
	resp := w.Handle(ctx, req)
	if !resp.Allowed {
		t.Fatalf("expected UPDATE to be allowed, got %+v", resp.Result)
	}
	if fw.QuotaRefreshCount() != 0 {
		t.Fatalf("expected no quota call for UPDATE, got %d", fw.QuotaRefreshCount())
	}
}

// TestWebhook_WorkerUnreadable_StrictDenies asserts that when the provider
// quota cannot be read at all (worker down, no stored reading), Strict
// refuses the Job and names the cause.
func TestWebhook_WorkerUnreadable_StrictDenies(t *testing.T) {
	ctx := context.Background()
	_, w := newWebhookTest(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 50, kubeadp.QuotaProviderStatusAllowed), kubeadpv1alpha1.QuotaEnforcementStrict)

	agent := &kubeadpv1alpha1.Agent{}
	if err := w.Client.Get(ctx, types.NamespacedName{Name: "wh-agent", Namespace: "default"}, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	agent.Status.URL = "http://127.0.0.1:9" // closed port: no reading possible
	agent.Status.Quota = nil
	if err := w.Client.Status().Update(ctx, agent); err != nil {
		t.Fatalf("update agent status: %v", err)
	}

	resp := w.Handle(ctx, webhookCreateRequest(t, webhookTestJob(t, nil, nil)))
	if resp.Allowed {
		t.Fatalf("expected denial for an unreadable quota in Strict, got %+v", resp.Result)
	}
	if !strings.Contains(resp.Result.Message, "cannot be read") {
		t.Fatalf("denial should say the quota cannot be read, got %q", resp.Result.Message)
	}
	if strings.Contains(resp.Result.Message, "quota-override") {
		t.Fatalf("Strict denial must not name the override annotation, got %q", resp.Result.Message)
	}
}

// TestWebhook_WorkerUnreadable_WarnWarns asserts that an unreadable quota in
// Warn mode is admitted with an admission warning naming the cause and the
// override annotation.
func TestWebhook_WorkerUnreadable_WarnWarns(t *testing.T) {
	ctx := context.Background()
	_, w := newWebhookTest(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 50, kubeadp.QuotaProviderStatusAllowed), kubeadpv1alpha1.QuotaEnforcementWarn)

	agent := &kubeadpv1alpha1.Agent{}
	if err := w.Client.Get(ctx, types.NamespacedName{Name: "wh-agent", Namespace: "default"}, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	agent.Status.URL = "http://127.0.0.1:9"
	agent.Status.Quota = nil
	if err := w.Client.Status().Update(ctx, agent); err != nil {
		t.Fatalf("update agent status: %v", err)
	}

	resp := w.Handle(ctx, webhookCreateRequest(t, webhookTestJob(t, nil, nil)))
	if !resp.Allowed {
		t.Fatalf("expected admission with warning in Warn, got %+v", resp.Result)
	}
	if len(resp.Warnings) != 1 {
		t.Fatalf("expected exactly one admission warning, got %d: %v", len(resp.Warnings), resp.Warnings)
	}
	if !strings.Contains(resp.Warnings[0], "cannot be read") {
		t.Fatalf("warning should say the quota cannot be read, got %q", resp.Warnings[0])
	}
	if !strings.Contains(resp.Warnings[0], "kubeadp.io/quota-override=true") {
		t.Fatalf("warning should name the override annotation, got %q", resp.Warnings[0])
	}
}

// TestWebhook_WorkerError_StrictDenies asserts that a quota read that answers
// with an error (500) is treated as unreadable and the error is named.
func TestWebhook_WorkerError_StrictDenies(t *testing.T) {
	ctx := context.Background()
	fw, w := newWebhookTest(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 50, kubeadp.QuotaProviderStatusAllowed), kubeadpv1alpha1.QuotaEnforcementStrict)

	fw.InjectFailure("POST /api/v1/quota/refresh", fakeWorker.InjectedFailure{Status: 500, Code: "internal", Message: "boom"})
	fw.InjectFailure("GET /api/v1/quota", fakeWorker.InjectedFailure{Status: 500, Code: "internal", Message: "boom"})

	agent := &kubeadpv1alpha1.Agent{}
	if err := w.Client.Get(ctx, types.NamespacedName{Name: "wh-agent", Namespace: "default"}, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	agent.Status.Quota = nil
	if err := w.Client.Status().Update(ctx, agent); err != nil {
		t.Fatalf("update agent status: %v", err)
	}

	resp := w.Handle(ctx, webhookCreateRequest(t, webhookTestJob(t, nil, nil)))
	if resp.Allowed {
		t.Fatalf("expected denial for a failing quota read in Strict, got %+v", resp.Result)
	}
	if !strings.Contains(resp.Result.Message, "cannot be read") {
		t.Fatalf("denial should say the quota cannot be read, got %q", resp.Result.Message)
	}
	if !strings.Contains(resp.Result.Message, "boom") {
		t.Fatalf("denial should name the read error, got %q", resp.Result.Message)
	}
}

// TestWebhook_SignedOut_StrictDenies asserts that a signed-out worker (401 on
// every quota read) is treated as unreadable and the error is named.
func TestWebhook_SignedOut_StrictDenies(t *testing.T) {
	ctx := context.Background()
	fw, w := newWebhookTest(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 50, kubeadp.QuotaProviderStatusAllowed), kubeadpv1alpha1.QuotaEnforcementStrict)

	fw.InjectFailure("POST /api/v1/quota/refresh", fakeWorker.InjectedFailure{Status: 401, Code: "unauthorized", Message: "signed out"})
	fw.InjectFailure("GET /api/v1/quota", fakeWorker.InjectedFailure{Status: 401, Code: "unauthorized", Message: "signed out"})

	agent := &kubeadpv1alpha1.Agent{}
	if err := w.Client.Get(ctx, types.NamespacedName{Name: "wh-agent", Namespace: "default"}, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	agent.Status.Quota = nil
	if err := w.Client.Status().Update(ctx, agent); err != nil {
		t.Fatalf("update agent status: %v", err)
	}

	resp := w.Handle(ctx, webhookCreateRequest(t, webhookTestJob(t, nil, nil)))
	if resp.Allowed {
		t.Fatalf("expected denial for a signed-out quota read in Strict, got %+v", resp.Result)
	}
	if !strings.Contains(resp.Result.Message, "cannot be read") {
		t.Fatalf("denial should say the quota cannot be read, got %q", resp.Result.Message)
	}
	if !strings.Contains(resp.Result.Message, "signed out") {
		t.Fatalf("denial should name the read error, got %q", resp.Result.Message)
	}
}

// TestWebhook_FreshReadingAllows asserts that a fresh, healthy reading
// admits the Job without any warning.
func TestWebhook_FreshReadingAllows(t *testing.T) {
	ctx := context.Background()
	fw, w := newWebhookTest(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 50, kubeadp.QuotaProviderStatusAllowed), kubeadpv1alpha1.QuotaEnforcementStrict)

	resp := w.Handle(ctx, webhookCreateRequest(t, webhookTestJob(t, nil, nil)))
	if !resp.Allowed {
		t.Fatalf("expected a fresh healthy reading to be allowed, got %+v", resp.Result)
	}
	if len(resp.Warnings) != 0 {
		t.Fatalf("expected no warnings for a healthy reading, got %v", resp.Warnings)
	}
	if fw.QuotaRefreshCount() != 1 {
		t.Fatalf("expected one quota read at submission, got %d", fw.QuotaRefreshCount())
	}
}

// TestWebhook_OverrideUnreadable asserts that the override annotation starts
// an unreadable-quota Job in Warn mode (without any read) but not in Strict.
func TestWebhook_OverrideUnreadable(t *testing.T) {
	ctx := context.Background()

	t.Run("warnOverrideAllowsWithoutCall", func(t *testing.T) {
		fw, w := newWebhookTest(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 50, kubeadp.QuotaProviderStatusAllowed), kubeadpv1alpha1.QuotaEnforcementWarn)

		agent := &kubeadpv1alpha1.Agent{}
		if err := w.Client.Get(ctx, types.NamespacedName{Name: "wh-agent", Namespace: "default"}, agent); err != nil {
			t.Fatalf("get agent: %v", err)
		}
		agent.Status.URL = "http://127.0.0.1:9"
		agent.Status.Quota = nil
		if err := w.Client.Status().Update(ctx, agent); err != nil {
			t.Fatalf("update agent status: %v", err)
		}

		annotations := map[string]string{kubeadpv1alpha1.AnnotationQuotaOverride: "true"}
		resp := w.Handle(ctx, webhookCreateRequest(t, webhookTestJob(t, nil, annotations)))
		if !resp.Allowed {
			t.Fatalf("expected the Warn override to be allowed despite the unreadable quota, got %+v", resp.Result)
		}
		if fw.QuotaRefreshCount() != 0 {
			t.Fatalf("the override must not trigger a quota call, got %d", fw.QuotaRefreshCount())
		}
	})

	t.Run("strictOverrideStillDenies", func(t *testing.T) {
		fw, w := newWebhookTest(t, quotaSnapshotV2(time.Now().Add(-time.Minute), 50, kubeadp.QuotaProviderStatusAllowed), kubeadpv1alpha1.QuotaEnforcementStrict)

		agent := &kubeadpv1alpha1.Agent{}
		if err := w.Client.Get(ctx, types.NamespacedName{Name: "wh-agent", Namespace: "default"}, agent); err != nil {
			t.Fatalf("get agent: %v", err)
		}
		// The quota is unreadable (both quota endpoints fail) while the worker
		// stays reachable, so the read attempt reaches the fake worker.
		fw.InjectFailure("POST /api/v1/quota/refresh", fakeWorker.InjectedFailure{Status: 500, Code: "internal", Message: "boom"})
		fw.InjectFailure("GET /api/v1/quota", fakeWorker.InjectedFailure{Status: 500, Code: "internal", Message: "boom"})
		agent.Status.Quota = nil
		if err := w.Client.Status().Update(ctx, agent); err != nil {
			t.Fatalf("update agent status: %v", err)
		}

		annotations := map[string]string{kubeadpv1alpha1.AnnotationQuotaOverride: "true"}
		resp := w.Handle(ctx, webhookCreateRequest(t, webhookTestJob(t, nil, annotations)))
		if resp.Allowed {
			t.Fatalf("expected Strict to ignore the override for an unreadable quota, got allow")
		}
		// A failed read is injected before the refresh counter, so count the
		// requests that reached the worker instead.
		reads := 0
		for _, rec := range fw.Requests() {
			if rec.Method == "POST" && rec.Path == "/api/v1/quota/refresh" {
				reads++
			}
		}
		if reads != 1 {
			t.Fatalf("expected one quota read despite the override, got %d", reads)
		}
	})
}

// webhookTestJob builds a Job for the webhook test Agent.
func webhookTestJob(t *testing.T, labels, annotations map[string]string) *kubeadpv1alpha1.Job {
	t.Helper()
	return &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "wh-job",
			Namespace:   "default",
			Labels:      labels,
			Annotations: annotations,
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "wh-agent"},
		},
	}
}

// TestWebhook_NoWindowsAllows: an engine without a provider quota (a snapshot
// without windows) is not unreadable: Strict allows the creation instead of
// refusing with "cannot be read".
func TestWebhook_NoWindowsAllows(t *testing.T) {
	fw := fakeWorker.New("token-abc")
	defer fw.Close()
	fw.SetQuotaV2([]kubeadp.QuotaSnapshot{{
		Engine:     "opencode",
		AccountKey: "default",
		FetchedAt:  time.Now().UTC().Format(time.RFC3339),
	}}, nil)

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add core scheme: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add api scheme: %v", err)
	}
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "wh-agent", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			Projects: []kubeadpv1alpha1.ProjectReference{{Name: "default"}},
			Quota:    &kubeadpv1alpha1.QuotaConfig{Provider: quotaGateProvider(kubeadpv1alpha1.QuotaEnforcementStrict)},
		},
		Status: kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("wh-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("token-abc")},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret).Build()
	w := &JobQuotaWebhook{Client: cl, Gate: NewQuotaGate()}

	resp := w.Handle(context.Background(), webhookCreateRequest(t, webhookTestJob(t, nil, nil)))
	if !resp.Allowed {
		t.Fatalf("expected Strict to allow a Job of an engine without provider quota, got %+v", resp)
	}
}

// TestWebhook_DryRunUnreadableAllows: a dry run never issues a refresh, so an
// unreadable or old snapshot cannot be checked: the creation is allowed with
// a warning instead of a Strict refusal.
func TestWebhook_DryRunUnreadableAllows(t *testing.T) {
	healthy := quotaWindow(kubeadp.QuotaWindowFiveHour, "g", 10, 90, time.Now().Add(4*time.Hour).UTC().Format(time.RFC3339), kubeadp.QuotaProviderStatusAllowed)
	stale := &kubeadp.QuotaSnapshot{
		Engine:     "opencode",
		AccountKey: "default",
		FetchedAt:  time.Now().Add(-7 * 24 * time.Hour).UTC().Format(time.RFC3339),
		Windows:    []kubeadp.QuotaWindow{healthy},
	}
	fw, w := newWebhookTest(t, stale, kubeadpv1alpha1.QuotaEnforcementStrict)
	defer fw.Close()
	fw.InjectFailure("POST /api/v1/quota/refresh", fakeWorker.InjectedFailure{Status: 500, Code: "internal", Message: "boom"})

	dry := true
	req := webhookCreateRequest(t, webhookTestJob(t, nil, nil))
	req.DryRun = &dry
	resp := w.Handle(context.Background(), req)
	if !resp.Allowed {
		t.Fatalf("a dry run with an unreadable quota must be allowed, got %+v", resp)
	}
	if len(resp.Warnings) == 0 || !strings.Contains(resp.Warnings[0], "was not checked") {
		t.Fatalf("expected the not-checked warning, got %v", resp.Warnings)
	}
}
