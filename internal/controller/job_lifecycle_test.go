// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	fakeWorker "github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

func lifecycleFixture(t *testing.T) (*fakeWorker.Worker, *runtime.Scheme, []client.Object) {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	fw := fakeWorker.New("tok")
	t.Cleanup(fw.Close)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
		Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("a"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("tok")},
	}
	return fw, scheme, []client.Object{agent, secret}
}

func TestDeletingJobCleansWorkerJob(t *testing.T) {
	for _, tc := range []struct {
		name      string
		retain    bool
		wantClean bool
	}{{"default cleans", false, true}, {"retain annotation keeps", true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			fw, scheme, objs := lifecycleFixture(t)
			fw.AddJob(&kubeadp.Job{JobID: "w-2", Status: "running"})
			now := metav1.Now()
			job := &kubeadpv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name: "gone", Namespace: "default",
					Finalizers:        []string{kubeadpv1alpha1.WorkerJobFinalizer},
					DeletionTimestamp: &now,
				},
				Spec: kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
				Status: kubeadpv1alpha1.JobExecutionStatus{
					Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "w-2",
					Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "running"},
				},
			}
			if tc.retain {
				job.Annotations = map[string]string{kubeadpv1alpha1.AnnotationRetainWorkerJob: "true"}
			}
			cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).WithObjects(append(objs, job)...).Build()
			r := &JobReconciler{Client: cl, Scheme: scheme}
			key := types.NamespacedName{Name: "gone", Namespace: "default"}
			if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
				t.Fatal(err)
			}
			var after kubeadpv1alpha1.Job
			if err := cl.Get(context.Background(), key, &after); err == nil || !apierrors.IsNotFound(err) {
				t.Fatalf("Job should be gone once the finalizer is removed, err=%v", err)
			}
			killed, cleaned := false, false
			for _, rec := range fw.Requests() {
				if strings.Contains(rec.Path, "/jobs/w-2/kill") {
					killed = true
				}
				if strings.Contains(rec.Path, "/jobs/w-2/clean") {
					cleaned = true
				}
			}
			if cleaned != tc.wantClean || killed != tc.wantClean {
				t.Fatalf("kill=%v clean=%v, want both %v", killed, cleaned, tc.wantClean)
			}
		})
	}
}

// A Job deleted before status.jobId was written still owns the worker job it
// started: it is found by the Job UID, and other worker jobs are left alone.
func TestDeletingJobWithoutJobIDCleansItsWorkerJob(t *testing.T) {
	fw, scheme, objs := lifecycleFixture(t)
	fw.AddJob(&kubeadp.Job{JobID: "w-own", Status: "running", IdempotencyKey: "uid-own"})
	fw.AddJob(&kubeadp.Job{JobID: "w-other", Status: "running", IdempotencyKey: "uid-other"})
	now := metav1.Now()
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name: "gone", Namespace: "default", UID: "uid-own",
			Finalizers:        []string{kubeadpv1alpha1.WorkerJobFinalizer},
			DeletionTimestamp: &now,
		},
		Spec: kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).WithObjects(append(objs, job)...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "gone", Namespace: "default"}}); err != nil {
		t.Fatal(err)
	}
	killed, cleaned := false, false
	for _, rec := range fw.Requests() {
		if strings.Contains(rec.Path, "/jobs/w-other/") {
			t.Fatalf("the worker job of another Job was touched: %s %s", rec.Method, rec.Path)
		}
		killed = killed || strings.Contains(rec.Path, "/jobs/w-own/kill")
		cleaned = cleaned || strings.Contains(rec.Path, "/jobs/w-own/clean")
	}
	if !killed || !cleaned {
		t.Fatalf("kill=%v clean=%v, want both", killed, cleaned)
	}
}

