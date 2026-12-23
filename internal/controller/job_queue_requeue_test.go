// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	fakeWorker "github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

// newQueueTestReconciler builds an Agent (maxConcurrentJobs=1, ready server on a
// fake worker) plus the reconciler, for capacity/queue unit tests.
func newQueueTestReconciler(t *testing.T) (*fakeWorker.Worker, *JobReconciler) {
	t.Helper()

	fw := fakeWorker.New("token-abc")

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add core scheme: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("failed to add api scheme: %v", err)
	}

	maxJobs := int32(1)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "cap-agent", Namespace: "default"},
		Spec: kubeadpv1alpha1.AgentSpec{
			WorkspaceDir:      "/workspace",
			MaxConcurrentJobs: &maxJobs,
			Projects:          []kubeadpv1alpha1.ProjectReference{{Name: "default"}},
		},
		Status: kubeadpv1alpha1.AgentStatus{
			URL:   fw.URL(),
			Ready: true,
		},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("cap-agent"), Namespace: "default"},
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

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, secret, project).
		WithStatusSubresource(agent, &kubeadpv1alpha1.Job{}).
		Build()

	r := &JobReconciler{
		Client:   cl,
		Scheme:   scheme,
		Recorder: events.NewFakeRecorder(10),
	}
	t.Cleanup(fw.Close)
	return fw, r
}

// TestInitializeJob_PreoccupiedJobKeepsItsSlot covers the FIFO inversion fix: a
// pre-occupied Job (phase Running, its submit retrying after a failure) must not
// be re-run through the admission checks — re-queueing it would drop the slot it
// holds and file it behind younger waiters, because its queuedAt was cleared at
// admission.
func TestInitializeJob_PreoccupiedJobKeepsItsSlot(t *testing.T) {
	ctx := context.Background()
	fw, r := newQueueTestReconciler(t)

	// A younger Job waits in the queue; with the bug, the pre-occupied Job's
	// capacity re-check (since=now, no queuedAt left) counts it as ahead and
	// re-queues the pre-occupied Job behind it.
	younger := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "sys-younger",
			Namespace: "default",
			Labels:    map[string]string{AgentLabelKey: "cap-agent"},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "cap-agent"},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:    kubeadpv1alpha1.JobPhaseQueued,
			QueuedAt: &metav1.Time{Time: metav1.Now().Time},
		},
	}
	youngerStatus := younger.Status.DeepCopy()
	if err := r.Create(ctx, younger); err != nil {
		t.Fatalf("create younger job: %v", err)
	}
	younger.Status = *youngerStatus
	if err := r.Status().Update(ctx, younger); err != nil {
		t.Fatalf("persist younger job status: %v", err)
	}

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "sys-preoccupied",
			Namespace: "default",
			Labels:    map[string]string{AgentLabelKey: "cap-agent"},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "cap-agent"},
			Project:  "default",
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			// StartTime set, queuedAt cleared: exactly the pre-occupied state
			// after admission, with the submit to retry.
		},
	}
	jobStatus := job.Status.DeepCopy()
	if err := r.Create(ctx, job); err != nil {
		t.Fatalf("create pre-occupied job: %v", err)
	}
	job.Status = *jobStatus
	if err := r.Status().Update(ctx, job); err != nil {
		t.Fatalf("persist pre-occupied job status: %v", err)
	}
	if err := r.Get(ctx, types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, job); err != nil {
		t.Fatalf("get pre-occupied job: %v", err)
	}

	if _, err := r.initializeJob(ctx, job); err != nil {
		t.Fatalf("initializeJob failed: %v", err)
	}

	if job.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Fatalf("pre-occupied job was re-queued: phase=%s conds=%v", job.Status.Phase, job.Status.Conditions)
	}
	if c := meta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeQueued); c != nil && c.Status == metav1.ConditionTrue {
		t.Fatalf("pre-occupied job must not be queued again: cond=%v", c)
	}
	if job.Status.JobID == "" {
		t.Fatalf("expected the submit to be retried (JobID set by the fake worker)")
	}
	if len(fw.Requests()) == 0 {
		t.Fatalf("expected a worker start request")
	}
}

// TestHandleQueuedJob_RefreshesStaleReason covers the stale-condition fix: a Job
// first queued with AgentServerNotReady (the Agent's Ready lagged) and then held
// at capacity must report AgentAtCapacity while it waits, not the stale reason
// from its first queueing.
func TestHandleQueuedJob_RefreshesStaleReason(t *testing.T) {
	ctx := context.Background()
	_, r := newQueueTestReconciler(t)

	// The slot holder: the Agent is full.
	holder := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "sys-holder",
			Namespace: "default",
			Labels:    map[string]string{AgentLabelKey: "cap-agent"},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "cap-agent"},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			JobID: "holder-1",
		},
	}
	holderStatus := holder.Status.DeepCopy()
	if err := r.Create(ctx, holder); err != nil {
		t.Fatalf("create holder job: %v", err)
	}
	holder.Status = *holderStatus
	if err := r.Status().Update(ctx, holder); err != nil {
		t.Fatalf("persist holder job status: %v", err)
	}

	// The API server stores second precision.
	queuedAt := metav1.NewTime(metav1.Now().Add(-time.Minute).Truncate(time.Second))
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "sys-queued",
			Namespace: "default",
			Labels:    map[string]string{AgentLabelKey: "cap-agent"},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "cap-agent"},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:    kubeadpv1alpha1.JobPhaseQueued,
			QueuedAt: &queuedAt,
		},
	}
	if err := r.Create(ctx, job); err != nil {
		t.Fatalf("create queued job: %v", err)
	}
	// The stale condition from the first queueing (server was not ready then).
	meta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
		Type:               kubeadpv1alpha1.ConditionTypeQueued,
		Status:             metav1.ConditionTrue,
		Reason:             kubeadpv1alpha1.ReasonAgentServerNotReady,
		Message:            "Agent \"cap-agent\" server is not ready",
		LastTransitionTime: queuedAt,
	})
	if err := r.Status().Update(ctx, job); err != nil {
		t.Fatalf("seed stale condition: %v", err)
	}
	if err := r.Get(ctx, types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, job); err != nil {
		t.Fatalf("get queued job: %v", err)
	}

	res, err := r.handleQueuedJob(ctx, job)
	if err != nil {
		t.Fatalf("handleQueuedJob failed: %v", err)
	}
	if res.RequeueAfter == 0 {
		t.Fatalf("expected a requeue while at capacity, got %+v", res)
	}
	c := meta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeQueued)
	if c == nil || c.Status != metav1.ConditionTrue {
		t.Fatalf("expected Queued condition True, got %+v", c)
	}
	if c.Reason != kubeadpv1alpha1.ReasonAgentAtCapacity {
		t.Fatalf("stale reason not refreshed: reason=%s", c.Reason)
	}
	if !c.LastTransitionTime.Equal(&queuedAt) {
		t.Fatalf("lastTransitionTime must stay stable for the FIFO order: got %v want %v", c.LastTransitionTime, queuedAt)
	}
}
