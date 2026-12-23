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

func TestAttachedJobBindsAndFollowsWorkerJob(t *testing.T) {
	fw, scheme, objs := lifecycleFixture(t)
	fw.AddJob(&kubeadp.Job{JobID: "w-1", Status: "running", Engine: "antigravity"})

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "attached", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
			Attach:   &kubeadpv1alpha1.JobAttach{JobID: "w-1"},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).WithObjects(append(objs, job)...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}
	key := types.NamespacedName{Name: "attached", Namespace: "default"}

	for i := 0; i < 2; i++ {
		if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatalf("reconcile %d: %v", i, err)
		}
	}
	var got kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), key, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.JobID != "w-1" || got.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Fatalf("not bound/running: id=%q phase=%q", got.Status.JobID, got.Status.Phase)
	}
	if !containsString(got.Finalizers, kubeadpv1alpha1.WorkerJobFinalizer) {
		t.Fatalf("worker-job finalizer missing: %v", got.Finalizers)
	}
	if got.Status.Worker == nil || got.Status.Worker.Engine != "antigravity" {
		t.Fatalf("worker state not mirrored: %+v", got.Status.Worker)
	}

	// The worker job finishes: the Job completes with it.
	fw.AddJob(&kubeadp.Job{JobID: "w-1", Status: "done", Engine: "antigravity"})
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if err := cl.Get(context.Background(), key, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != kubeadpv1alpha1.JobPhaseCompleted {
		t.Fatalf("expected Completed, got %q", got.Status.Phase)
	}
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

func TestForkCreatesBoundJob(t *testing.T) {
	_, scheme, objs := lifecycleFixture(t)
	parent := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "parent", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(append(objs, parent)...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}

	if err := r.createForkedJob(context.Background(), parent, "ABCDEF123456789"); err != nil {
		t.Fatal(err)
	}
	// idempotent
	if err := r.createForkedJob(context.Background(), parent, "ABCDEF123456789"); err != nil {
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
	if fork == nil || fork.Spec.Attach == nil || fork.Spec.Attach.JobID != "ABCDEF123456789" ||
		fork.Labels[kubeadpv1alpha1.LabelForkedFrom] != "parent" || fork.Spec.AgentRef.Name != "a" {
		t.Fatalf("unexpected fork Job: %+v", fork)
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

func TestAttachedJobHonorsStopAnnotationAndTimeout(t *testing.T) {
	fw, scheme, objs := lifecycleFixture(t)
	fw.AddJob(&kubeadp.Job{JobID: "w-attached", Status: "running", Engine: "opencode"})

	// 1. Attached job with stop annotation
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name: "j-attached-stop", Namespace: "default",
			Annotations: map[string]string{AnnotationStop: "true"},
			Finalizers:  []string{kubeadpv1alpha1.WorkerJobFinalizer},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
			Attach:   &kubeadpv1alpha1.JobAttach{JobID: "w-attached"},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:  kubeadpv1alpha1.JobPhaseRunning,
			JobID:  "w-attached",
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "running"},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).WithObjects(append(objs, job)...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
	key := types.NamespacedName{Name: "j-attached-stop", Namespace: "default"}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	var got kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), key, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != kubeadpv1alpha1.JobPhaseCompleted {
		t.Fatalf("expected attached stopped job Phase=Completed, got %s", got.Status.Phase)
	}
	if c := meta.FindStatusCondition(got.Status.Conditions, kubeadpv1alpha1.ConditionTypeStopped); c == nil || c.Reason != kubeadpv1alpha1.ReasonUserStopped {
		t.Fatalf("expected ConditionTypeStopped with ReasonUserStopped, got %+v", got.Status.Conditions)
	}

	// 2. Attached job with expired timeout
	past := metav1.NewTime(time.Now().Add(-10 * time.Minute))
	jobTimeout := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "j-attached-timeout",
			Namespace:  "default",
			Finalizers: []string{kubeadpv1alpha1.WorkerJobFinalizer},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
			Attach:   &kubeadpv1alpha1.JobAttach{JobID: "w-attached"},
			Timeout:  &metav1.Duration{Duration: 5 * time.Minute},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:     kubeadpv1alpha1.JobPhaseRunning,
			JobID:     "w-attached",
			StartTime: &past,
			Worker:    &kubeadpv1alpha1.WorkerJobStatus{Status: "running", StartedAt: &past},
		},
	}
	cl2 := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).WithObjects(append(objs, jobTimeout)...).Build()
	r2 := &JobReconciler{Client: cl2, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
	key2 := types.NamespacedName{Name: "j-attached-timeout", Namespace: "default"}

	if _, err := r2.Reconcile(context.Background(), ctrl.Request{NamespacedName: key2}); err != nil {
		t.Fatal(err)
	}
	var got2 kubeadpv1alpha1.Job
	if err := cl2.Get(context.Background(), key2, &got2); err != nil {
		t.Fatal(err)
	}
	if got2.Status.Phase != kubeadpv1alpha1.JobPhaseCompleted {
		t.Fatalf("expected attached timed out job Phase=Completed, got %s", got2.Status.Phase)
	}
	if c := meta.FindStatusCondition(got2.Status.Conditions, kubeadpv1alpha1.ConditionTypeStopped); c == nil || c.Reason != kubeadpv1alpha1.ReasonTimeout {
		t.Fatalf("expected ConditionTypeStopped with ReasonTimeout, got %+v", got2.Status.Conditions)
	}
}

