// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/go-logr/logr"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	fakeWorker "github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

func getTestJob(t *testing.T, cl client.Client, name string) *kubeadpv1alpha1.Job {
	t.Helper()
	var j kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), types.NamespacedName{Name: name, Namespace: "default"}, &j); err != nil {
		t.Fatalf("getTestJob(%s): %v", name, err)
	}
	return &j
}

func toBoolPtr(b bool) *bool { return &b }

func TestJobSyncTransitions(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	fw := fakeWorker.New("token-xyz")
	defer fw.Close()

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Status: kubeadpv1alpha1.AgentStatus{
			URL:   fw.URL(),
			Ready: true,
		},
	}

	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      KubeadpSecretName("test-agent"),
			Namespace: "default",
		},
		Data: map[string][]byte{
			KubeadpAPITokenKey: []byte("token-xyz"),
		},
	}

	// Test 1: Running state syncing todo, permissions and worker reachable
	jobID := "job-running-1"
	fw.AddJob(&kubeadp.Job{
		JobID:  jobID,
		Status: "running",
		Engine: "antigravity",
	})
	fw.SetTodos(jobID, []kubeadp.TodoItem{
		{Content: "Implement sync", Status: "in_progress"},
	})

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "job-1",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			JobID: jobID,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{
				Status: "running",
			},
		},
	}

	client := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).WithObjects(agent, secret, job).Build()
	reconciler := &JobReconciler{
		Client: client,
		Scheme: scheme,
	}

	res, err := reconciler.syncWorkerJob(context.Background(), job)
	if err != nil {
		t.Fatalf("syncWorkerJob returned error: %v", err)
	}
	if res.RequeueAfter != 5*time.Second {
		t.Errorf("expected 5s requeue for running job, got %v", res.RequeueAfter)
	}

	gotRunning := getTestJob(t, client, "job-1")
	if len(gotRunning.Status.Worker.Todo) != 1 || gotRunning.Status.Worker.Todo[0].Content != "Implement sync" {
		t.Errorf("unexpected todos: %+v", gotRunning.Status.Worker.Todo)
	}

	// Test 2: Terminal done with result and diff stat
	jobIDDone := "job-done-1"
	fw.AddJob(&kubeadp.Job{
		JobID:  jobIDDone,
		Status: "done",
		Engine: "antigravity",
	})
	fw.SetResult(jobIDDone, &kubeadp.JobResult{
		JobID:    jobIDDone,
		Status:   "done",
		Response: "all good",
		Usage: &kubeadp.JobUsage{
			InputTokens:  100,
			OutputTokens: 200,
			Cost:         0.015,
		},
	})
	fw.SetDiff(jobIDDone, "2 files changed, 10 insertions(+), 2 deletions(-)")

	jobDone := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "job-done",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			JobID: jobIDDone,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{
				Status: "running",
			},
		},
	}
	_ = client.Create(context.Background(), jobDone)

	res, err = reconciler.syncWorkerJob(context.Background(), jobDone)
	if err != nil {
		t.Fatalf("syncWorkerJob done returned error: %v", err)
	}
	if res.RequeueAfter != 0 {
		t.Errorf("expected no requeue for terminal job, got %v", res.RequeueAfter)
	}
	gotDone := getTestJob(t, client, "job-done")
	if gotDone.Status.Phase != kubeadpv1alpha1.JobPhaseCompleted {
		t.Errorf("expected phase Completed, got %s", gotDone.Status.Phase)
	}
	if gotDone.Status.Worker.Diff == nil || gotDone.Status.Worker.Diff.Files != 2 || gotDone.Status.Worker.Diff.Additions != 10 {
		t.Errorf("expected parsed diff stat files=2 adds=10, got %+v", gotDone.Status.Worker.Diff)
	}
	if gotDone.Status.Session == nil || gotDone.Status.Session.Summary == nil || gotDone.Status.Session.Summary.TokenUsage.Input != 100 {
		t.Errorf("expected session token usage summary, got %+v", gotDone.Status.Session)
	}

	// Test 3: Lost job (404 from worker)
	jobLost := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "job-lost",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			JobID: "nonexistent-job-404",
			Worker: &kubeadpv1alpha1.WorkerJobStatus{
				Status: "running",
			},
		},
	}
	_ = client.Create(context.Background(), jobLost)

	_, err = reconciler.syncWorkerJob(context.Background(), jobLost)
	if err != nil {
		t.Fatalf("syncWorkerJob lost returned error: %v", err)
	}
	gotLost := getTestJob(t, client, "job-lost")
	if gotLost.Status.Worker.Status != "lost" {
		t.Errorf("expected job status 'lost', got %s", gotLost.Status.Worker.Status)
	}

	// Test 4: Unreachable worker sets WorkerReachable=False and does not fail job
	agentBroken := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "broken-agent",
			Namespace: "default",
		},
		Status: kubeadpv1alpha1.AgentStatus{
			URL:   "http://127.0.0.1:59999", // closed port
			Ready: true,
		},
	}
	_ = client.Create(context.Background(), agentBroken)
	brokenSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("broken-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("token")},
	}
	_ = client.Create(context.Background(), brokenSecret)

	jobUnreach := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "job-unreach",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "broken-agent"},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			JobID: "some-job",
			Worker: &kubeadpv1alpha1.WorkerJobStatus{
				Status: "running",
			},
		},
	}
	_ = client.Create(context.Background(), jobUnreach)

	res, err = reconciler.syncWorkerJob(context.Background(), jobUnreach)
	if err != nil {
		t.Fatalf("syncWorkerJob unreachable should not return error, got: %v", err)
	}
	if res.RequeueAfter != 10*time.Second {
		t.Errorf("expected 10s backoff for unreachable worker, got %v", res.RequeueAfter)
	}
	gotUnreach := getTestJob(t, client, "job-unreach")
	foundWorkerReachableFalse := false
	for _, c := range gotUnreach.Status.Conditions {
		if c.Type == kubeadpv1alpha1.ConditionTypeWorkerReachable && c.Status == metav1.ConditionFalse {
			foundWorkerReachableFalse = true
		}
	}
	if !foundWorkerReachableFalse {
		t.Errorf("expected WorkerReachable=False condition on unreachable worker, got: %+v", gotUnreach.Status.Conditions)
	}
	if gotUnreach.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Errorf("job phase must not change on unreachable worker, got: %s", gotUnreach.Status.Phase)
	}
}