func TestForkCreatesBoundJob(t *testing.T) {
	_, scheme, objs := lifecycleFixture(t)
	parent := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "parent", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
		Status:     kubeadpv1alpha1.JobExecutionStatus{JobID: "parent-worker-1"},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(append(objs, parent)...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}

	name, err := r.createForkedJob(context.Background(), parent, "ABCDEF123456789", "", "go on")
	if err != nil {
		t.Fatal(err)
	}
	if name != "parent-fork-abcdef123456789" {
		t.Fatalf("unexpected fork name: %q", name)
	}
	// idempotent
	if _, err := r.createForkedJob(context.Background(), parent, "ABCDEF123456789", "", "go on"); err != nil {
		t.Fatalf("second create must be a no-op: %v", err)
	}
	var list kubeadpv1alpha1.JobList
	if err := cl.List(context.Background(), &list, client.InNamespace("default")); err != nil {
		t.Fatal(err)
	}
	var fork *kubeadpv1alpha1.Job
	for i := range list.Items {
		if list.Items[i].Name != "parent" {
			fork = &list.Items[i]
		}
	}
	if fork == nil || fork.Spec.FromWorktree != "parent-worker-1" ||
		fork.Labels[kubeadpv1alpha1.LabelForkedFrom] != "parent" || fork.Spec.AgentRef.Name != "a" {
		t.Fatalf("unexpected fork Job: %+v", fork)
	}
}

func TestCreateReviewJob_CreatesJobObjectFirst(t *testing.T) {
	_, scheme, objs := lifecycleFixture(t)
	parent := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "parent", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
		Status:     kubeadpv1alpha1.JobExecutionStatus{JobID: "parent-worker-1"},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(append(objs, parent)...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}

	name, err := r.createReviewJob(context.Background(), parent, "REV001", "rev-model", "")
	if err != nil {
		t.Fatal(err)
	}
	if name != "parent-review-rev001" {
		t.Fatalf("unexpected review name: %q", name)
	}
	// Idempotent across retries.
	if _, err := r.createReviewJob(context.Background(), parent, "REV001", "rev-model", ""); err != nil {
		t.Fatalf("second create must be a no-op: %v", err)
	}
	var review kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), types.NamespacedName{Name: name, Namespace: "default"}, &review); err != nil {
		t.Fatalf("review Job not created: %v", err)
	}
	if review.Spec.FromWorktree != "parent-worker-1" ||
		review.Spec.Model != "rev-model" ||
		review.Spec.Plan == nil || !*review.Spec.Plan ||
		review.Labels[kubeadpv1alpha1.LabelReviewedFrom] != "parent" ||
		review.Spec.AgentRef == nil || review.Spec.AgentRef.Name != "a" ||
		review.Spec.Description == nil || *review.Spec.Description == "" {
		t.Fatalf("unexpected review Job: %+v", review)
	}
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// The stop annotation must stop a Job whose worker job is still running: the worker sync asks for a
// requeue while the job runs, which used to return before the annotation was looked at.
func TestStopAnnotationStopsRunningJobAndKillsWorkerJob(t *testing.T) {
	fw, scheme, objs := lifecycleFixture(t)
	fw.AddJob(&kubeadp.Job{JobID: "w-1", Status: "running", Engine: "opencode"})

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name: "j", Namespace: "default",
			Annotations: map[string]string{AnnotationStop: "true"},
			Finalizers:  []string{kubeadpv1alpha1.WorkerJobFinalizer},
		},
		Spec: kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "w-1", Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "running"},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).WithObjects(append(objs, job)...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
	key := types.NamespacedName{Name: "j", Namespace: "default"}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	var got kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), key, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != kubeadpv1alpha1.JobPhaseCompleted {
		t.Fatalf("a stopped Job must be Completed, got %q: %+v", got.Status.Phase, got.Status.Conditions)
	}
	if c := meta.FindStatusCondition(got.Status.Conditions, kubeadpv1alpha1.ConditionTypeStopped); c == nil || c.Reason != kubeadpv1alpha1.ReasonUserStopped {
		t.Fatalf("Stopped/UserStopped condition missing: %+v", got.Status.Conditions)
	}
	if got.Status.Worker == nil || got.Status.Worker.Status != "killed" {
		t.Fatalf("the mirrored worker status should say killed: %+v", got.Status.Worker)
	}
	killed := false
	for _, rec := range fw.Requests() {
		if rec.Method == "POST" && strings.HasSuffix(rec.Path, "/jobs/w-1/kill") {
			killed = true
		}
	}
	if !killed {
		t.Fatalf("the worker job was not killed; requests: %+v", fw.Requests())
	}
}

