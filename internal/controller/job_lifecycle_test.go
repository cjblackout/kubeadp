// Copyright Contributors to the KubeOpenCode project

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

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
	"github.com/kubeopencode/kubeopencode/internal/kubeadp"
	fakeWorker "github.com/kubeopencode/kubeopencode/internal/kubeadp/fake"
)

func lifecycleFixture(t *testing.T) (*fakeWorker.Worker, *runtime.Scheme, []client.Object) {
	t.Helper()
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeopenv1alpha1.AddToScheme(scheme)
	fw := fakeWorker.New("tok")
	t.Cleanup(fw.Close)
	agent := &kubeopenv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
		Status:     kubeopenv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("a"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("tok")},
	}
	return fw, scheme, []client.Object{agent, secret}
}

func TestAttachedJobBindsAndFollowsWorkerJob(t *testing.T) {
	fw, scheme, objs := lifecycleFixture(t)
	fw.AddJob(&kubeadp.Job{JobID: "w-1", Status: "running", Engine: "agy"})

	job := &kubeopenv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "attached", Namespace: "default"},
		Spec: kubeopenv1alpha1.JobSpec{
			AgentRef: &kubeopenv1alpha1.AgentReference{Name: "a"},
			Attach:   &kubeopenv1alpha1.JobAttach{JobID: "w-1"},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeopenv1alpha1.Job{}).WithObjects(append(objs, job)...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}
	key := types.NamespacedName{Name: "attached", Namespace: "default"}

	for i := 0; i < 2; i++ {
		if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatalf("reconcile %d: %v", i, err)
		}
	}
	var got kubeopenv1alpha1.Job
	if err := cl.Get(context.Background(), key, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.JobID != "w-1" || got.Status.Phase != kubeopenv1alpha1.JobPhaseRunning {
		t.Fatalf("not bound/running: id=%q phase=%q", got.Status.JobID, got.Status.Phase)
	}
	if got.Status.PodName != "" {
		t.Fatalf("an attached Job must not create a submit pod, got %q", got.Status.PodName)
	}
	if !containsString(got.Finalizers, kubeopenv1alpha1.WorkerJobFinalizer) {
		t.Fatalf("worker-job finalizer missing: %v", got.Finalizers)
	}
	if got.Status.Worker == nil || got.Status.Worker.Engine != "agy" {
		t.Fatalf("worker state not mirrored: %+v", got.Status.Worker)
	}

	// The worker job finishes: the Job completes with it.
	fw.AddJob(&kubeadp.Job{JobID: "w-1", Status: "done", Engine: "agy"})
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	if err := cl.Get(context.Background(), key, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != kubeopenv1alpha1.JobPhaseCompleted {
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
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name: "gone", Namespace: "default",
					Finalizers:        []string{kubeopenv1alpha1.WorkerJobFinalizer},
					DeletionTimestamp: &now,
				},
				Spec: kubeopenv1alpha1.JobSpec{AgentRef: &kubeopenv1alpha1.AgentReference{Name: "a"}},
				Status: kubeopenv1alpha1.JobExecutionStatus{
					Phase: kubeopenv1alpha1.JobPhaseRunning, JobID: "w-2",
					Worker: &kubeopenv1alpha1.WorkerJobStatus{Status: "running"},
				},
			}
			if tc.retain {
				job.Annotations = map[string]string{kubeopenv1alpha1.AnnotationRetainWorkerJob: "true"}
			}
			cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeopenv1alpha1.Job{}).WithObjects(append(objs, job)...).Build()
			r := &JobReconciler{Client: cl, Scheme: scheme}
			key := types.NamespacedName{Name: "gone", Namespace: "default"}
			if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
				t.Fatal(err)
			}
			var after kubeopenv1alpha1.Job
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
	parent := &kubeopenv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "parent", Namespace: "default"},
		Spec:       kubeopenv1alpha1.JobSpec{AgentRef: &kubeopenv1alpha1.AgentReference{Name: "a"}},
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
	var list kubeopenv1alpha1.JobList
	if err := cl.List(context.Background(), &list, client.InNamespace("default")); err != nil {
		t.Fatal(err)
	}
	var fork *kubeopenv1alpha1.Job
	for i := range list.Items {
		if list.Items[i].Name != "parent" {
			fork = &list.Items[i]
		}
	}
	if fork == nil || fork.Spec.Attach == nil || fork.Spec.Attach.JobID != "ABCDEF123456789" ||
		fork.Labels[kubeopenv1alpha1.LabelForkedFrom] != "parent" || fork.Spec.AgentRef.Name != "a" {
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

func TestRunningJobLearnsWorkerJobIDFromSubmitPodLog(t *testing.T) {
	_, scheme, objs := lifecycleFixture(t)
	job := &kubeopenv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "r", Namespace: "default"},
		Spec:       kubeopenv1alpha1.JobSpec{AgentRef: &kubeopenv1alpha1.AgentReference{Name: "a"}},
		Status: kubeopenv1alpha1.JobExecutionStatus{
			Phase: kubeopenv1alpha1.JobPhaseRunning, PodName: "r-pod",
		},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "r-pod", Namespace: "default"},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeopenv1alpha1.Job{}).WithObjects(append(objs, job, pod)...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}
	r.PodLogReader = func(_ context.Context, ns, p, c string, _ int64) (string, error) {
		if ns != "default" || p != "r-pod" || c != jobSubmitContainerName {
			t.Errorf("unexpected log read %s/%s/%s", ns, p, c)
		}
		return "[job-submit] server: x\n[job-submit] job created: 3f9a10bc\n", nil
	}
	key := types.NamespacedName{Name: "r", Namespace: "default"}
	var cur kubeopenv1alpha1.Job
	_ = cl.Get(context.Background(), key, &cur)
	if err := r.updateJobStatusFromPod(context.Background(), &cur); err != nil {
		t.Fatal(err)
	}
	var got kubeopenv1alpha1.Job
	_ = cl.Get(context.Background(), key, &got)
	if got.Status.JobID != "3f9a10bc" || got.Status.Worker == nil || got.Status.Worker.Status != "running" {
		t.Fatalf("worker job id not learned while running: %+v", got.Status)
	}
	if !containsString(got.Finalizers, kubeopenv1alpha1.WorkerJobFinalizer) {
		t.Fatalf("finalizer missing: %v", got.Finalizers)
	}
}