// The API server rejects a status write whose condition reason does not match the CRD pattern; a Job
// whose terminal status write is rejected stays Running and keeps its concurrency slot. Every terminal
// worker status (including quota-exhausted and self-terminated, which contain hyphens) must map to a
// valid reason.
func TestTerminalWorkerStatusesMapToReasonsTheCRDAccepts(t *testing.T) {
	reasonRE := regexp.MustCompile(`^[A-Za-z]([A-Za-z0-9_,:]*[A-Za-z0-9_])?$`)
	for _, status := range []string{"done", "failed", "self-terminated", "incomplete", "quota-exhausted", "killed"} {
		job := &kubeadpv1alpha1.Job{}
		mapWorkerStatusToJobOutcome(job, status)
		if len(job.Status.Conditions) == 0 {
			t.Fatalf("%s: no condition set", status)
		}
		for _, c := range job.Status.Conditions {
			if !reasonRE.MatchString(c.Reason) {
				t.Errorf("%s: reason %q of condition %s is rejected by the API server", status, c.Reason, c.Type)
			}
		}
	}
	for in, want := range map[string]string{"quota-exhausted": "QuotaExhausted", "self-terminated": "SelfTerminated", "some-new_status": "SomeNewStatus", "9x": "X", "": "Unknown", "--": "Unknown"} {
		if got := workerStatusReason(in); got != want || !reasonRE.MatchString(got) {
			t.Errorf("workerStatusReason(%q) = %q, want %q", in, got, want)
		}
	}
	for _, r := range []string{kubeadpv1alpha1.ReasonJobFailed, kubeadpv1alpha1.ReasonJobIncomplete, kubeadpv1alpha1.ReasonJobQuotaExhausted, kubeadpv1alpha1.ReasonJobKilled, kubeadpv1alpha1.ReasonJobSelfTerminated, kubeadpv1alpha1.ReasonJobLost} {
		if !reasonRE.MatchString(r) {
			t.Errorf("reason constant %q is not a valid condition reason", r)
		}
	}
}

// A transient problem in the worker sync (Agent not visible yet, no URL) must requeue: returning
// without a requeue leaves a Job whose worker job has finished stuck Running until something touches it.
func TestSyncWorkerJobRequeuesOnTransientProblems(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
		Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "w-1"},
	}
	for name, objs := range map[string][]client.Object{
		"agent not found": {job},
		"agent without URL": {job, &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
		}},
	} {
		t.Run(name, func(t *testing.T) {
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(objs...).Build()
			r := &JobReconciler{Client: cl, Scheme: scheme}
			var got kubeadpv1alpha1.Job
			if err := cl.Get(context.Background(), types.NamespacedName{Name: "j", Namespace: "default"}, &got); err != nil {
				t.Fatal(err)
			}
			res, err := r.syncWorkerJob(context.Background(), &got)
			if err != nil {
				t.Fatal(err)
			}
			if res.RequeueAfter <= 0 {
				t.Fatalf("expected a requeue, got %+v", res)
			}
		})
	}
}