// A timed-out Job whose worker job was never mirrored (status.worker still nil)
// must still end up with status.worker.status = "killed" after the kill, so the
// finished Job records that its worker job was stopped.
func TestTimeoutWithNoWorkerMirrorRecordsKilled(t *testing.T) {
	fw, scheme, objs := lifecycleFixture(t)
	fw.AddJob(&kubeadp.Job{JobID: "w-timeout", Status: "running", Engine: "opencode"})

	past := metav1.NewTime(time.Now().Add(-10 * time.Minute))
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "j-timeout-nomirror",
			Namespace:  "default",
			Finalizers: []string{kubeadpv1alpha1.WorkerJobFinalizer},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
			Timeout:  &metav1.Duration{Duration: 5 * time.Minute},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:     kubeadpv1alpha1.JobPhaseRunning,
			JobID:     "w-timeout",
			StartTime: &past,
			// A fully-running job has a Pod; without one, Reconcile treats a
			// Running job as incomplete and initializes it instead of reaching
			// the timeout path.
			// No Worker mirror: the worker job id is known but the status was never read.
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).WithObjects(append(objs, job)...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
	key := types.NamespacedName{Name: "j-timeout-nomirror", Namespace: "default"}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	var got kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), key, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != kubeadpv1alpha1.JobPhaseCompleted {
		t.Fatalf("expected timed-out Job Completed, got %q: %+v", got.Status.Phase, got.Status.Conditions)
	}
	if c := meta.FindStatusCondition(got.Status.Conditions, kubeadpv1alpha1.ConditionTypeStopped); c == nil || c.Reason != kubeadpv1alpha1.ReasonTimeout {
		t.Fatalf("expected Stopped/Timeout condition, got %+v", got.Status.Conditions)
	}
	if got.Status.Worker == nil || got.Status.Worker.Status != "killed" {
		t.Fatalf("the timed-out Job must mirror worker.status=killed even without a prior mirror: %+v", got.Status.Worker)
	}
	killed := false
	for _, rec := range fw.Requests() {
		if rec.Method == "POST" && strings.HasSuffix(rec.Path, "/jobs/w-timeout/kill") {
			killed = true
		}
	}
	if !killed {
		t.Fatalf("the worker job was not killed; requests: %+v", fw.Requests())
	}
}

// TestDeletingLastJobStillCleansWorkerJob verifies that deleting the Job that
// started a worker job kills and cleans that worker job.
func TestDeletingLastJobStillCleansWorkerJob(t *testing.T) {
	fw, scheme, objs := lifecycleFixture(t)
	fw.AddJob(&kubeadp.Job{JobID: "w-10", Status: "running"})

	now := metav1.Now()
	deleting := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name: "only", Namespace: "default", UID: "uid-only",
			Finalizers:        []string{kubeadpv1alpha1.WorkerJobFinalizer},
			DeletionTimestamp: &now,
		},
		Spec: kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "w-10",
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "running"},
		},
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).
		WithObjects(append(objs, deleting)...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
	key := types.NamespacedName{Name: "only", Namespace: "default"}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}

	var after kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), key, &after); err == nil || !apierrors.IsNotFound(err) {
		t.Fatalf("Job should be gone once the finalizer is removed, err=%v", err)
	}
	killed, cleaned := false, false
	for _, rec := range fw.Requests() {
		if strings.Contains(rec.Path, "/jobs/w-10/kill") {
			killed = true
		}
		if strings.Contains(rec.Path, "/jobs/w-10/clean") {
			cleaned = true
		}
	}
	if !killed || !cleaned {
		t.Fatalf("last Job deletion should kill and clean the worker job: kill=%v clean=%v", killed, cleaned)
	}
}

