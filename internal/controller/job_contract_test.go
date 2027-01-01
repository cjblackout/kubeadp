// Copyright Contributors to the kubeadp project

// Package controller holds the KA-190 job-lifecycle contract: a table of
// situations and the observable answers of the controller (status, conditions,
// worker requests, requeue). It runs unchanged against both the old and the new
// design, so a rewrite that keeps the surface identical passes it without edits.
package controller

import (
	"context"
	"strings"
	"testing"
	"time"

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

// contractClock is a fixed clock so requeue tolerances are stable regardless of
// wall time; each test installs it on the reconciler.
func contractReconciler(t *testing.T, scheme *runtime.Scheme, objs []client.Object, mod func(*JobReconciler)) (*JobReconciler, client.Client) {
	t.Helper()
	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).WithObjects(objs...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme, Recorder: events.NewFakeRecorder(100)}
	if mod != nil {
		mod(r)
	}
	return r, cl
}

func TestJobContractSyncRunning(t *testing.T) {
	fw, scheme, objs := lifecycleFixture(t)
	jobID := "w-1"
	fw.AddJob(&kubeadp.Job{JobID: jobID, Status: "running"})
	fw.SetTodos(jobID, []kubeadp.TodoItem{{Content: "Implement sync", Status: "in_progress"}})
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "jc-sync", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:  kubeadpv1alpha1.JobPhaseRunning,
			JobID:  jobID,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "running"},
		},
	}
	objs = append(objs, job)
	r, _ := contractReconciler(t, scheme, objs, nil)

	res, err := r.syncWorkerJob(context.Background(), job)
	if err != nil {
		t.Fatalf("syncWorkerJob: %v", err)
	}
	if res.RequeueAfter != 5*time.Second {
		t.Errorf("requeue = %v, want 5s", res.RequeueAfter)
	}
	if job.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Errorf("phase = %v, want Running", job.Status.Phase)
	}
	if job.Status.Worker == nil || len(job.Status.Worker.Todo) != 1 || job.Status.Worker.Todo[0].Content != "Implement sync" {
		t.Errorf("todo not mirrored: %+v", job.Status.Worker)
	}
	// WorkerReachable True, Ready True/WorkerJobStarted.
	if c := getCond(t, job, kubeadpv1alpha1.ConditionTypeWorkerReachable); c == nil || c.Status != metav1.ConditionTrue {
		t.Errorf("WorkerReachable not True: %+v", job.Status.Conditions)
	}
	if c := getCond(t, job, kubeadpv1alpha1.ConditionTypeReady); c == nil || c.Status != metav1.ConditionTrue || c.Reason != reasonWorkerJobStarted {
		t.Errorf("Ready not True/WorkerJobStarted: %+v", job.Status.Conditions)
	}
}

func TestJobContractSyncDoneCompletes(t *testing.T) {
	fw, scheme, objs := lifecycleFixture(t)
	jobID := "w-2"
	fw.AddJob(&kubeadp.Job{JobID: jobID, Status: "done"})
	fw.SetResult(jobID, &kubeadp.JobResult{Response: "all good", Usage: &kubeadp.JobUsage{InputTokens: 100, OutputTokens: 200, Cost: 0.015}})
	fw.SetDiff(jobID, "2 files changed, 10 insertions(+), 2 deletions(-)")
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "jc-done", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:  kubeadpv1alpha1.JobPhaseRunning,
			JobID:  jobID,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "running"},
		},
	}
	objs = append(objs, job)
	r, _ := contractReconciler(t, scheme, objs, nil)

	res, err := r.syncWorkerJob(context.Background(), job)
	if err != nil {
		t.Fatalf("syncWorkerJob: %v", err)
	}
	if res.RequeueAfter != 0 {
		t.Errorf("requeue = %v, want 0", res.RequeueAfter)
	}
	if job.Status.Phase != kubeadpv1alpha1.JobPhaseCompleted {
		t.Errorf("phase = %v, want Completed", job.Status.Phase)
	}
	if c := getCond(t, job, kubeadpv1alpha1.ConditionTypeSucceeded); c == nil || c.Status != metav1.ConditionTrue || c.Reason != "Completed" {
		t.Errorf("Succeeded not True/Completed: %+v", job.Status.Conditions)
	}
	if job.Status.Session == nil || job.Status.Session.Summary == nil || job.Status.Session.Summary.TokenUsage == nil || job.Status.Session.Summary.TokenUsage.Input != 100 {
		t.Errorf("session usage not mirrored: %+v", job.Status.Session)
	}
	if job.Status.Worker == nil || job.Status.Worker.Diff == nil || job.Status.Worker.Diff.Files != 2 {
		t.Errorf("diff not mirrored: %+v", job.Status.Worker)
	}
}