// The first worker call can fail (the worker restarts, a rollout). The status written then must not
// carry an empty worker.status: the CRD enum rejects it, the write fails on every retry and the Job
// stays Running, holding its concurrency slot, until something touches it.
// A Job whose referenced Agent no longer exists must fail with reason AgentNotFound once the
// missing window exceeds the grace period, instead of retrying forever.
func TestSyncWorkerJobFailsMissingAgentBeyondGrace(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	old := metav1.NewTime(time.Now().Add(-10 * time.Minute))
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "j",
			Namespace:         "default",
			CreationTimestamp: old,
		},
		Spec: kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "gone"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			JobID: "w-1",
			Conditions: []metav1.Condition{{
				// The Agent was first observed missing 10 minutes ago; only the
				// dedicated AgentAvailable condition anchors the window, not the
				// CreationTimestamp of the Job.
				Type:               kubeadpv1alpha1.ConditionTypeAgentAvailable,
				Status:             metav1.ConditionFalse,
				Reason:             kubeadpv1alpha1.ReasonAgentNotFound,
				LastTransitionTime: old,
			}},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).WithObjects(job).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}
	var got kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), types.NamespacedName{Name: "j", Namespace: "default"}, &got); err != nil {
		t.Fatal(err)
	}
	if _, err := r.syncWorkerJob(context.Background(), &got); err != nil {
		t.Fatal(err)
	}
	if err := cl.Get(context.Background(), types.NamespacedName{Name: "j", Namespace: "default"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != kubeadpv1alpha1.JobPhaseFailed {
		t.Fatalf("phase = %q, want Failed", got.Status.Phase)
	}
	if got.Status.Worker == nil || got.Status.Worker.Status != "lost" {
		t.Fatalf("worker status = %+v, want lost", got.Status.Worker)
	}
	c := meta.FindStatusCondition(got.Status.Conditions, kubeadpv1alpha1.ConditionTypeReady)
	if c == nil || c.Status != metav1.ConditionFalse || c.Reason != kubeadpv1alpha1.ReasonAgentNotFound {
		t.Fatalf("ready condition = %+v, want False/AgentNotFound", c)
	}
	if got.Status.CompletionTime == nil {
		t.Fatalf("completion time not set")
	}
}

// TestSyncWorkerJobMissingWithinGraceUsesFirstObservationAnchors the missing window
// at the first observation (the AgentAvailable condition's LastTransitionTime), NOT
// at the Job's creation time: an old Job that has been Running for an hour is not
// failed the moment its Agent disappears, and a Ready condition that was already
// False for an unrelated long time does not anchor the window either.
func TestSyncWorkerJobMissingWithinGraceUsesFirstObservationAnchor(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	created := metav1.NewTime(time.Now().Add(-1 * time.Hour))
	readyFalseLong := metav1.NewTime(time.Now().Add(-1 * time.Hour))
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "j",
			Namespace:         "default",
			CreationTimestamp: created,
		},
		Spec: kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "gone"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			JobID: "w-1",
			Conditions: []metav1.Condition{
				// Ready was already False for an hour for an unrelated reason; this
				// must NOT anchor the missing window.
				{
					Type:               kubeadpv1alpha1.ConditionTypeReady,
					Status:             metav1.ConditionFalse,
					Reason:             "SomethingElse",
					LastTransitionTime: readyFalseLong,
				},
				// The Agent was first observed missing just now (no AgentAvailable
				// condition yet, or one freshly set): within the grace period.
			},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).WithObjects(job).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}

	// First reconcile: the AgentAvailable condition is absent, so the window is
	// anchored at now and the Job stays Running (requeued), NOT immediately failed
	// despite the one-hour-old CreationTimestamp.
	var got kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), types.NamespacedName{Name: "j", Namespace: "default"}, &got); err != nil {
		t.Fatal(err)
	}
	res, err := r.syncWorkerJob(context.Background(), &got)
	if err != nil {
		t.Fatal(err)
	}
	if res.RequeueAfter <= 0 {
		t.Fatalf("expected a requeue while the Agent is missing within the grace window, got %+v", res)
	}
	if err := cl.Get(context.Background(), types.NamespacedName{Name: "j", Namespace: "default"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Fatalf("phase = %q, want Running (not failed yet)", got.Status.Phase)
	}
	if c := meta.FindStatusCondition(got.Status.Conditions, kubeadpv1alpha1.ConditionTypeAgentAvailable); c == nil || c.Status != metav1.ConditionFalse {
		t.Fatalf("expected AgentAvailable=False anchored at first observation, got %+v", c)
	}

	// Agent comes back: the next reconcile clears AgentAvailable to True and the
	// Job goes on (remains Running). Give the Job a recent StartTime so the
	// worker-unreachable window is anchored there (a real running Job carries one),
	// not at the one-hour-old CreationTimestamp.
	recent := metav1.NewTime(time.Now())
	got.Status.StartTime = &recent
	back := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "gone",
			Namespace: "default",
		},
		Status: kubeadpv1alpha1.AgentStatus{
			URL:   "http://gone:4096",
			Ready: true,
		},
	}
	goneSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("gone"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("token")},
	}
	cl2 := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).WithObjects(got.DeepCopy(), back, goneSecret).Build()
	r2 := &JobReconciler{Client: cl2, Scheme: scheme}
	if err := cl2.Get(context.Background(), types.NamespacedName{Name: "j", Namespace: "default"}, &got); err != nil {
		t.Fatal(err)
	}
	if _, err := r2.syncWorkerJob(context.Background(), &got); err != nil {
		t.Fatal(err)
	}
	if err := cl2.Get(context.Background(), types.NamespacedName{Name: "j", Namespace: "default"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Fatalf("phase = %q, want Running after the Agent came back", got.Status.Phase)
	}
	if c := meta.FindStatusCondition(got.Status.Conditions, kubeadpv1alpha1.ConditionTypeAgentAvailable); c == nil || c.Status != metav1.ConditionTrue {
		t.Fatalf("expected AgentAvailable=True after the Agent came back, got %+v", c)
	}
}

func TestWorkerSyncNeverWritesAnEmptyWorkerStatus(t *testing.T) {
	fw, scheme, objs := lifecycleFixture(t)
	fw.AddJob(&kubeadp.Job{JobID: "w-1", Status: "running", Engine: "opencode"})
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
		Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "w-1"},
	}
	enum := map[string]bool{"running": true, "done": true, "failed": true, "self-terminated": true, "killed": true, "incomplete": true, "quota-exhausted": true, "lost": true}
	var written []*kubeadpv1alpha1.Job
	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourceUpdate: func(ctx context.Context, c client.Client, sub string, obj client.Object, opts ...client.SubResourceUpdateOption) error {
				if j, ok := obj.(*kubeadpv1alpha1.Job); ok {
					written = append(written, j.DeepCopy())
				}
				return c.SubResource(sub).Update(ctx, obj, opts...)
			},
			SubResourcePatch: func(ctx context.Context, c client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				if j, ok := obj.(*kubeadpv1alpha1.Job); ok {
					written = append(written, j.DeepCopy())
				}
				return c.SubResource(sub).Patch(ctx, obj, patch, opts...)
			},
		}).WithObjects(append(objs, job)...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}
	key := types.NamespacedName{Name: "j", Namespace: "default"}
	sync := func() {
		var j kubeadpv1alpha1.Job
		if err := cl.Get(context.Background(), key, &j); err != nil {
			t.Fatal(err)
		}
		if _, err := r.syncWorkerJob(context.Background(), &j); err != nil {
			t.Fatal(err)
		}
	}

	fw.Close() // the worker is unreachable on the first call
	sync()
	if len(written) == 0 {
		t.Fatal("the WorkerReachable=False condition should have been written")
	}
	for _, j := range written {
		if j.Status.Worker != nil && !enum[j.Status.Worker.Status] && j.Status.Worker.Status != "" {
			t.Fatalf("invalid worker status written: %q", j.Status.Worker.Status)
		}
		if j.Status.Worker != nil && j.Status.Worker.Status == "" && j.Status.Worker.Engine == "" && j.Status.Worker.LastAction == nil {
			t.Fatalf("an empty worker object was written: %+v", j.Status.Worker)
		}
	}
	var got kubeadpv1alpha1.Job
	_ = cl.Get(context.Background(), key, &got)
	if c := meta.FindStatusCondition(got.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable); c == nil || c.Status != metav1.ConditionFalse {
		t.Fatalf("WorkerReachable=False expected: %+v", got.Status.Conditions)
	}
}