// The stop annotation must stop a Job whose worker job is still running: the worker sync asks for a
// requeue while the job runs, which used to return before the annotation was looked at.
func TestStopAnnotationStopsRunningJobAndKillsWorkerJob(t *testing.T) {
	fw, scheme, objs := lifecycleFixture(t)
	fw.AddJob(&kubeadp.Job{JobID: "w-1", Status: "running", Engine: "opencode"})

	job := &kubeopenv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name: "j", Namespace: "default",
			Annotations: map[string]string{AnnotationStop: "true"},
			Finalizers:  []string{kubeopenv1alpha1.WorkerJobFinalizer},
		},
		Spec: kubeopenv1alpha1.JobSpec{AgentRef: &kubeopenv1alpha1.AgentReference{Name: "a"}},
		Status: kubeopenv1alpha1.JobExecutionStatus{
			Phase: kubeopenv1alpha1.JobPhaseRunning, JobID: "w-1", PodName: "j-pod",
			Worker: &kubeopenv1alpha1.WorkerJobStatus{Status: "running"},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeopenv1alpha1.Job{}).WithObjects(append(objs, job)...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
	key := types.NamespacedName{Name: "j", Namespace: "default"}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	var got kubeopenv1alpha1.Job
	if err := cl.Get(context.Background(), key, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != kubeopenv1alpha1.JobPhaseCompleted {
		t.Fatalf("a stopped Job must be Completed, got %q: %+v", got.Status.Phase, got.Status.Conditions)
	}
	if c := meta.FindStatusCondition(got.Status.Conditions, kubeopenv1alpha1.ConditionTypeStopped); c == nil || c.Reason != kubeopenv1alpha1.ReasonUserStopped {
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

func TestAttachedJobHonorsStopAnnotationAndTimeout(t *testing.T) {
	fw, scheme, objs := lifecycleFixture(t)
	fw.AddJob(&kubeadp.Job{JobID: "w-attached", Status: "running", Engine: "opencode"})

	// 1. Attached job with stop annotation
	job := &kubeopenv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name: "j-attached-stop", Namespace: "default",
			Annotations: map[string]string{AnnotationStop: "true"},
			Finalizers:  []string{kubeopenv1alpha1.WorkerJobFinalizer},
		},
		Spec: kubeopenv1alpha1.JobSpec{
			AgentRef: &kubeopenv1alpha1.AgentReference{Name: "a"},
			Attach:   &kubeopenv1alpha1.JobAttach{JobID: "w-attached"},
		},
		Status: kubeopenv1alpha1.JobExecutionStatus{
			Phase:  kubeopenv1alpha1.JobPhaseRunning,
			JobID:  "w-attached",
			Worker: &kubeopenv1alpha1.WorkerJobStatus{Status: "running"},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeopenv1alpha1.Job{}).WithObjects(append(objs, job)...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
	key := types.NamespacedName{Name: "j-attached-stop", Namespace: "default"}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatal(err)
	}
	var got kubeopenv1alpha1.Job
	if err := cl.Get(context.Background(), key, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != kubeopenv1alpha1.JobPhaseCompleted {
		t.Fatalf("expected attached stopped job Phase=Completed, got %s", got.Status.Phase)
	}
	if c := meta.FindStatusCondition(got.Status.Conditions, kubeopenv1alpha1.ConditionTypeStopped); c == nil || c.Reason != kubeopenv1alpha1.ReasonUserStopped {
		t.Fatalf("expected ConditionTypeStopped with ReasonUserStopped, got %+v", got.Status.Conditions)
	}

	// 2. Attached job with expired timeout
	past := metav1.NewTime(time.Now().Add(-10 * time.Minute))
	jobTimeout := &kubeopenv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "j-attached-timeout",
			Namespace:  "default",
			Finalizers: []string{kubeopenv1alpha1.WorkerJobFinalizer},
		},
		Spec: kubeopenv1alpha1.JobSpec{
			AgentRef: &kubeopenv1alpha1.AgentReference{Name: "a"},
			Attach:   &kubeopenv1alpha1.JobAttach{JobID: "w-attached"},
			Timeout:  &metav1.Duration{Duration: 5 * time.Minute},
		},
		Status: kubeopenv1alpha1.JobExecutionStatus{
			Phase:     kubeopenv1alpha1.JobPhaseRunning,
			JobID:     "w-attached",
			StartTime: &past,
			Worker:    &kubeopenv1alpha1.WorkerJobStatus{Status: "running", StartedAt: &past},
		},
	}
	cl2 := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeopenv1alpha1.Job{}).WithObjects(append(objs, jobTimeout)...).Build()
	r2 := &JobReconciler{Client: cl2, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}
	key2 := types.NamespacedName{Name: "j-attached-timeout", Namespace: "default"}

	if _, err := r2.Reconcile(context.Background(), ctrl.Request{NamespacedName: key2}); err != nil {
		t.Fatal(err)
	}
	var got2 kubeopenv1alpha1.Job
	if err := cl2.Get(context.Background(), key2, &got2); err != nil {
		t.Fatal(err)
	}
	if got2.Status.Phase != kubeopenv1alpha1.JobPhaseCompleted {
		t.Fatalf("expected attached timed out job Phase=Completed, got %s", got2.Status.Phase)
	}
	if c := meta.FindStatusCondition(got2.Status.Conditions, kubeopenv1alpha1.ConditionTypeStopped); c == nil || c.Reason != kubeopenv1alpha1.ReasonTimeout {
		t.Fatalf("expected ConditionTypeStopped with ReasonTimeout, got %+v", got2.Status.Conditions)
	}
}