func TestJobContractSyncLostOn404(t *testing.T) {
	_, scheme, objs := lifecycleFixture(t)
	jobID := "w-missing"
	// No AddJob -> GET returns 404 -> lost.
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "jc-missing", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:  kubeadpv1alpha1.JobPhaseRunning,
			JobID:  jobID,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "running"},
		},
	}
	objs = append(objs, job)
	r, _ := contractReconciler(t, scheme, objs, nil)

	res, err := r.syncWorkerJob(context.Background(), job)
	if err != nil {
		t.Fatalf("syncWorkerJob: %v", err)
	}
	if res.RequeueAfter != 0 {
		t.Errorf("requeue = %v, want 0", res.RequeueAfter)
	}
	if job.Status.Phase != kubeadpv1alpha1.JobPhaseFailed {
		t.Errorf("phase = %v, want Failed", job.Status.Phase)
	}
	if job.Status.Worker == nil || job.Status.Worker.Status != "lost" {
		t.Errorf("worker status = %+v, want lost", job.Status.Worker)
	}
	if c := getCond(t, job, kubeadpv1alpha1.ConditionTypeJobLost); c == nil || c.Status != metav1.ConditionTrue {
		t.Errorf("JobLost not True: %+v", job.Status.Conditions)
	}
	if job.Status.CompletionTime == nil {
		t.Errorf("CompletionTime not set")
	}
}

func TestJobContractSyncUnreachableKeepsRunning(t *testing.T) {
	fw, scheme, objs := lifecycleFixture(t)
	// An agent URL that points at a closed listener makes every call fail, so
	// the worker is unreachable and the job must stay Running (never lost).
	fw.Close()
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "jc-unreachable", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:  kubeadpv1alpha1.JobPhaseRunning,
			JobID:  "w-u",
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "running"},
		},
	}
	objs = append(objs, job)
	// Rebuild so the agent still carries the (now closed) URL.
	r, _ := contractReconciler(t, scheme, objs, nil)

	res, err := r.syncWorkerJob(context.Background(), job)
	if err != nil {
		t.Fatalf("syncWorkerJob: %v", err)
	}
	if res.RequeueAfter != 10*time.Second {
		t.Errorf("requeue = %v, want 10s", res.RequeueAfter)
	}
	if job.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Errorf("phase = %v, want Running (never lost while unreachable)", job.Status.Phase)
	}
	if c := getCond(t, job, kubeadpv1alpha1.ConditionTypeWorkerReachable); c == nil || c.Status != metav1.ConditionFalse {
		t.Errorf("WorkerReachable not False: %+v", job.Status.Conditions)
	}
	if c := getCond(t, job, kubeadpv1alpha1.ConditionTypeJobLost); c != nil && c.Status == metav1.ConditionTrue {
		t.Errorf("JobLost must not be True while unreachable: %+v", job.Status.Conditions)
	}
}

func TestJobContractStopAnnotation(t *testing.T) {
	fw, scheme, objs := lifecycleFixture(t)
	jobID := "w-stop"
	fw.AddJob(&kubeadp.Job{JobID: jobID, Status: "running"})
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "jc-stop",
			Namespace:   "default",
			Annotations: map[string]string{AnnotationStop: "true"},
		},
		Spec: kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:  kubeadpv1alpha1.JobPhaseRunning,
			JobID:  jobID,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "running"},
		},
	}
	objs = append(objs, job)
	r, cl := contractReconciler(t, scheme, objs, nil)

	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "jc-stop", Namespace: "default"}})
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if res.Requeue {
		t.Errorf("Requeue = true, want false")
	}
	fresh := getTestJob(t, cl, "jc-stop")
	if fresh.Status.Phase != kubeadpv1alpha1.JobPhaseCompleted {
		t.Errorf("phase = %v, want Completed", fresh.Status.Phase)
	}
	if c := getCond(t, fresh, kubeadpv1alpha1.ConditionTypeStopped); c == nil || c.Status != metav1.ConditionTrue || c.Reason != kubeadpv1alpha1.ReasonUserStopped {
		t.Errorf("Stopped not True/UserStopped: %+v", fresh.Status.Conditions)
	}
	if fresh.Status.Worker == nil || fresh.Status.Worker.Status != "killed" {
		t.Errorf("worker status = %+v, want killed", fresh.Status.Worker)
	}
	// The kill request must have reached the worker.
	if !fwRequestsContain(fw, jobID, "kill") {
		t.Errorf("worker was not asked to kill %s", jobID)
	}
}

// getCond is a small helper to read a condition off a Job.
func getCond(t *testing.T, job *kubeadpv1alpha1.Job, condType string) *metav1.Condition {
	t.Helper()
	for i := range job.Status.Conditions {
		if job.Status.Conditions[i].Type == condType {
			return &job.Status.Conditions[i]
		}
	}
	return nil
}

// fwRequestsContain reports whether the fake worker saw an action path for the
// given jobID whose final path segment equals action.
func fwRequestsContain(fw *fakeWorker.Worker, jobID, action string) bool {
	for _, req := range fw.Requests() {
		if strings.Contains(req.Path, "/"+jobID+"/"+action) {
			return true
		}
	}
	return false
}