func TestParseDiffStatVariants(t *testing.T) {
	// 1. JSON
	jsonPayload := `{"files":[{"status":"M","size":123,"path":"pkg/main.go"},{"status":"A","size":45,"path":"pkg/util.go"}]}`
	st1 := parseDiffStat(jsonPayload)
	if st1 == nil || st1.Files != 2 {
		t.Fatalf("expected 2 files from JSON diff stat, got %+v", st1)
	}

	// 2. STATUS  SIZE  PATH text
	textPayload := "M   123  pkg/main.go\nA    45  pkg/util.go\nD     0  old.go\n"
	st2 := parseDiffStat(textPayload)
	if st2 == nil || st2.Files != 3 {
		t.Fatalf("expected 3 files from STATUS SIZE PATH, got %+v", st2)
	}

	// 3. Git diff summary
	gitSummary := "3 files changed, 25 insertions(+), 5 deletions(-)"
	st3 := parseDiffStat(gitSummary)
	if st3 == nil || st3.Files != 3 || st3.Additions != 25 || st3.Deletions != 5 {
		t.Fatalf("expected 3 files, 25 adds, 5 dels from git summary, got %+v", st3)
	}
}

func TestAgentWorkerReachableConditionGatesJobProbe(t *testing.T) {
	fw, scheme, objs := lifecycleFixture(t)
	// The worker is up and the job exists, but the Agent's WorkerReachable
	// condition (owned by worker_sync) says unreachable. The Job controller must
	// NOT probe the worker directly; it must defer to the condition and surface
	// its own WorkerReachable=False.
	fw.AddJob(&kubeadp.Job{JobID: "w-1", Status: "running", Engine: "antigravity"})

	agent := objs[0].(*kubeadpv1alpha1.Agent)
	agent.Status.Conditions = []metav1.Condition{
		{
			Type:               kubeadpv1alpha1.ConditionTypeWorkerReachable,
			Status:             metav1.ConditionFalse,
			Reason:             kubeadpv1alpha1.ReasonWorkerUnreachable,
			LastTransitionTime: metav1.NewTime(time.Now().Add(-time.Minute)),
		},
	}

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "j-gated", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			JobID: "w-1",
			Worker: &kubeadpv1alpha1.WorkerJobStatus{
				Status: "running",
				BootID: "boot-1",
			},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).WithObjects(append(objs, job)...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}

	if _, err := r.syncWorkerJob(context.Background(), job); err != nil {
		t.Fatalf("syncWorkerJob error: %v", err)
	}
	got := getTestJob(t, cl, "j-gated")
	// The job's own WorkerReachable condition must be False, derived from the
	// Agent condition, with the deferral message.
	c := meta.FindStatusCondition(got.Status.Conditions, kubeadpv1alpha1.ConditionTypeWorkerReachable)
	if c == nil || c.Status != metav1.ConditionFalse {
		t.Fatalf("expected WorkerReachable=False on job, got %+v", c)
	}
	if !strings.Contains(c.Message, "agent reports worker unreachable") {
		t.Fatalf("expected deferral message in condition, got %q", c.Message)
	}
	// Crucially the worker status must NOT be mirrored from the worker (no probe).
	if got.Status.Worker != nil && got.Status.Worker.Engine != "" {
		t.Fatalf("worker state should not be mirrored while agent reports unreachable: %+v", got.Status.Worker)
	}
}

// An unreachable worker says nothing about the job: it is never given up as lost.
func TestUnreachableWorkerNeverMarksJobLost(t *testing.T) {
	fw, scheme, objs := lifecycleFixture(t)
	agent := objs[0].(*kubeadpv1alpha1.Agent)
	agent.Status.Ready = false
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "j-unreach", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			JobID: "w-1",
			Conditions: []metav1.Condition{
				{
					Type:               kubeadpv1alpha1.ConditionTypeWorkerReachable,
					Status:             metav1.ConditionFalse,
					Reason:             kubeadpv1alpha1.ReasonWorkerUnreachable,
					LastTransitionTime: metav1.NewTime(time.Now().Add(-6 * time.Minute)), // 6 mins ago (> 5m grace)
				},
			},
		},
	}

	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).WithObjects(append(objs, job)...).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}
	fw.Close()

	var j kubeadpv1alpha1.Job
	_ = cl.Get(context.Background(), types.NamespacedName{Name: "j-unreach", Namespace: "default"}, &j)
	_, err := r.syncWorkerJob(context.Background(), &j)
	if err != nil {
		t.Fatalf("syncWorkerJob error: %v", err)
	}

	var got kubeadpv1alpha1.Job
	_ = cl.Get(context.Background(), types.NamespacedName{Name: "j-unreach", Namespace: "default"}, &got)
	if got.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Fatalf("expected phase Running, got %s", got.Status.Phase)
	}
	if meta.IsStatusConditionTrue(got.Status.Conditions, kubeadpv1alpha1.ConditionTypeJobLost) {
		t.Fatalf("the job must not be lost: %+v", got.Status.Conditions)
	}
}