func TestSubmitPodNotFoundMarksJobFailed(t *testing.T) {
	_, scheme, objs := lifecycleFixture(t)
	job := &kubeopenv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "j-lost-pod", Namespace: "default"},
		Spec:       kubeopenv1alpha1.JobSpec{AgentRef: &kubeopenv1alpha1.AgentReference{Name: "a"}},
		Status: kubeopenv1alpha1.JobExecutionStatus{
			Phase:   kubeopenv1alpha1.JobPhaseRunning,
			PodName: "nonexistent-pod",
		},
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeopenv1alpha1.Job{}).WithObjects(append(objs, job)...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}

	var cur kubeopenv1alpha1.Job
	_ = cl.Get(context.Background(), types.NamespacedName{Name: "j-lost-pod", Namespace: "default"}, &cur)
	if err := r.updateJobStatusFromPod(context.Background(), &cur); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var got kubeopenv1alpha1.Job
	_ = cl.Get(context.Background(), types.NamespacedName{Name: "j-lost-pod", Namespace: "default"}, &got)
	if got.Status.Phase != kubeopenv1alpha1.JobPhaseFailed {
		t.Fatalf("expected Phase Failed, got %s", got.Status.Phase)
	}
	if c := meta.FindStatusCondition(got.Status.Conditions, kubeopenv1alpha1.ConditionTypeSucceeded); c == nil || c.Reason != kubeopenv1alpha1.ReasonPodNotFound {
		t.Fatalf("expected Succeeded=False with ReasonPodNotFound, got %+v", got.Status.Conditions)
	}
}