func TestUpgradeRemovesAdoptedJobWhoseWorkerJobBelongsToNormalJob(t *testing.T) {
	fw, scheme, objs := lifecycleFixture(t)
	fw.AddJob(&kubeadp.Job{JobID: "w-up", Status: "running"})
	adopted := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name: "adopted-x", Namespace: "default",
			Labels:      map[string]string{legacyAdoptedLabel: "true"},
			Finalizers:  []string{kubeadpv1alpha1.WorkerJobFinalizer},
			Annotations: map[string]string{"kubeadp.io/adopted-from": "jobset-x"},
		},
		Spec: kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "w-up",
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "running"},
		},
	}
	owner := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "real", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "w-up",
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).
		WithObjects(append(objs, adopted, owner)...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}

	key := types.NamespacedName{Name: "adopted-x", Namespace: "default"}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}

	// The adopted object is removed...
	var after kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), key, &after); err == nil || !apierrors.IsNotFound(err) {
		t.Fatalf("adopted object should be gone, err=%v", err)
	}
	// ...the normal Job and its worker job stay...
	var ownerAfter kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), types.NamespacedName{Name: "real", Namespace: "default"}, &ownerAfter); err != nil {
		t.Fatalf("normal Job should remain: %v", err)
	}
	// ...and the worker job, worktree and log were NOT killed or cleaned.
	for _, rec := range fw.Requests() {
		if strings.Contains(rec.Path, "/jobs/w-up/kill") || strings.Contains(rec.Path, "/jobs/w-up/clean") {
			t.Fatalf("upgrade must not kill or clean the worker job, got request %s", rec.Path)
		}
	}
}

func TestUpgradePromotesAdoptedJobWithNoNormalOwner(t *testing.T) {
	_, scheme, objs := lifecycleFixture(t)
	adopted := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name: "adopted-hist", Namespace: "default",
			Labels: map[string]string{legacyAdoptedLabel: "true"},
		},
		Spec: kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "w-hist",
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "running"},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).
		WithObjects(append(objs, adopted)...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}

	key := types.NamespacedName{Name: "adopted-hist", Namespace: "default"}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	var after kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), key, &after); err != nil {
		t.Fatalf("adopted object with no normal owner should remain: %v", err)
	}
	// The adopted label is removed once, so the object becomes an ordinary Job
	// whose status is followed and that is cleaned up normally.
	if _, still := after.Labels[legacyAdoptedLabel]; still {
		t.Fatalf("adopted label should have been removed")
	}
	if after.Status.JobID != "w-hist" || after.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Fatalf("status should be followed, got phase=%q jobId=%q", after.Status.Phase, after.Status.JobID)
	}
}

func TestUpgradePromotesFinishedAdoptedJobWithNoNormalOwner(t *testing.T) {
	_, scheme, objs := lifecycleFixture(t)
	adopted := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name: "adopted-done", Namespace: "default",
			Labels: map[string]string{legacyAdoptedLabel: "true"},
		},
		Spec: kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseCompleted, JobID: "w-done",
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).
		WithObjects(append(objs, adopted)...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}

	key := types.NamespacedName{Name: "adopted-done", Namespace: "default"}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	var after kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), key, &after); err != nil {
		t.Fatalf("adopted object with no normal owner should remain: %v", err)
	}
	if _, still := after.Labels[legacyAdoptedLabel]; still {
		t.Fatalf("adopted label should have been removed")
	}
	if after.Status.Phase != kubeadpv1alpha1.JobPhaseCompleted {
		t.Fatalf("status should be followed, got phase=%q", after.Status.Phase)
	}
}