// A worktree that is cleaned after a job reports its commits must not wipe the
// commit/commits the operator already recorded: the mirror only overwrites on a
// non-empty value, so an empty report keeps the last known value.
func TestJobSyncKeepsLastKnownCommitWhenWorktreeCleaned(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	fw := fakeWorker.New("token-xyz")
	defer fw.Close()

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("test-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("token-xyz")},
	}

	jobID := "job-keep-commit"
	finishedAt := "2026-01-01T00:00:00Z"
	fw.AddJob(&kubeadp.Job{
		JobID:          jobID,
		Status:         "running",
		Engine:         "antigravity",
		Commit:         "abc123",
		Commits:        []string{"abc123"},
		ElapsedSeconds: 5,
		FinishedAt:     finishedAt,
	})

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-keep", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:  kubeadpv1alpha1.JobPhaseRunning,
			JobID:  jobID,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "running"},
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&kubeadpv1alpha1.Job{}).
		WithObjects(agent, secret, job).
		Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}

	if _, err := r.syncWorkerJob(context.Background(), job); err != nil {
		t.Fatalf("first syncWorkerJob error: %v", err)
	}
	got := getTestJob(t, cl, "job-keep")
	if got.Status.Worker == nil {
		t.Fatalf("worker status nil after first sync")
	}
	if got.Status.Worker.Commit != "abc123" || len(got.Status.Worker.Commits) != 1 || got.Status.Worker.Commits[0] != "abc123" {
		t.Fatalf("first sync: commit not mirrored, got Commit=%q Commits=%v", got.Status.Worker.Commit, got.Status.Worker.Commits)
	}
	if got.Status.Worker.ElapsedSeconds != 5 {
		t.Fatalf("first sync: ElapsedSeconds = %d, want 5", got.Status.Worker.ElapsedSeconds)
	}
	if got.Status.Worker.FinishedAt == nil {
		t.Fatalf("first sync: FinishedAt not set")
	}

	// Simulate the worktree being cleaned: the worker now reports no commit
	// (and no finished time on the cleaned path), but the job is still tracked.
	fw.AddJob(&kubeadp.Job{
		JobID:  jobID,
		Status: "running",
		Engine: "antigravity",
	})

	// Re-read so the second sync starts from the recorded status.
	var fresh kubeadpv1alpha1.Job
	_ = cl.Get(context.Background(), types.NamespacedName{Name: "job-keep", Namespace: "default"}, &fresh)
	if _, err := r.syncWorkerJob(context.Background(), &fresh); err != nil {
		t.Fatalf("second syncWorkerJob error: %v", err)
	}

	got = getTestJob(t, cl, "job-keep")
	if got.Status.Worker == nil {
		t.Fatalf("worker status nil after second sync")
	}
	if got.Status.Worker.Commit != "abc123" || len(got.Status.Worker.Commits) != 1 || got.Status.Worker.Commits[0] != "abc123" {
		t.Fatalf("second sync: last known commit was clobbered by an empty report, got Commit=%q Commits=%v", got.Status.Worker.Commit, got.Status.Worker.Commits)
	}
	if got.Status.Worker.ElapsedSeconds != 5 {
		t.Fatalf("second sync: ElapsedSeconds clobbered, = %d", got.Status.Worker.ElapsedSeconds)
	}
	if got.Status.Worker.FinishedAt == nil {
		t.Fatalf("second sync: FinishedAt clobbered to nil")
	}
}

func TestStallRetryOutcome(t *testing.T) {
	cases := []struct {
		name           string
		stallPhase     string
		stallAttempt   int32
		retryStatus    int
		retryBody      string
		wantJobPhase   kubeadpv1alpha1.JobPhase
		wantStallPhase string
		wantReason     string
	}{
		{
			name:           "retry impossible (4xx) aborts as Failed/JobStalled",
			stallPhase:     StallPhaseRestarting,
			stallAttempt:   1,
			retryStatus:    http.StatusBadRequest,
			retryBody:      `{"code":"retry_no_conversation","error":"no conversation ID"}`,
			wantJobPhase:   kubeadpv1alpha1.JobPhaseFailed,
			wantStallPhase: StallPhaseAborted,
			wantReason:     kubeadpv1alpha1.ReasonJobStalled,
		},
		{
			name:           "transient error keeps retrying",
			stallPhase:     StallPhaseRestarting,
			stallAttempt:   1,
			retryStatus:    http.StatusServiceUnavailable,
			retryBody:      `{"code":"unavailable","error":"try again"}`,
			wantJobPhase:   kubeadpv1alpha1.JobPhaseRunning,
			wantStallPhase: StallPhaseWaiting,
		},
		{
			name:           "retries exhausted aborts as Failed/JobStalled",
			stallPhase:     StallPhaseAborted,
			stallAttempt:   2,
			wantJobPhase:   kubeadpv1alpha1.JobPhaseFailed,
			wantStallPhase: StallPhaseAborted,
			wantReason:     kubeadpv1alpha1.ReasonJobStalled,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var retryHits atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/kill") {
					w.WriteHeader(http.StatusOK)
					return
				}
				if strings.HasSuffix(r.URL.Path, "/retry") {
					retryHits.Add(1)
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(tc.retryStatus)
					_, _ = w.Write([]byte(tc.retryBody))
					return
				}
				w.WriteHeader(http.StatusNotFound)
			}))
			defer srv.Close()

			r := &JobReconciler{}
			job := &kubeadpv1alpha1.Job{}
			job.Status.Phase = kubeadpv1alpha1.JobPhaseRunning

			in := JobStateInput{JobID: "job-1"}
			dec := JobStateDecision{
				Kind:         JobDecisionStalled,
				StallPhase:   tc.stallPhase,
				StallAttempt: tc.stallAttempt,
				StallMessage: "job stalled",
				StallAct:     true,
			}
			wc, err := kubeadp.New(srv.URL, "")
			if err != nil {
				t.Fatalf("kubeadp.New: %v", err)
			}

			r.syncStallStatus(context.Background(), job, in, dec, wc, logr.Discard())

			if tc.stallPhase == StallPhaseRestarting && retryHits.Load() == 0 {
				t.Fatalf("expected /retry handler to be called")
			}

			if job.Status.Phase != tc.wantJobPhase {
				t.Fatalf("Phase = %q, want %q", job.Status.Phase, tc.wantJobPhase)
			}
			if job.Status.Stall == nil || job.Status.Stall.Phase != tc.wantStallPhase {
				t.Fatalf("Stall.Phase = %v, want %q", job.Status.Stall, tc.wantStallPhase)
			}
			if tc.wantReason != "" {
				var found bool
				for _, cond := range job.Status.Conditions {
					if cond.Type == kubeadpv1alpha1.ConditionTypeSucceeded && cond.Reason == tc.wantReason {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("expected Succeeded condition with reason %q, got %+v", tc.wantReason, job.Status.Conditions)
				}
			}
		})
	}
}