func TestSubmitPodFailedBeforeJobIDLearned(t *testing.T) {
	_, scheme, objs := lifecycleFixture(t)
	job := &kubeopenv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "j-submit-fail", Namespace: "default"},
		Spec:       kubeopenv1alpha1.JobSpec{AgentRef: &kubeopenv1alpha1.AgentReference{Name: "a"}},
		Status: kubeopenv1alpha1.JobExecutionStatus{
			Phase:   kubeopenv1alpha1.JobPhaseRunning,
			PodName: "failed-submit-pod",
		},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "failed-submit-pod", Namespace: "default"},
		Status: corev1.PodStatus{
			Phase: corev1.PodFailed,
			ContainerStatuses: []corev1.ContainerStatus{
				{
					Name: jobSubmitContainerName,
					State: corev1.ContainerState{
						Terminated: &corev1.ContainerStateTerminated{
							ExitCode: 1,
							Reason:   "Error",
							Message:  "fatal: connection refused",
						},
					},
				},
			},
		},
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeopenv1alpha1.Job{}).WithObjects(append(objs, job, pod)...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme, Recorder: events.NewFakeRecorder(10)}

	var cur kubeopenv1alpha1.Job
	_ = cl.Get(context.Background(), types.NamespacedName{Name: "j-submit-fail", Namespace: "default"}, &cur)
	if err := r.updateJobStatusFromPod(context.Background(), &cur); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var got kubeopenv1alpha1.Job
	_ = cl.Get(context.Background(), types.NamespacedName{Name: "j-submit-fail", Namespace: "default"}, &got)
	if got.Status.Phase != kubeopenv1alpha1.JobPhaseFailed {
		t.Fatalf("expected Phase Failed, got %s", got.Status.Phase)
	}
	if c := meta.FindStatusCondition(got.Status.Conditions, kubeopenv1alpha1.ConditionTypeSucceeded); c == nil || c.Reason != kubeopenv1alpha1.ReasonSubmitFailed {
		t.Fatalf("expected Succeeded=False with ReasonSubmitFailed, got %+v", got.Status.Conditions)
	}
}
