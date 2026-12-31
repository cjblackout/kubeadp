// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr/funcr"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/tools/events"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	ctrllog "sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	fakeWorker "github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

type fakePassiveClock struct {
	now time.Time
}

func (f *fakePassiveClock) Now() time.Time                  { return f.now }
func (f *fakePassiveClock) Since(t time.Time) time.Duration { return f.now.Sub(t) }
func (f *fakePassiveClock) Step(d time.Duration)            { f.now = f.now.Add(d) }

func TestJobReconcile_NonTerminalAlwaysRequeuesBounded(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	fw := fakeWorker.New("tok")
	defer fw.Close()
	alive := true
	fw.AddJob(&kubeadp.Job{
		JobID:  "wj-1",
		Status: "running",
		Live: &kubeadp.JobLiveness{
			PIDAlive:          &alive,
			PIDStartTimeMatch: &alive,
			LastActivityAt:    time.Now().UTC().Format(time.RFC3339),
		},
	})

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace", Suspend: true},
		Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
	}
	agentReady := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a2", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
		Status: kubeadpv1alpha1.AgentStatus{
			URL:    fw.URL(),
			Ready:  true,
			Worker: &kubeadpv1alpha1.WorkerStatus{Ready: true, BootID: "boot-1"},
		},
	}
	sec1 := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("a1"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("tok")},
	}
	sec2 := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("a2"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("tok")},
	}
	podRunning := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "pod-run", Namespace: "default"},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	}

	paths := []struct {
		name string
		job  *kubeadpv1alpha1.Job
	}{
		{
			name: "new job against suspended agent -> queued",
			job: &kubeadpv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{Name: "j-new-susp", Namespace: "default", UID: "u1"},
				Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a1"}},
			},
		},
		{
			name: "queued job",
			job: &kubeadpv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{Name: "j-queued", Namespace: "default", UID: "u2"},
				Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a1"}},
				Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseQueued},
			},
		},
		{
			name: "running with podName but no jobId",
			job: &kubeadpv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{Name: "j-no-id", Namespace: "default", UID: "u3", Finalizers: []string{kubeadpv1alpha1.WorkerJobFinalizer}},
				Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a2"}},
				Status: kubeadpv1alpha1.JobExecutionStatus{
					Phase:     kubeadpv1alpha1.JobPhaseRunning,
					StartTime: &metav1.Time{Time: time.Now()},
				},
			},
		},
		{
			name: "running with jobId and live worker",
			job: &kubeadpv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{Name: "j-live", Namespace: "default", UID: "u4", Finalizers: []string{kubeadpv1alpha1.WorkerJobFinalizer}},
				Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a2"}},
				Status: kubeadpv1alpha1.JobExecutionStatus{
					Phase:     kubeadpv1alpha1.JobPhaseRunning,
					JobID:     "wj-1",
					StartTime: &metav1.Time{Time: time.Now()},
				},
			},
		},
		{
			name: "running with long timeout clamps requeue <= 30s",
			job: &kubeadpv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{Name: "j-timeout", Namespace: "default", UID: "u5", Finalizers: []string{kubeadpv1alpha1.WorkerJobFinalizer}},
				Spec: kubeadpv1alpha1.JobSpec{
					AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a2"},
					Timeout:  &metav1.Duration{Duration: 2 * time.Hour},
				},
				Status: kubeadpv1alpha1.JobExecutionStatus{
					Phase:     kubeadpv1alpha1.JobPhaseRunning,
					JobID:     "wj-1",
					StartTime: &metav1.Time{Time: time.Now()},
				},
			},
		},
	}

	for _, tc := range paths {
		t.Run(tc.name, func(t *testing.T) {
			c := fake.NewClientBuilder().
				WithScheme(scheme).
				WithObjects(agent, agentReady, sec1, sec2, podRunning, tc.job).
				WithStatusSubresource(agent, agentReady, tc.job).
				Build()
			r := &JobReconciler{
				Client:   c,
				Scheme:   scheme,
				Recorder: events.NewFakeRecorder(10),
				Gate:     NewQuotaGate(),
			}
			res, err := r.Reconcile(context.Background(), ctrl.Request{
				NamespacedName: types.NamespacedName{Name: tc.job.Name, Namespace: tc.job.Namespace},
			})
			if err != nil {
				t.Fatalf("Reconcile error: %v", err)
			}
			if !res.Requeue && (res.RequeueAfter <= 0 || res.RequeueAfter > JobMaxRequeueInterval) {
				t.Fatalf("non-terminal Reconcile returned Requeue=%v RequeueAfter=%s, want Requeue or 0 < RequeueAfter <= %s",
					res.Requeue, res.RequeueAfter, JobMaxRequeueInterval)
			}
		})
	}
}