// TestMirrorClearsStaleWorkerFields ensures the worker's live view is the source of truth: a new
// run (retry/restart) clears the previous run's stale FinishedAt/ElapsedSeconds/Live/Reason instead
// of keeping them (the bug where an ended job kept pidAlive=true and a past finishedAt).
func TestMirrorClearsStaleWorkerFields(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	staleFinished, _ := time.Parse(time.RFC3339, "2026-12-01T12:43:34Z")
	newStarted, _ := time.Parse(time.RFC3339, "2026-12-01T13:45:07Z")

	newJob := func(name, jobID string, worker *kubeadpv1alpha1.WorkerJobStatus) *kubeadpv1alpha1.Job {
		return &kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"},
			Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"}},
			Status: kubeadpv1alpha1.JobExecutionStatus{
				Phase:  kubeadpv1alpha1.JobPhaseRunning,
				JobID:  jobID,
				Worker: worker,
			},
		}
	}

	// Scenario A: a running job (new run after a retry) must clear the previous run's stale
	// terminal fields while reflecting the worker's current live/elapsed truth.
	fwA := fakeWorker.New("token-xyz")
	defer fwA.Close()
	jobIDA := "jobA"
	fwA.AddJob(&kubeadp.Job{
		JobID:          jobIDA,
		Status:         "running",
		Engine:         "antigravity",
		StartedAt:      newStarted.Format(time.RFC3339),
		ElapsedSeconds: 12,
		Live:           &kubeadp.JobLiveness{PIDAlive: toBoolPtr(true)},
	})
	agentA := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Status:     kubeadpv1alpha1.AgentStatus{URL: fwA.URL(), Ready: true},
	}
	secretA := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("test-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("token-xyz")},
	}
	jobA := newJob("job-a", jobIDA, &kubeadpv1alpha1.WorkerJobStatus{
		Status:         "running",
		FinishedAt:     &metav1.Time{Time: staleFinished},
		ElapsedSeconds: 371,
		StartedAt:      &metav1.Time{Time: staleFinished},
		Live:           &kubeadpv1alpha1.WorkerJobLiveness{PIDAlive: toBoolPtr(true)},
		Reason:         "old run reason",
	})
	clientA := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).WithObjects(agentA, secretA, jobA).Build()
	if _, err := (&JobReconciler{Client: clientA, Scheme: scheme}).syncWorkerJob(context.Background(), jobA); err != nil {
		t.Fatalf("scenario A: %v", err)
	}
	gotA := getTestJob(t, clientA, "job-a")
	if gotA.Status.Worker.FinishedAt != nil {
		t.Errorf("scenario A: running job kept stale FinishedAt %v, want nil", gotA.Status.Worker.FinishedAt)
	}
	if gotA.Status.Worker.ElapsedSeconds != 12 {
		t.Errorf("scenario A: ElapsedSeconds = %d, want 12", gotA.Status.Worker.ElapsedSeconds)
	}
	if gotA.Status.Worker.Live == nil || gotA.Status.Worker.Live.PIDAlive == nil || !*gotA.Status.Worker.Live.PIDAlive {
		t.Errorf("scenario A: running job Live not mirrored, got %+v", gotA.Status.Worker.Live)
	}
	if gotA.Status.Worker.Reason != "" {
		t.Errorf("scenario A: running job kept stale Reason %q, want empty", gotA.Status.Worker.Reason)
	}

	// Scenario B: a terminal job (reports live:null, elapsed 0, empty reason) must clear the stale
	// running fields and surface the new terminal reason.
	fwB := fakeWorker.New("token-xyz")
	defer fwB.Close()
	jobIDB := "jobB"
	fwB.AddJob(&kubeadp.Job{
		JobID:     jobIDB,
		Status:    "failed",
		Engine:    "antigravity",
		Reason:    "interrupted by worker restart",
		StartedAt: newStarted.Format(time.RFC3339),
		// FinishedAt/ElapsedSeconds/Live left unset: the terminal job reports live:null and no elapsed.
	})
	agentB := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Status:     kubeadpv1alpha1.AgentStatus{URL: fwB.URL(), Ready: true},
	}
	secretB := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("test-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("token-xyz")},
	}
	jobB := newJob("job-b", jobIDB, &kubeadpv1alpha1.WorkerJobStatus{
		Status:         "running",
		FinishedAt:     &metav1.Time{Time: staleFinished},
		ElapsedSeconds: 371,
		Live:           &kubeadpv1alpha1.WorkerJobLiveness{PIDAlive: toBoolPtr(true)},
	})
	clientB := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).WithObjects(agentB, secretB, jobB).Build()
	if _, err := (&JobReconciler{Client: clientB, Scheme: scheme}).syncWorkerJob(context.Background(), jobB); err != nil {
		t.Fatalf("scenario B: %v", err)
	}
	gotB := getTestJob(t, clientB, "job-b")
	if gotB.Status.Worker.Status != "failed" {
		t.Errorf("scenario B: status = %q, want failed", gotB.Status.Worker.Status)
	}
	if gotB.Status.Worker.Live != nil {
		t.Errorf("scenario B: terminal job kept Live %+v, want nil", gotB.Status.Worker.Live)
	}
	if gotB.Status.Worker.ElapsedSeconds != 0 {
		t.Errorf("scenario B: ElapsedSeconds = %d, want 0", gotB.Status.Worker.ElapsedSeconds)
	}
	if gotB.Status.Worker.FinishedAt != nil {
		t.Errorf("scenario B: terminal with no finished_at kept stale FinishedAt %v, want nil", gotB.Status.Worker.FinishedAt)
	}
	if gotB.Status.Worker.Reason != "interrupted by worker restart" {
		t.Errorf("scenario B: Reason = %q, want interrupted by worker restart", gotB.Status.Worker.Reason)
	}
	// The condition must carry the worker reason now too.
	found := false
	for _, c := range gotB.Status.Conditions {
		if c.Type == kubeadpv1alpha1.ConditionTypeSucceeded && c.Status == metav1.ConditionFalse && strings.Contains(c.Message, "interrupted by worker restart") {
			found = true
		}
	}
	if !found {
		t.Errorf("scenario B: condition message missing worker reason, conditions=%+v", gotB.Status.Conditions)
	}
}