// TestDeletingDuplicateKeepsWorkerJob verifies the fix for KA-291: when two Job
// objects refer to the same worker job and one is deleted, the finalizer must
// not kill or clean the worker job (the survivor still needs it), while the
// deleted Job is still released.
func TestDeletingDuplicateKeepsWorkerJob(t *testing.T) {
	fw, scheme, objs := lifecycleFixture(t)
	fw.AddJob(&kubeadp.Job{JobID: "w-9", Status: "running"})

	// The Job being deleted, bound to worker job w-9.
	now := metav1.Now()
	deleting := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name: "gone", Namespace: "default", UID: "uid-gone",
			Finalizers:        []string{kubeadpv1alpha1.WorkerJobFinalizer},
			DeletionTimestamp: &now,
		},
		Spec: kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "w-9",
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "running"},
		},
	}
	// A surviving duplicate Job that still refers to the same worker job.
	survivor := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "survivor", Namespace: "default", UID: "uid-survivor"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"},
			Attach:   &kubeadpv1alpha1.JobAttach{JobID: "w-9"},
		},
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).
		WithObjects(append(objs, deleting, survivor)...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
	key := types.NamespacedName{Name: "gone", Namespace: "default"}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}

	// The deleted Job is gone.
	var after kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), key, &after); err == nil || !apierrors.IsNotFound(err) {
		t.Fatalf("deleted Job should be gone once the finalizer is removed, err=%v", err)
	}
	// The worker job was neither killed nor cleaned.
	for _, rec := range fw.Requests() {
		if strings.Contains(rec.Path, "/jobs/w-9/kill") {
			t.Fatalf("worker job w-9 was killed although another Job still refers to it")
		}
		if strings.Contains(rec.Path, "/jobs/w-9/clean") {
			t.Fatalf("worker job w-9 was cleaned although another Job still refers to it")
		}
	}
	// The survivor is untouched.
	var svr kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), types.NamespacedName{Name: "survivor", Namespace: "default"}, &svr); err != nil {
		t.Fatalf("survivor Job should still exist: %v", err)
	}
}

// TestDeletingBothDuplicatesCleansWorkerJob: two Jobs of one worker job that are
// deleted together must not each leave the worker job to the other.
func TestDeletingBothDuplicatesCleansWorkerJob(t *testing.T) {
	fw, scheme, objs := lifecycleFixture(t)
	fw.AddJob(&kubeadp.Job{JobID: "w-11", Status: "done"})
	now := metav1.Now()
	for _, name := range []string{"first", "second"} {
		objs = append(objs, &kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Name: name, Namespace: "default", UID: types.UID("uid-" + name),
				Finalizers:        []string{kubeadpv1alpha1.WorkerJobFinalizer},
				DeletionTimestamp: &now,
			},
			Spec:   kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
			Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseCompleted, JobID: "w-11"},
		})
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).WithObjects(objs...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
	for _, name := range []string{"first", "second"} {
		if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: name, Namespace: "default"}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, rec := range fw.Requests() {
		if strings.Contains(rec.Path, "/jobs/w-11/clean") {
			return
		}
	}
	t.Fatal("worker job w-11 was never cleaned although all its Jobs were deleted")
}

// TestDeletingLastJobStillCleansWorkerJob is the counterpart of
// TestDeletingDuplicateKeepsWorkerJob: when the deleted Job is the only one
// referring to the worker job, the finalizer still kills and cleans it.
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