func TestEnqueueForAgentPod(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	jRunning := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "j-run", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a1"}},
		Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning},
	}
	jDone := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "j-done", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a1"}},
		Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseCompleted},
	}
	// A finished Job the worker may run again (self-terminated after a restart,
	// within the reopen window) is enqueued too: the pod change is the restart signal.
	completed := metav1.Now()
	jResumable := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "j-resumable", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a1"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseCompleted, JobID: "w-1",
			Worker:         &kubeadpv1alpha1.WorkerJobStatus{Status: "self-terminated"},
			CompletionTime: &completed,
		},
	}
	sess := &kubeadpv1alpha1.AgentSession{
		ObjectMeta: metav1.ObjectMeta{Name: "s1", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSessionSpec{AgentRef: kubeadpv1alpha1.LocalAgentReference{Name: "a1"}},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "a1-server-xyz",
			Namespace: "default",
			Labels:    getServerLabels("a1"),
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(jRunning, jDone, jResumable, sess).Build()
	jr := &JobReconciler{Client: c}
	reqs := jr.enqueueJobsForAgentPod(context.Background(), pod)
	if len(reqs) != 2 {
		t.Fatalf("expected j-run and j-resumable enqueued, got %+v", reqs)
	}
	byName := map[string]bool{}
	for _, r := range reqs {
		byName[r.Name] = true
	}
	if !byName["j-run"] || !byName["j-resumable"] {
		t.Fatalf("expected j-run and j-resumable enqueued, got %+v", reqs)
	}

	sr := &AgentSessionReconciler{Client: c}
	sreqs := sr.enqueueSessionsForAgentPod(context.Background(), pod)
	if len(sreqs) != 1 || sreqs[0].Name != "s1" {
		t.Fatalf("expected s1 enqueued, got %+v", sreqs)
	}
}

func TestJobReconcile_IdempotentNoChurn(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	fakeClk := &fakePassiveClock{now: now}

	fw := fakeWorker.New("tok")
	defer fw.Close()
	alive := true
	fw.AddJob(&kubeadp.Job{
		JobID:  "wj-idem",
		Status: "running",
		Live: &kubeadp.JobLiveness{
			PIDAlive:          &alive,
			PIDStartTimeMatch: &alive,
			LastActivityAt:    now.Add(-2 * time.Second).Format(time.RFC3339),
		},
	})

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
		Status: kubeadpv1alpha1.AgentStatus{
			URL:    fw.URL(),
			Ready:  true,
			Worker: &kubeadpv1alpha1.WorkerStatus{Ready: true, BootID: "boot-1"},
		},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("a1"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("tok")},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "pod-idem", Namespace: "default"},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning},
	}
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "j-idem",
			Namespace:  "default",
			UID:        "u-idem",
			Generation: 3,
			Finalizers: []string{kubeadpv1alpha1.WorkerJobFinalizer},
		},
		Spec: kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a1"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:     kubeadpv1alpha1.JobPhaseRunning,
			JobID:     "wj-idem",
			StartTime: &metav1.Time{Time: now.Add(-10 * time.Second)},
		},
	}

	var statusWrites atomic.Int32
	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, secret, pod, job).
		WithStatusSubresource(agent, job).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, cl client.Client, subResourceName string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				statusWrites.Add(1)
				return cl.Status().Patch(ctx, obj, patch, opts...)
			},
			SubResourceUpdate: func(ctx context.Context, cl client.Client, subResourceName string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
				statusWrites.Add(1)
				return cl.Status().Update(ctx, obj, opts...)
			},
		}).
		Build()

	r := &JobReconciler{
		Client:   c,
		Scheme:   scheme,
		Recorder: events.NewFakeRecorder(10),
		Gate:     NewQuotaGate(),
		Clock:    fakeClk,
	}

	req := ctrl.Request{NamespacedName: types.NamespacedName{Name: "j-idem", Namespace: "default"}}
	res1, err := r.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("first Reconcile: %v", err)
	}
	if res1.RequeueAfter <= 0 || res1.RequeueAfter > JobMaxRequeueInterval {
		t.Fatalf("first Reconcile RequeueAfter = %s, want (0, %s]", res1.RequeueAfter, JobMaxRequeueInterval)
	}
	writesAfterFirst := statusWrites.Load()
	if writesAfterFirst == 0 {
		t.Fatalf("expected at least 1 status write on first Reconcile")
	}

	// Second Reconcile 5s later with unchanged observations must be a no-op (0 status writes).
	fakeClk.Step(5 * time.Second)
	res2, err := r.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("second Reconcile: %v", err)
	}
	if res2.RequeueAfter <= 0 || res2.RequeueAfter > JobMaxRequeueInterval {
		t.Fatalf("second Reconcile RequeueAfter = %s, want (0, %s]", res2.RequeueAfter, JobMaxRequeueInterval)
	}
	if statusWrites.Load() != writesAfterFirst {
		t.Fatalf("expected 0 status writes on second Reconcile (no churn), got %d -> %d", writesAfterFirst, statusWrites.Load())
	}

	var updated kubeadpv1alpha1.Job
	if err := c.Get(context.Background(), req.NamespacedName, &updated); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if updated.Status.ObservedGeneration != 3 {
		t.Fatalf("Status.ObservedGeneration = %d, want 3", updated.Status.ObservedGeneration)
	}
	cond := meta.FindStatusCondition(updated.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable)
	if cond == nil || cond.ObservedGeneration != 3 {
		t.Fatalf("expected WorkerReachable condition ObservedGeneration=3, got %+v", cond)
	}
}