// TestTerminalOutcomeMessageCarriesWorkerReason ensures a terminal job's condition no longer
// only says "Job finished with status failed": when the worker reported a reason it is appended
// (shortened) to the condition message.
func TestTerminalOutcomeMessageCarriesWorkerReason(t *testing.T) {
	base := "Job finished with status failed"
	// No worker / empty reason -> generic message only.
	job := &kubeadpv1alpha1.Job{}
	mapWorkerStatusToJobOutcome(job, "failed")
	c := job.Status.Conditions[0]
	if c.Message != base {
		t.Errorf("message without reason = %q, want %q", c.Message, base)
	}

	// Concrete reason is appended.
	jobWithReason := &kubeadpv1alpha1.Job{
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Reason: "agent process interrupted by restart"},
		},
	}
	mapWorkerStatusToJobOutcome(jobWithReason, "failed")
	if got := jobWithReason.Status.Conditions[0].Message; got != base+": agent process interrupted by restart" {
		t.Errorf("message with reason = %q, want %q", got, base+": agent process interrupted by restart")
	}

	// Whitespace-only reason is treated as empty.
	jobWS := &kubeadpv1alpha1.Job{
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Reason: "   "},
		},
	}
	mapWorkerStatusToJobOutcome(jobWS, "self-terminated")
	if got := jobWS.Status.Conditions[0].Message; got != "Job stopped with status self-terminated" {
		t.Errorf("message with whitespace reason = %q, want generic", got)
	}
}

func TestTruncateUTF8(t *testing.T) {
	// "a€b" is 1 + 3 + 1 = 5 bytes. Slicing at 2 or 3 bytes must not split '€'.
	s := "a€b"
	if got := truncateUTF8(s, 2); got != "a" || !utf8.ValidString(got) {
		t.Errorf("truncateUTF8(%q, 2) = %q (valid=%v), want %q", s, got, utf8.ValidString(got), "a")
	}
	if got := truncateUTF8(s, 3); got != "a" || !utf8.ValidString(got) {
		t.Errorf("truncateUTF8(%q, 3) = %q (valid=%v), want %q", s, got, utf8.ValidString(got), "a")
	}
	if got := truncateUTF8(s, 4); got != "a€" || !utf8.ValidString(got) {
		t.Errorf("truncateUTF8(%q, 4) = %q (valid=%v), want %q", s, got, utf8.ValidString(got), "a€")
	}
	if got := truncateUTF8(s, 10); got != s {
		t.Errorf("truncateUTF8(%q, 10) = %q, want %q", s, got, s)
	}
}

func TestSyncWorkerJobSecretReadError(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	fw := fakeWorker.New("token-xyz")
	defer fw.Close()

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-agent",
			Namespace: "default",
		},
		Status: kubeadpv1alpha1.AgentStatus{
			URL:   fw.URL(),
			Ready: true,
		},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      KubeadpSecretName("test-agent"),
			Namespace: "default",
		},
		Data: map[string][]byte{
			KubeadpAPITokenKey: []byte("token-xyz"),
		},
	}

	jobID := "job-secret-err"
	fw.AddJob(&kubeadp.Job{
		JobID:  jobID,
		Status: "running",
		Engine: "antigravity",
	})

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "job-secret-err",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			JobID: jobID,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{
				Status: "running",
			},
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&kubeadpv1alpha1.Job{}).
		WithObjects(agent, secret, job).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*corev1.Secret); ok {
					return errors.New("simulated secret read failure")
				}
				return c.Get(ctx, key, obj, opts...)
			},
		}).
		Build()

	reconciler := &JobReconciler{Client: cl, Scheme: scheme}
	_, err := reconciler.syncWorkerJob(context.Background(), job)
	if err == nil || !strings.Contains(err.Error(), "simulated secret read failure") {
		t.Fatalf("expected the secret read error to be returned, got: %v", err)
	}
	if len(fw.Requests()) != 0 {
		t.Errorf("expected no worker calls after a secret read failure, got %d", len(fw.Requests()))
	}
}

// A worker job that compacts its conversation before a retry has no process: the
// operator shows that and takes it neither for lost nor for stalled.
func TestCompactionBeforeRetryIsMirrored(t *testing.T) {
	for _, body := range []string{
		`{"job":{"job_id":"j1","status":"running","live":{"pid_alive":true,"busy_child":true,"compacting":true}}}`,
		// Decoded field by field, because the job id has a wrong type.
		`{"job_id":7,"status":"running","live":{"pid_alive":true,"busy_child":true,"compacting":true}}`,
	} {
		var job kubeadp.Job
		if err := json.Unmarshal([]byte(body), &job); err != nil {
			t.Fatalf("decode %s: %v", body, err)
		}
		live := mirrorJobLiveness(job.Live)
		if live == nil || !live.Compacting || live.HasBusyChild == nil || !*live.HasBusyChild {
			t.Errorf("mirrored liveness of %s = %+v", body, live)
		}
	}
}

// A started Job whose Project does not exist (before 2026.12.2 the name could be
// that of a repository) still follows its worker job to the end.
func TestStartedJobWithoutProjectFollowsItsWorkerJob(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	_ = rbacv1.AddToScheme(scheme)
	fw := fakeWorker.New("token-xyz")
	defer fw.Close()
	fw.AddJob(&kubeadp.Job{JobID: "w-1", Status: "done", Engine: "opencode"})
	fw.SetResult("w-1", &kubeadp.JobResult{JobID: "w-1", Status: "done", Response: "finished"})

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
		Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true, Worker: &kubeadpv1alpha1.WorkerStatus{}},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("a"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("token-xyz")},
	}
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}, Project: "gone"},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "w-1",
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "running"},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).WithObjects(agent, secret, job).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}
	for range 6 {
		if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "j", Namespace: "default"}}); err != nil {
			t.Fatalf("Reconcile: %v", err)
		}
	}
	if got := getTestJob(t, cl, "j"); got.Status.Phase != kubeadpv1alpha1.JobPhaseCompleted {
		t.Fatalf("phase = %s, want Completed; conditions %+v", got.Status.Phase, got.Status.Conditions)
	}
}