func TestShouldFetchRunningMetaEvictsStaleEntries(t *testing.T) {
	r := &JobReconciler{}
	now := time.Now()

	if !r.shouldFetchRunningMeta("gone-uid", now) {
		t.Fatal("expected the first fetch to be allowed")
	}
	if !r.shouldFetchRunningMeta("live-uid", now) {
		t.Fatal("expected the first fetch to be allowed")
	}

	// The "gone-uid" Job is deleted and never synced again; after the stale
	// window its entry must be evicted so the map does not grow forever.
	sweepAt := now.Add(runningMetaFetchStale + time.Second)
	r.shouldFetchRunningMeta("live-uid", sweepAt)

	r.metaFetchMu.Lock()
	_, gone := r.lastMetaFetch["gone-uid"]
	_, live := r.lastMetaFetch["live-uid"]
	r.metaFetchMu.Unlock()
	if gone {
		t.Errorf("stale entry of a deleted Job was not evicted")
	}
	if !live {
		t.Errorf("recent entry of a running Job was evicted")
	}
}

func TestShouldFetchRunningMetaKeepsRecentEntries(t *testing.T) {
	r := &JobReconciler{}
	now := time.Now()

	if !r.shouldFetchRunningMeta("live-uid", now) {
		t.Fatal("expected the first fetch to be allowed")
	}
	// A running Job is re-queued at most every 30s and re-enqueued periodically,
	// so an entry seen minutes ago is still live and must not be evicted.
	r.shouldFetchRunningMeta("other-uid", now.Add(2*time.Minute))

	r.metaFetchMu.Lock()
	_, ok := r.lastMetaFetch["live-uid"]
	r.metaFetchMu.Unlock()
	if !ok {
		t.Errorf("recent entry was evicted: %+v", r.lastMetaFetch)
	}
}

// The end of a run is found by the sync with the agent: it is logged like every
// other phase, and the clean-up of the Job follows.
func TestJobReconcile_EndOfTheRunIsLoggedAndFollowedUp(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	fw := fakeWorker.New("tok")
	defer fw.Close()
	fw.AddJob(&kubeadp.Job{JobID: "wj-end", Status: "done"})
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a1", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{WorkspaceDir: "/workspace"},
		Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true, Worker: &kubeadpv1alpha1.WorkerStatus{Ready: true, BootID: "boot-1"}},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("a1"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("tok")},
	}
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "j-end", Namespace: "default", UID: "u-end", Finalizers: []string{kubeadpv1alpha1.WorkerJobFinalizer}},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a1"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:     kubeadpv1alpha1.JobPhaseRunning,
			JobID:     "wj-end",
			StartTime: &metav1.Time{Time: time.Now().Add(-time.Minute)},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret, job).
		WithStatusSubresource(&kubeadpv1alpha1.Job{}, &kubeadpv1alpha1.Agent{}).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme, Recorder: events.NewFakeRecorder(20)}

	var lines []string
	logger := funcr.New(func(_, args string) { lines = append(lines, args) }, funcr.Options{})
	ctx := ctrllog.IntoContext(context.Background(), logger)
	req := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "default", Name: "j-end"}}
	ended := func() int {
		n := 0
		for _, l := range lines {
			if strings.Contains(l, "phase changed") && strings.Contains(l, `"phase"="Completed"`) {
				n++
			}
		}
		return n
	}
	for i := 0; i < 5 && ended() == 0; i++ {
		res, err := r.Reconcile(ctx, req)
		if err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
		if ended() > 0 && res.RequeueAfter <= 0 {
			t.Fatal("nothing follows the end of the job")
		}
	}
	if phase := getTestJob(t, cl, "j-end").Status.Phase; phase != kubeadpv1alpha1.JobPhaseCompleted {
		t.Fatalf("phase = %s, want Completed", phase)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("Reconcile after the end: %v", err)
	}
	if n := ended(); n != 1 {
		t.Fatalf("the end of the job is logged %d times, want once: %v", n, lines)
	}
}