// TestReadyConditionTracksWorkerTurnState pins the Ready condition as a
// turn-level signal: a paused or an interrupted worker job is not ready to
// continue on its own (False with a distinct reason), and a verified running
// job is (True). The message-queue bookkeeping is mirrored onto the worker
// status and cleared when the worker reports none.
func TestReadyConditionTracksWorkerTurnState(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	run := func(t *testing.T, workerStatus string, extra *kubeadp.Job) *kubeadpv1alpha1.Job {
		t.Helper()
		fw := fakeWorker.New("token-xyz")
		t.Cleanup(fw.Close)
		jobID := "job-" + workerStatus
		j := &kubeadp.Job{JobID: jobID, Status: workerStatus, Engine: "opencode"}
		if extra != nil {
			j.QueuedMessages = extra.QueuedMessages
			j.DeliveredMessages = extra.DeliveredMessages
		}
		fw.AddJob(j)

		agent := &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
			Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
		}
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("test-agent"), Namespace: "default"},
			Data:       map[string][]byte{KubeadpAPITokenKey: []byte("token-xyz")},
		}
		job := &kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: "job-" + workerStatus, Namespace: "default"},
			Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"}},
			Status: kubeadpv1alpha1.JobExecutionStatus{
				Phase:  kubeadpv1alpha1.JobPhaseRunning,
				JobID:  jobID,
				Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: workerStatus},
			},
		}
		cl := fake.NewClientBuilder().WithScheme(scheme).WithStatusSubresource(&kubeadpv1alpha1.Job{}).
			WithObjects(agent, secret, job).Build()
		r := &JobReconciler{Client: cl, Scheme: scheme}
		if _, err := r.syncWorkerJob(context.Background(), job); err != nil {
			t.Fatalf("syncWorkerJob (%s): %v", workerStatus, err)
		}
		return getTestJob(t, cl, "job-"+workerStatus)
	}

	// Interrupted: not ready, with its own reason.
	interrupted := run(t, "interrupted", &kubeadp.Job{
		QueuedMessages:    []kubeadp.QueuedMessage{{MessageID: "msg-1", QueuedAt: 1798761600}},
		DeliveredMessages: []kubeadp.DeliveredMessage{{Channel: "resume", At: 1798761590}},
	})
	c := meta.FindStatusCondition(interrupted.Status.Conditions, kubeadpv1alpha1.ConditionTypeReady)
	if c == nil || c.Status != metav1.ConditionFalse || c.Reason != kubeadpv1alpha1.ReasonJobInterrupted {
		t.Fatalf("ready condition = %+v, want False/%s", c, kubeadpv1alpha1.ReasonJobInterrupted)
	}
	if interrupted.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Errorf("interrupted job phase = %s, want Running", interrupted.Status.Phase)
	}
	if w := interrupted.Status.Worker; w == nil || w.Status != "interrupted" {
		t.Errorf("worker status = %+v, want interrupted", w)
	}
	if w := interrupted.Status.Worker; w == nil || len(w.QueuedMessages) != 1 || w.QueuedMessages[0].MessageID != "msg-1" {
		t.Errorf("queued messages not mirrored: %+v", w)
	}
	if w := interrupted.Status.Worker; w == nil || len(w.DeliveredMessages) != 1 || w.DeliveredMessages[0].Channel != "resume" {
		t.Errorf("delivered messages not mirrored: %+v", w)
	}

	// Paused: not ready, with its own reason.
	paused := run(t, "paused", nil)
	c = meta.FindStatusCondition(paused.Status.Conditions, kubeadpv1alpha1.ConditionTypeReady)
	if c == nil || c.Status != metav1.ConditionFalse || c.Reason != kubeadpv1alpha1.ReasonJobPaused {
		t.Fatalf("ready condition = %+v, want False/%s", c, kubeadpv1alpha1.ReasonJobPaused)
	}
	if paused.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Errorf("paused job phase = %s, want Running", paused.Status.Phase)
	}

	// Running (legacy worker, no liveness): ready, and the empty queue
	// bookkeeping is cleared.
	running := run(t, "running", nil)
	c = meta.FindStatusCondition(running.Status.Conditions, kubeadpv1alpha1.ConditionTypeReady)
	if c == nil || c.Status != metav1.ConditionTrue || c.Reason != "WorkerJobStarted" {
		t.Fatalf("ready condition = %+v, want True/WorkerJobStarted", c)
	}

	// Stopping an interrupted job must replace False/JobInterrupted on Ready
	// with the terminal outcome instead of leaving JobInterrupted stuck.
	interruptedStopped := interrupted.DeepCopy()
	mapWorkerStatusToJobOutcome(interruptedStopped, "killed")
	c = meta.FindStatusCondition(interruptedStopped.Status.Conditions, kubeadpv1alpha1.ConditionTypeReady)
	if c == nil || c.Status != metav1.ConditionFalse || c.Reason != kubeadpv1alpha1.ReasonJobKilled {
		t.Fatalf("ready condition after stopping interrupted job = %+v, want False/%s", c, kubeadpv1alpha1.ReasonJobKilled)
	}
	interruptedDone := interrupted.DeepCopy()
	mapWorkerStatusToJobOutcome(interruptedDone, "done")
	c = meta.FindStatusCondition(interruptedDone.Status.Conditions, kubeadpv1alpha1.ConditionTypeReady)
	if c == nil || c.Status != metav1.ConditionTrue || c.Reason != "Completed" {
		t.Fatalf("ready condition after completing interrupted job = %+v, want True/Completed", c)
	}
}
