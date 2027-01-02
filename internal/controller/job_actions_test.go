// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	fakekubeadp "github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

func TestReconcileJobActions_AllTypesAndIdempotence(t *testing.T) {
	var mu sync.Mutex
	var called []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		called = append(called, r.Method+" "+r.URL.Path)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	defer srv.Close()

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Status:     kubeadpv1alpha1.AgentStatus{URL: srv.URL, Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("test-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("tok")},
	}

	actionTypes := []string{
		"retry", "kill", "interrupt", "pause", "resume",
		"message", "compact", "fork", "revert", "unrevert",
		"commit", "discard", "review", "clean",
	}
	var reqs []kubeadpv1alpha1.JobActionRequest
	for i, typ := range actionTypes {
		reqs = append(reqs, kubeadpv1alpha1.JobActionRequest{
			ID:     "act-" + typ,
			Type:   typ,
			Prompt: "prompt-" + typ,
			By:     "alice",
		})
		_ = i
	}

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-job",
			Namespace: "default",
			Annotations: map[string]string{
				kubeadpv1alpha1.AnnotationRetryNonce:  "nonce-1",
				kubeadpv1alpha1.AnnotationRetryPrompt: "try again",
			},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef:       &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
			ActionRequests: reqs,
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseCompleted,
			JobID: "job-123",
			Worker: &kubeadpv1alpha1.WorkerJobStatus{
				Status: "done",
			},
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, secret, job).
		WithStatusSubresource(job).
		Build()

	reconciler := &JobReconciler{Client: cl, Scheme: scheme}

	// First pass: executes annotation retry + all 14 actionRequests
	changed, err := reconciler.reconcileJobActions(context.Background(), job)
	if err != nil {
		t.Fatalf("reconcileJobActions failed: %v", err)
	}
	if !changed {
		t.Fatalf("expected changed=true on first pass")
	}
	if len(job.Status.Actions) != len(actionTypes)+1 {
		t.Fatalf("expected %d recorded actions, got %d", len(actionTypes)+1, len(job.Status.Actions))
	}
	for _, a := range job.Status.Actions {
		if a.Error != "" {
			t.Errorf("action %s (%s) had unexpected error: %s", a.ID, a.Type, a.Error)
		}
	}
	if job.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Errorf("expected retry on Completed job to move Phase to Running, got %s", job.Status.Phase)
	}

	// Second pass (simulating controller restart): must be idempotent, 0 new worker calls
	mu.Lock()
	beforeCount := len(called)
	mu.Unlock()

	changed2, err := reconciler.reconcileJobActions(context.Background(), job)
	if err != nil {
		t.Fatalf("second reconcileJobActions failed: %v", err)
	}
	if changed2 {
		t.Fatalf("expected changed=false on second pass")
	}
	mu.Lock()
	afterCount := len(called)
	mu.Unlock()
	if afterCount != beforeCount {
		t.Fatalf("expected no new worker calls on idempotent pass, got %d -> %d", beforeCount, afterCount)
	}
}

// A pending action on a Job whose referenced Agent no longer exists must be refused with
// reason AgentNotFound and an error recorded, instead of hanging forever.
func TestReconcileJobActions_RefusesWhenAgentMissing(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-job",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "gone"},
			ActionRequests: []kubeadpv1alpha1.JobActionRequest{
				{ID: "act-1", Type: "kill", Prompt: "stop", By: "alice"},
			},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			JobID: "job-123",
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(job).
		WithStatusSubresource(job).
		Build()

	reconciler := &JobReconciler{Client: cl, Scheme: scheme}

	changed, err := reconciler.reconcileJobActions(context.Background(), job)
	if err != nil {
		t.Fatalf("reconcileJobActions failed: %v", err)
	}
	if !changed {
		t.Fatalf("expected changed=true")
	}
	if len(job.Status.Actions) != 1 {
		t.Fatalf("expected 1 recorded action, got %d", len(job.Status.Actions))
	}
	a := job.Status.Actions[0]
	if a.ID != "act-1" || a.Type != "kill" {
		t.Fatalf("unexpected recorded action: %+v", a)
	}
	if a.Error == "" {
		t.Fatalf("expected an error on the refused action, got %+v", a)
	}
	c := meta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeReady)
	if c == nil || c.Reason != kubeadpv1alpha1.ReasonAgentNotFound {
		t.Fatalf("ready condition = %+v, want ReasonAgentNotFound", c)
	}
}

func TestForkActionCreatesChildJob(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"}}
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "parent-job", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
			ActionRequests: []kubeadpv1alpha1.JobActionRequest{
				{ID: "fork-1", Type: "fork"},
			},
			Description: ptr.To("add tests"),
			DisplayName: "Tests",
			Effort:      "high",
			GitRef:      "main",
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			JobID: "parent-w-job",
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, job).
		WithStatusSubresource(job).
		Build()

	reconciler := &JobReconciler{Client: cl, Scheme: scheme}
	changed, err := reconciler.reconcileJobActions(context.Background(), job)
	if err != nil {
		t.Fatalf("reconcileJobActions failed: %v", err)
	}
	if !changed {
		t.Fatalf("expected changed=true")
	}

	// A fork always creates the child Job object FIRST; its own reconcile later
	// submits it to the worker with the object UID as the idempotency key.
	var child *kubeadpv1alpha1.Job
	childList := &kubeadpv1alpha1.JobList{}
	if err := cl.List(context.Background(), childList); err != nil {
		t.Fatalf("List jobs failed: %v", err)
	}
	for i := range childList.Items {
		if childList.Items[i].Name != "parent-job" {
			child = &childList.Items[i]
		}
	}
	if child == nil {
		t.Fatalf("expected a child Job CR for the forked worker job; got %+v", childList.Items)
	}
	if child.Labels[kubeadpv1alpha1.LabelForkedFrom] != "parent-job" {
		t.Fatalf("child Job missing forked-from label: %v", child.Labels)
	}
	if child.Spec.FromWorktree != "parent-w-job" {
		t.Fatalf("child Job must fork from the parent's worker job %q, got %q", "parent-w-job", child.Spec.FromWorktree)
	}
	if child.Spec.Description == nil || *child.Spec.Description != "add tests" {
		t.Fatalf("a fork without a prompt must repeat the prompt of its parent, got %v", child.Spec.Description)
	}
	if child.Spec.Effort != "high" || child.Spec.DisplayName != "Tests (Fork)" {
		t.Fatalf("a fork must keep the settings of its parent: %+v", child.Spec)
	}
	if child.Spec.GitRef != "" || len(child.Spec.ActionRequests) != 0 {
		t.Fatalf("a fork starts from the worktree and repeats no action: %+v", child.Spec)
	}
	if got := job.Status.Actions[len(job.Status.Actions)-1].Result; !strings.Contains(got, "forked: ") {
		t.Fatalf("fork result = %q", got)
	}
}

// A finished Job is where people fork and review: neither needs the worker.
func TestForkAndReviewOfAFinishedJob(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	for _, action := range []string{"fork", "review"} {
		t.Run(action, func(t *testing.T) {
			agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"}}
			job := &kubeadpv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{Name: "parent-job", Namespace: "default"},
				Spec: kubeadpv1alpha1.JobSpec{
					AgentRef:       &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
					Description:    ptr.To("add tests"),
					ActionRequests: []kubeadpv1alpha1.JobActionRequest{{ID: "a-1", Type: action}},
				},
				Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseCompleted, JobID: "parent-w-job"},
			}
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, job).WithStatusSubresource(job).Build()
			reconciler := &JobReconciler{Client: cl, Scheme: scheme}
			if _, err := reconciler.reconcileJobActions(context.Background(), job); err != nil {
				t.Fatalf("reconcileJobActions failed: %v", err)
			}
			if len(job.Status.Actions) != 1 || job.Status.Actions[0].Error != "" {
				t.Fatalf("actions = %+v, want one without an error", job.Status.Actions)
			}
			jobs := &kubeadpv1alpha1.JobList{}
			if err := cl.List(context.Background(), jobs); err != nil {
				t.Fatal(err)
			}
			if len(jobs.Items) != 2 {
				t.Fatalf("jobs = %d, want the parent and its child", len(jobs.Items))
			}
		})
	}
}

func TestActionErrorHasEmptyResult(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":"bad_request","message":"invalid file"}`))
	}))
	defer srv.Close()

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Status:     kubeadpv1alpha1.AgentStatus{URL: srv.URL},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent-kubeadp", Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("token")},
	}
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "err-job", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
			ActionRequests: []kubeadpv1alpha1.JobActionRequest{
				{ID: "discard-1", Type: "discard", Files: []string{"bad"}},
			},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			JobID: "job-w1",
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, secret, job).
		WithStatusSubresource(job).
		Build()

	reconciler := &JobReconciler{Client: cl, Scheme: scheme}
	_, err := reconciler.reconcileJobActions(context.Background(), job)
	if err != nil {
		t.Fatalf("reconcileJobActions unexpected error: %v", err)
	}

	if len(job.Status.Actions) != 1 {
		t.Fatalf("expected 1 action, got %d", len(job.Status.Actions))
	}
	action := job.Status.Actions[0]
	if action.Error == "" {
		t.Fatalf("expected action error to be set")
	}
	if action.Result != "" {
		t.Fatalf("expected action Result to be empty on error, got %q", action.Result)
	}
}

func TestExecuteWorkerActionEmitsNewFields(t *testing.T) {
	f := fakekubeadp.New("token")
	defer f.Close()
	f.AddJob(&kubeadp.Job{JobID: "job-1", Status: "running"})

	cases := []struct {
		name         string
		req          kubeadpv1alpha1.JobActionRequest
		wantMethod   string
		bodyContains []string
	}{
		{
			name:         "retry hindsight",
			req:          kubeadpv1alpha1.JobActionRequest{Type: "retry", Prompt: "p", Model: "m", Hindsight: "on", HindsightQuery: "q", HindsightTurnSync: ptr.To(true)},
			wantMethod:   http.MethodPost,
			bodyContains: []string{`"hindsight":"on"`, `"hindsight_query":"q"`, `"hindsight_turn_sync":true`, `"model":"m"`, `"prompt":"p"`},
		},
		{
			name:         "clean force purge",
			req:          kubeadpv1alpha1.JobActionRequest{Type: "clean", Force: true, PurgeLog: true},
			wantMethod:   http.MethodDelete,
			bodyContains: nil,
		},
		{
			name:         "revert commit",
			req:          kubeadpv1alpha1.JobActionRequest{Type: "revert", Commit: "abc"},
			wantMethod:   http.MethodPost,
			bodyContains: []string{`"commit":"abc"`},
		},
		{
			name:         "revert prompt fallback",
			req:          kubeadpv1alpha1.JobActionRequest{Type: "revert", Prompt: "old"},
			wantMethod:   http.MethodPost,
			bodyContains: []string{`"commit":"old"`},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := fakekubeadp.New("token")
			defer f.Close()
			f.AddJob(&kubeadp.Job{JobID: "job-1", Status: "running"})
			client, err := kubeadp.New(f.URL(), "token")
			if err != nil {
				t.Fatalf("kubeadp.New failed: %v", err)
			}
			_, err = executeWorkerAction(context.Background(), client, "job-1", tc.req, nil, false)
			if err != nil {
				t.Fatalf("executeWorkerAction failed: %v", err)
			}
			reqs := f.Requests()
			last := reqs[len(reqs)-1]
			if last.Method != tc.wantMethod {
				t.Fatalf("expected %s, got %s to %s", tc.wantMethod, last.Method, last.Path)
			}
			for _, c := range tc.bodyContains {
				if !strings.Contains(string(last.Body), c) {
					t.Errorf("request body %s missing %q", string(last.Body), c)
				}
			}
		})
	}
}

// A finished job is short-circuited before syncWorkerJob runs, so a successful
// action (commit here) is the only path that refreshes status.worker. The same
// reconcile that records the action must also re-mirror the worker's new facts,
// keep the phase where it is, and not lose the already-known result.
func TestActionRefreshesFinishedWorkerStatus(t *testing.T) {
	fw := fakekubeadp.New("tok")
	defer fw.Close()

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("test-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("tok")},
	}

	const jobID = "job-finished-commit"
	finishedAt := "2026-01-02T03:04:05Z"
	// After the commit, the worker reports the new tip as its own commit.
	fw.AddJob(&kubeadp.Job{
		JobID:          jobID,
		Status:         "done",
		Engine:         "antigravity",
		Commit:         "c0ffee123",
		Commits:        []string{"c0ffee123"},
		ElapsedSeconds: 42,
		FinishedAt:     finishedAt,
	})

	staleObserved := metav1.NewTime(time.Now().Add(-5 * time.Minute))
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "test-job", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef:       &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
			ActionRequests: []kubeadpv1alpha1.JobActionRequest{{ID: "act-commit", Type: "commit", By: "alice"}},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseCompleted,
			JobID: jobID,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{
				Status:     "done",
				Engine:     "antigravity",
				Result:     "the job's answer",
				Usage:      &kubeadpv1alpha1.TokenUsage{Input: 100, Output: 200},
				Cost:       "0.000015",
				ObservedAt: &staleObserved,
			},
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, secret, job).
		WithStatusSubresource(job).
		Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}

	if _, err := r.reconcileJobActions(context.Background(), job); err != nil {
		t.Fatalf("reconcileJobActions: %v", err)
	}

	var got kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), types.NamespacedName{Name: "test-job", Namespace: "default"}, &got); err != nil {
		t.Fatalf("get job: %v", err)
	}
	w := got.Status.Worker
	if w == nil {
		t.Fatal("worker status is nil")
	}
	if w.Commit != "c0ffee123" {
		t.Errorf("commit not refreshed: %q", w.Commit)
	}
	if len(w.Commits) != 1 || w.Commits[0] != "c0ffee123" {
		t.Errorf("commits not refreshed: %v", w.Commits)
	}
	if w.ElapsedSeconds != 42 {
		t.Errorf("elapsedSeconds not refreshed: %d", w.ElapsedSeconds)
	}
	if w.FinishedAt == nil || !w.FinishedAt.Time.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Errorf("finishedAt not refreshed: %v", w.FinishedAt)
	}
	if w.ObservedAt == nil || !w.ObservedAt.Time.After(staleObserved.Time) {
		t.Errorf("observedAt did not advance forward: %v", w.ObservedAt)
	}
	// The phase must not be revived by the refresh, and the result must survive.
	if got.Status.Phase != kubeadpv1alpha1.JobPhaseCompleted {
		t.Errorf("phase changed by a finished-job action: %s", got.Status.Phase)
	}
	if w.Result != "the job's answer" || w.Usage == nil || w.Cost != "0.000015" {
		t.Errorf("result/usage/cost lost by the refresh: %+v", w)
	}
}

// If the worker is gone when an action runs, the refresh must not clobber the
// already-known status and must not fail the action.
func TestFinishedActionWithGoneWorkerKeepsStatus(t *testing.T) {
	fw := fakekubeadp.New("tok")
	defer fw.Close()

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("test-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("tok")},
	}

	// The commit action succeeds (the job exists in the fake, so the POST is served)
	// but the worker reports no commit of its own after it (or has lost the job).
	// The reconcile must not error and must not clobber the already-known commit.
	const jobID = "job-gone"
	fw.AddJob(&kubeadp.Job{JobID: jobID, Status: "done", Engine: "antigravity"})
	knownObserved := metav1.NewTime(time.Now().Add(-1 * time.Minute))
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "test-job", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef:       &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
			ActionRequests: []kubeadpv1alpha1.JobActionRequest{{ID: "act-commit", Type: "commit", By: "alice"}},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseCompleted,
			JobID: jobID,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{
				Status:     "done",
				Commit:     "known-commit",
				ObservedAt: &knownObserved,
			},
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, secret, job).
		WithStatusSubresource(job).
		Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}

	if _, err := r.reconcileJobActions(context.Background(), job); err != nil {
		t.Fatalf("reconcileJobActions must not error when the worker is gone: %v", err)
	}

	var got kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), types.NamespacedName{Name: "test-job", Namespace: "default"}, &got); err != nil {
		t.Fatalf("get job: %v", err)
	}
	w := got.Status.Worker
	if w == nil {
		t.Fatal("worker status is nil")
	}
	if w.Commit != "known-commit" {
		t.Errorf("known commit clobbered with the worker gone: %q", w.Commit)
	}
	// The action itself is recorded cleanly: the commit succeeded and any failed
	// refresh is swallowed, so it must not surface as an action error.
	var recorded *kubeadpv1alpha1.JobAction
	for i := range got.Status.Actions {
		if got.Status.Actions[i].Type == "commit" {
			recorded = &got.Status.Actions[i]
			break
		}
	}
	if recorded == nil {
		t.Fatalf("commit action was not recorded: %+v", got.Status.Actions)
	}
	if recorded.Error != "" {
		t.Errorf("gone worker must not fail the action: %s", recorded.Error)
	}
	if recorded.Result != "committed" {
		t.Errorf("commit result = %q, want committed", recorded.Result)
	}
}

// TestResetForRetryClearsStaleFields ensures a retry resets every field of the previous run,
// including the ones that were previously left stale: ElapsedSeconds, Live and Reason.
func TestResetForRetryClearsStaleFields(t *testing.T) {
	oldFinished := metav1.NewTime(time.Now().Add(-2 * time.Hour))
	oldStarted := metav1.NewTime(time.Now().Add(-2 * time.Hour))
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "test-job", Namespace: "default"},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:          kubeadpv1alpha1.JobPhaseFailed,
			CompletionTime: &oldFinished,
			StartTime:      &oldStarted,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{
				Status:         "failed",
				Result:         "old result",
				ElapsedSeconds: 371,
				FinishedAt:     &oldFinished,
				StartedAt:      &oldStarted,
				Live:           &kubeadpv1alpha1.WorkerJobLiveness{PIDAlive: toBoolPtr(true)},
				Reason:         "old run interrupted",
			},
			Conditions: []metav1.Condition{
				{Type: kubeadpv1alpha1.ConditionTypeSucceeded, Status: metav1.ConditionFalse, Reason: kubeadpv1alpha1.ReasonJobFailed},
			},
		},
	}

	resetForRerun(job, true, false)

	w := job.Status.Worker
	if w.Status != "running" {
		t.Errorf("status = %q, want running", w.Status)
	}
	if w.ElapsedSeconds != 0 {
		t.Errorf("ElapsedSeconds = %d, want 0", w.ElapsedSeconds)
	}
	if w.Live != nil {
		t.Errorf("Live = %+v, want nil", w.Live)
	}
	if w.Reason != "" {
		t.Errorf("Reason = %q, want empty", w.Reason)
	}
	if w.FinishedAt != nil {
		t.Errorf("FinishedAt = %v, want nil", w.FinishedAt)
	}
	if w.Result != "" {
		t.Errorf("Result = %q, want empty", w.Result)
	}
	if job.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Errorf("phase = %q, want running", job.Status.Phase)
	}
	if job.Status.CompletionTime != nil {
		t.Errorf("CompletionTime = %v, want nil", job.Status.CompletionTime)
	}
	for _, ct := range []string{kubeadpv1alpha1.ConditionTypeSucceeded, kubeadpv1alpha1.ConditionTypeStopped, kubeadpv1alpha1.ConditionTypeJobLost} {
		if meta.FindStatusCondition(job.Status.Conditions, ct) != nil {
			t.Errorf("condition %s not removed", ct)
		}
	}
}

// TestActionRefreshReflectsWorkerReason ensures a finished-job action refresh mirrors the worker's
// reason and reflects finished/elapsed truth, and that a running (retried) job clears them.
func TestActionRefreshReflectsWorkerReason(t *testing.T) {
	fw := fakekubeadp.New("tok")
	defer fw.Close()

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("test-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("tok")},
	}

	const jobID = "job-refresh-reason"
	fw.AddJob(&kubeadp.Job{
		JobID:      jobID,
		Status:     "failed",
		Engine:     "antigravity",
		FinishedAt: "2026-01-02T03:04:05Z",
		Reason:     "interrupted by worker restart",
	})

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "test-job", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef:       &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
			ActionRequests: []kubeadpv1alpha1.JobActionRequest{{ID: "act-1", Type: "commit", By: "alice"}},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseCompleted,
			JobID: jobID,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{
				Status: "done",
				Reason: "old reason",
			},
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, secret, job).
		WithStatusSubresource(job).
		Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}

	if _, err := r.reconcileJobActions(context.Background(), job); err != nil {
		t.Fatalf("reconcileJobActions: %v", err)
	}

	var got kubeadpv1alpha1.Job
	if err := cl.Get(context.Background(), types.NamespacedName{Name: "test-job", Namespace: "default"}, &got); err != nil {
		t.Fatalf("get job: %v", err)
	}
	w := got.Status.Worker
	if w == nil {
		t.Fatal("worker status is nil")
	}
	if w.Status != "failed" {
		t.Errorf("status = %q, want failed", w.Status)
	}
	if w.Reason != "interrupted by worker restart" {
		t.Errorf("Reason = %q, want interrupted by worker restart", w.Reason)
	}
	if w.FinishedAt == nil || !w.FinishedAt.Time.Equal(time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)) {
		t.Errorf("FinishedAt not reflected: %v", w.FinishedAt)
	}
}

func TestForkTakesPromptAndModelOfTheRequest(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	r := &JobReconciler{Client: fake.NewClientBuilder().WithScheme(scheme).Build(), Scheme: scheme}
	parent := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "parent", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}, Project: "web", Model: "m-1",
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{JobID: "parent-w"},
	}
	if _, err := r.createForkedJob(context.Background(), parent, "one", "", ""); err == nil {
		t.Fatal("a fork without any prompt must be refused")
	}
	name, err := r.createForkedJob(context.Background(), parent, "two", "m-2", " try it another way ")
	if err != nil {
		t.Fatal(err)
	}
	child := &kubeadpv1alpha1.Job{}
	if err := r.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: name}, child); err != nil {
		t.Fatal(err)
	}
	if child.Spec.Model != "m-2" || child.Spec.Description == nil || *child.Spec.Description != "try it another way" {
		t.Fatalf("model %q, prompt %v", child.Spec.Model, child.Spec.Description)
	}
}

func TestForksOfOneJobGetDifferentJobs(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}
	parent := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "parent", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}, Project: "web"},
		Status:     kubeadpv1alpha1.JobExecutionStatus{JobID: "parent-w"},
	}
	for _, id := range []string{"111111111111-abc", "222222222222-abc"} {
		if _, err := r.createForkedJob(context.Background(), parent, id, "", "go on"); err != nil {
			t.Fatal(err)
		}
	}
	jobs := &kubeadpv1alpha1.JobList{}
	if err := cl.List(context.Background(), jobs); err != nil {
		t.Fatal(err)
	}
	if len(jobs.Items) != 2 {
		t.Fatalf("got %d Jobs for two forks, want 2", len(jobs.Items))
	}
}

func TestWorkerClientForJobSecretReadError(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Status: kubeadpv1alpha1.AgentStatus{
			URL: "http://127.0.0.1:4096",
		},
	}
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, job).
		WithInterceptorFuncs(interceptor.Funcs{
			Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
				if _, ok := obj.(*corev1.Secret); ok {
					return errors.New("simulated secret read failure")
				}
				return c.Get(ctx, key, obj, opts...)
			},
		}).
		Build()

	r := &JobReconciler{Client: cl, Scheme: scheme}
	_, err := r.workerClientForJob(context.Background(), job)
	if err == nil || !strings.Contains(err.Error(), "simulated secret read failure") {
		t.Fatalf("expected the secret read error to be returned, got: %v", err)
	}
}

func TestWorkerClientForJobSecretNotFound(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Status: kubeadpv1alpha1.AgentStatus{
			URL: "http://127.0.0.1:4096",
		},
	}
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, job).
		Build()

	r := &JobReconciler{Client: cl, Scheme: scheme}
	_, err := r.workerClientForJob(context.Background(), job)
	if err == nil {
		t.Fatalf("expected an error for a missing secret, got nil")
	}
}

// After an agent restart the worker resumes a job that the Job still shows as
// self-terminated; a retry request waiting for it must be answered as done by
// the resumed run, without starting a second turn.
func TestRetryAnsweredByWorkerResumeAfterAgentRestart(t *testing.T) {
	fw := fakekubeadp.New("tok")
	defer fw.Close()
	const jobID = "job-resume"
	fw.AddJob(&kubeadp.Job{JobID: jobID, Status: "running"})

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("test-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("tok")},
	}
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "test-job", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef:       &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
			ActionRequests: []kubeadpv1alpha1.JobActionRequest{{ID: "retry-1", Type: "retry", By: "alice"}},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:  kubeadpv1alpha1.JobPhaseCompleted,
			JobID:  jobID,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "self-terminated"},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret, job).
		WithStatusSubresource(job).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}

	changed, err := r.reconcileJobActions(context.Background(), job)
	if err != nil {
		t.Fatalf("reconcileJobActions failed: %v", err)
	}
	if !changed {
		t.Fatalf("expected changed=true")
	}
	if len(job.Status.Actions) != 1 {
		t.Fatalf("expected 1 recorded action, got %d", len(job.Status.Actions))
	}
	a := job.Status.Actions[0]
	if a.Error != "" || !strings.Contains(a.Result, "resumed") {
		t.Errorf("action = %+v, want a successful answer naming the resume", a)
	}
	for _, req := range fw.Requests() {
		if req.Method == "POST" && req.Path == "/api/v1/jobs/"+jobID+"/retry" {
			t.Error("a second turn must not start: the worker was called for a retry")
		}
	}
	if c := findCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeActionQueued); c != nil && c.Status == metav1.ConditionTrue {
		t.Errorf("no retry must stay queued: %+v", c)
	}
}

// A retry request with a prompt must deliver the prompt to the running job as
// a message (once), instead of starting a second turn with it.
func TestRetryWithPromptDeliveredAsMessageOnWorkerResume(t *testing.T) {
	fw := fakekubeadp.New("tok")
	defer fw.Close()
	const jobID = "job-resume"
	fw.AddJob(&kubeadp.Job{JobID: jobID, Status: "running"})

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("test-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("tok")},
	}
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "test-job", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
			ActionRequests: []kubeadpv1alpha1.JobActionRequest{
				{ID: "retry-1", Type: "retry", Prompt: "keep going", By: "alice"},
			},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:  kubeadpv1alpha1.JobPhaseCompleted,
			JobID:  jobID,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "self-terminated"},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret, job).
		WithStatusSubresource(job).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}

	if _, err := r.reconcileJobActions(context.Background(), job); err != nil {
		t.Fatalf("reconcileJobActions failed: %v", err)
	}
	messages, retries := 0, 0
	for _, req := range fw.Requests() {
		switch req.Path {
		case "/api/v1/jobs/" + jobID + "/message":
			messages++
			if !strings.Contains(string(req.Body), "keep going") {
				t.Errorf("the prompt was not delivered as a message: %q", string(req.Body))
			}
		case "/api/v1/jobs/" + jobID + "/retry":
			retries++
		}
	}
	if messages != 1 {
		t.Errorf("the prompt must be delivered exactly once, got %d message calls", messages)
	}
	if retries != 0 {
		t.Errorf("a second turn must not start, got %d retry calls", retries)
	}
	if len(job.Status.Actions) != 1 || job.Status.Actions[0].Error != "" {
		t.Fatalf("the retry must be answered as done: %+v", job.Status.Actions)
	}
	if !strings.Contains(job.Status.Actions[0].Result, "message") {
		t.Errorf("the result must name the delivered prompt: %q", job.Status.Actions[0].Result)
	}
}

// A message action records the worker's truthful answer in status.actions
// (the delivery label the worker reports), not a guess: a running job's
// message is delivered to its turn, a finished job's is queued for its next
// turn.
func TestMessageActionRecordsTruthfulDelivery(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	newCase := func(fw *fakekubeadp.Worker, workerStatus, jobName string, phase kubeadpv1alpha1.JobPhase) *kubeadpv1alpha1.Job {
		jobID := "job-" + jobName
		fw.AddJob(&kubeadp.Job{JobID: jobID, Status: workerStatus})
		agent := &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
			Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
		}
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("test-agent"), Namespace: "default"},
			Data:       map[string][]byte{KubeadpAPITokenKey: []byte("tok")},
		}
		job := &kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: jobName, Namespace: "default"},
			Spec: kubeadpv1alpha1.JobSpec{
				AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
				ActionRequests: []kubeadpv1alpha1.JobActionRequest{
					{ID: "msg-1", Type: "message", Prompt: "still there?", By: "alice"},
				},
			},
			Status: kubeadpv1alpha1.JobExecutionStatus{
				Phase:  phase,
				JobID:  jobID,
				Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: workerStatus},
			},
		}
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret, job).
			WithStatusSubresource(job).Build()
		r := &JobReconciler{Client: cl, Scheme: scheme}
		if _, err := r.reconcileJobActions(context.Background(), job); err != nil {
			t.Fatalf("reconcileJobActions (%s) failed: %v", workerStatus, err)
		}
		return job
	}

	runFW := fakekubeadp.New("tok")
	defer runFW.Close()
	runJob := newCase(runFW, "running", "msg-running", kubeadpv1alpha1.JobPhaseRunning)
	if len(runJob.Status.Actions) != 1 || runJob.Status.Actions[0].Error != "" {
		t.Fatalf("the message must be answered: %+v", runJob.Status.Actions)
	}
	if runJob.Status.Actions[0].Result != "delivered" {
		t.Errorf("a running job's message must be recorded as delivered, got %q", runJob.Status.Actions[0].Result)
	}

	doneFW := fakekubeadp.New("tok")
	defer doneFW.Close()
	doneJob := newCase(doneFW, "done", "msg-done", kubeadpv1alpha1.JobPhaseCompleted)
	if len(doneJob.Status.Actions) != 1 || doneJob.Status.Actions[0].Error != "" {
		t.Fatalf("the message must be answered: %+v", doneJob.Status.Actions)
	}
	if doneJob.Status.Actions[0].Result != "queued" {
		t.Errorf("a finished job's message must be recorded as queued, got %q", doneJob.Status.Actions[0].Result)
	}
}

// A message to an interrupted job resumes it in place via the retry path: the
// message becomes the new turn's prompt (compaction forced off), the action
// stays a message recorded as delivered, and the mirrored run resets without
// moving the timeout clock (only a pause pauses it).
func TestMessageOnInterruptedJobResumesAsRetry(t *testing.T) {
	fw := fakekubeadp.New("tok")
	defer fw.Close()
	const jobID = "job-int-1"
	fw.AddJob(&kubeadp.Job{JobID: jobID, Status: "interrupted"})

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	started := metav1.NewTime(time.Now().Add(-time.Hour))
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "int-msg", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
			ActionRequests: []kubeadpv1alpha1.JobActionRequest{
				{ID: "msg-1", Type: "message", Prompt: "continue with the refactor", By: "alice"},
			},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:     kubeadpv1alpha1.JobPhaseRunning,
			JobID:     jobID,
			StartTime: &started,
			Worker:    &kubeadpv1alpha1.WorkerJobStatus{Status: "interrupted"},
		},
	}
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("test-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("tok")},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret, job).
		WithStatusSubresource(job).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}

	if _, err := r.reconcileJobActions(context.Background(), job); err != nil {
		t.Fatalf("reconcileJobActions failed: %v", err)
	}

	if len(job.Status.Actions) != 1 || job.Status.Actions[0].Error != "" {
		t.Fatalf("the message must be answered: %+v", job.Status.Actions)
	}
	a := job.Status.Actions[0]
	if a.Type != "message" || a.Result != "delivered" {
		t.Errorf("an interrupted job's message must be recorded as type=message result=delivered, got %+v", a)
	}

	// The message must have gone out on the retry path, not the message path.
	sawRetry, sawMessage := false, false
	for _, req := range fw.Requests() {
		switch {
		case req.Method == http.MethodPost && req.Path == "/api/v1/jobs/"+jobID+"/retry":
			sawRetry = true
			if !strings.Contains(string(req.Body), "continue with the refactor") {
				t.Errorf("the retry must carry the message as the new turn's prompt: %s", req.Body)
			}
			if !strings.Contains(string(req.Body), `"compact":false`) {
				t.Errorf("resuming an interrupted job must force compaction off: %s", req.Body)
			}
		case req.Method == http.MethodPost && req.Path == "/api/v1/jobs/"+jobID+"/message":
			sawMessage = true
		}
	}
	if !sawRetry || sawMessage {
		t.Fatalf("expected a retry call and no message call; retry=%v message=%v", sawRetry, sawMessage)
	}
	if c := fw.RetryCompact(jobID); c == nil || *c {
		t.Errorf("the retry must be sent with compact=false, got %v", c)
	}

	// The mirrored run resets in place: running again, phase kept, timeout
	// clock preserved.
	if job.Status.Worker.Status != "running" {
		t.Errorf("worker status must be reset to running, got %q", job.Status.Worker.Status)
	}
	if job.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Errorf("phase must stay Running, got %s", job.Status.Phase)
	}
	// The fake client round-trips the object through its codecs on a status
	// update, which drops the monotonic clock reading: compare in seconds.
	if job.Status.StartTime == nil || job.Status.StartTime.Unix() != started.Unix() {
		t.Errorf("the timeout clock must keep running from the original start, got %v", job.Status.StartTime)
	}
}

// While the prompt cannot be delivered to the resumed job, the retry request
// stays queued (it is neither lost nor executed a second time).
func TestRetryPromptNotDeliveredStaysQueued(t *testing.T) {
	fw := fakekubeadp.New("tok")
	defer fw.Close()
	const jobID = "job-resume"
	fw.AddJob(&kubeadp.Job{JobID: jobID, Status: "running"})
	fw.InjectFailure("POST /api/v1/jobs/"+jobID+"/message", fakekubeadp.InjectedFailure{Status: 500, Code: "internal", Message: "boom"})

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("test-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("tok")},
	}
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "test-job", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
			ActionRequests: []kubeadpv1alpha1.JobActionRequest{
				{ID: "retry-1", Type: "retry", Prompt: "keep going", By: "alice"},
			},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:  kubeadpv1alpha1.JobPhaseCompleted,
			JobID:  jobID,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "self-terminated"},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret, job).
		WithStatusSubresource(job).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}

	changed, err := r.reconcileJobActions(context.Background(), job)
	if err != nil {
		t.Fatalf("reconcileJobActions failed: %v", err)
	}
	if !changed {
		t.Fatalf("expected changed=true (the ActionQueued condition must be set)")
	}
	for _, a := range job.Status.Actions {
		if a.ID == "retry-1" {
			t.Fatalf("the retry must not be recorded while its prompt is not delivered: %+v", a)
		}
	}
	c := findCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeActionQueued)
	if c == nil || c.Status != metav1.ConditionTrue || c.Reason != kubeadpv1alpha1.ReasonActionWaitingForWorker {
		t.Errorf("ActionQueued = %+v, want True/WaitingForWorker", c)
	}
	for _, req := range fw.Requests() {
		if req.Method == "POST" && req.Path == "/api/v1/jobs/"+jobID+"/retry" {
			t.Error("a second turn must not start while the prompt is undelivered")
		}
	}
}

// The resumed job occupies the one slot of the Agent by itself; a retry that
// waits for it must not be blocked by the capacity it counts against once.
func TestRetryOfResumedJobNotBlockedByOwnCapacity(t *testing.T) {
	fw := fakekubeadp.New("tok")
	defer fw.Close()
	const jobID = "job-resume"
	fw.AddJob(&kubeadp.Job{JobID: jobID, Status: "running"})

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	one := int32(1)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{MaxConcurrentJobs: &one},
		Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
	}
	// The other Job the Agent runs, so the capacity is full from the retry's view.
	other := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "other-job", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"}},
		Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("test-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("tok")},
	}
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "test-job", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef:       &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
			ActionRequests: []kubeadpv1alpha1.JobActionRequest{{ID: "retry-1", Type: "retry", By: "alice"}},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:  kubeadpv1alpha1.JobPhaseCompleted,
			JobID:  jobID,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "self-terminated"},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, other, secret, job).
		WithStatusSubresource(job).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}

	changed, err := r.reconcileJobActions(context.Background(), job)
	if err != nil {
		t.Fatalf("reconcileJobActions failed: %v", err)
	}
	if !changed {
		t.Fatalf("expected changed=true")
	}
	if len(job.Status.Actions) != 1 || job.Status.Actions[0].Error != "" {
		t.Fatalf("the retry must be answered despite the full capacity: %+v", job.Status.Actions)
	}
	if c := findCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeActionQueued); c != nil && c.Status == metav1.ConditionTrue {
		t.Errorf("the retry must not wait for the slot the resumed job occupies: %+v", c)
	}
}

// The production scenario: after the restart the worker runs the resumed job
// and another one, and one retry request with a prompt waits. The retry is
// answered by the resumed run, the prompt is delivered to the running job as
// a message, and no second turn starts.
func TestRetryWithPromptOfTwoRunningJobsAnsweredByResume(t *testing.T) {
	fw := fakekubeadp.New("tok")
	defer fw.Close()
	const jobID = "job-resume"
	fw.AddJob(&kubeadp.Job{JobID: jobID, Status: "running"})
	fw.AddJob(&kubeadp.Job{JobID: "job-two", Status: "running"})

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	one := int32(1)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Spec:       kubeadpv1alpha1.AgentSpec{MaxConcurrentJobs: &one},
		Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
	}
	other := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "other-job", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"}},
		Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("test-agent"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("tok")},
	}
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "test-job", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
			ActionRequests: []kubeadpv1alpha1.JobActionRequest{
				{ID: "retry-1", Type: "retry", Prompt: "keep going", By: "alice"},
			},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:  kubeadpv1alpha1.JobPhaseCompleted,
			JobID:  jobID,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "self-terminated"},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, other, secret, job).
		WithStatusSubresource(job).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}

	if _, err := r.reconcileJobActions(context.Background(), job); err != nil {
		t.Fatalf("reconcileJobActions failed: %v", err)
	}
	messages, retries := 0, 0
	for _, req := range fw.Requests() {
		switch req.Path {
		case "/api/v1/jobs/" + jobID + "/message":
			messages++
			if !strings.Contains(string(req.Body), "keep going") {
				t.Errorf("the prompt was not delivered as a message: %q", string(req.Body))
			}
		case "/api/v1/jobs/" + jobID + "/retry":
			retries++
		}
	}
	if messages != 1 {
		t.Errorf("the prompt must be delivered exactly once, got %d message calls", messages)
	}
	if retries != 0 {
		t.Errorf("a second turn must not start, got %d retry calls", retries)
	}
	if len(job.Status.Actions) != 1 || job.Status.Actions[0].Error != "" {
		t.Fatalf("the retry must be answered as done: %+v", job.Status.Actions)
	}
	if c := findCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeActionQueued); c != nil && c.Status == metav1.ConditionTrue {
		t.Errorf("the retry must not wait for the full capacity: %+v", c)
	}
}

// A retry must carry the Job's CURRENT spec.compaction.beforeRetry to the worker
// (Defect-2 fix): the value is read at retry time, not copied from an earlier
// start, so a change made to a finished Job is honoured on the next retry. An
// explicit value on the request (or the kubeadp.io/retry-compact annotation)
// still wins over the spec.
func TestRetryCarriesCurrentCompactionBeforeRetry(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	newFixture := func(t *testing.T, jobID string, beforeRetry *bool) (*fakekubeadp.Worker, *JobReconciler, *kubeadpv1alpha1.Job) {
		t.Helper()
		fw := fakekubeadp.New("tok")
		t.Cleanup(fw.Close)
		// The retry route on the fake worker only dispatches for a registered
		// job, so register this Job's worker job before dispatching the retry.
		fw.AddJob(&kubeadp.Job{JobID: jobID, Status: "completed"})
		agent := &kubeadpv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
			Status:     kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true},
		}
		secret := &corev1.Secret{
			ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("test-agent"), Namespace: "default"},
			Data:       map[string][]byte{KubeadpAPITokenKey: []byte("tok")},
		}
		job := &kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{Name: "test-job", Namespace: "default"},
			Spec: kubeadpv1alpha1.JobSpec{
				AgentRef:   &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
				Compaction: &kubeadpv1alpha1.JobCompaction{BeforeRetry: beforeRetry},
			},
			Status: kubeadpv1alpha1.JobExecutionStatus{
				Phase:  kubeadpv1alpha1.JobPhaseCompleted,
				JobID:  jobID,
				Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "failed"},
			},
		}
		cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret, job).
			WithStatusSubresource(job).Build()
		return fw, &JobReconciler{Client: cl, Scheme: scheme}, job
	}

	t.Run("spec says compact", func(t *testing.T) {
		fw, r, job := newFixture(t, "job-cc-true", ptr.To(true))
		job.Spec.ActionRequests = []kubeadpv1alpha1.JobActionRequest{{ID: "retry-1", Type: "retry", By: "alice"}}
		if _, err := r.reconcileJobActions(context.Background(), job); err != nil {
			t.Fatalf("reconcileJobActions: %v", err)
		}
		if got := fw.RetryCompact("job-cc-true"); got == nil || !*got {
			t.Fatalf("RetryCompact = %v, want true (the retry must carry spec.compaction.beforeRetry)", got)
		}
	})

	t.Run("spec says no compact", func(t *testing.T) {
		fw, r, job := newFixture(t, "job-cc-false", ptr.To(false))
		job.Spec.ActionRequests = []kubeadpv1alpha1.JobActionRequest{{ID: "retry-1", Type: "retry", By: "alice"}}
		if _, err := r.reconcileJobActions(context.Background(), job); err != nil {
			t.Fatalf("reconcileJobActions: %v", err)
		}
		if got := fw.RetryCompact("job-cc-false"); got == nil || *got {
			t.Fatalf("RetryCompact = %v, want false", got)
		}
	})

	// An explicit value on the request still wins over the spec.
	t.Run("explicit request value wins", func(t *testing.T) {
		fw, r, job := newFixture(t, "job-cc-explicit", ptr.To(true))
		job.Spec.ActionRequests = []kubeadpv1alpha1.JobActionRequest{{ID: "retry-1", Type: "retry", Compact: ptr.To(false), By: "alice"}}
		if _, err := r.reconcileJobActions(context.Background(), job); err != nil {
			t.Fatalf("reconcileJobActions: %v", err)
		}
		if got := fw.RetryCompact("job-cc-explicit"); got == nil || *got {
			t.Fatalf("RetryCompact = %v, want false (the explicit request value must win)", got)
		}
	})

	// A change to spec.compaction.beforeRetry on a finished Job is honoured on
	// the next retry: the second retry carries the current value, not the one
	// that applied to the first.
	t.Run("changed spec honoured on next retry", func(t *testing.T) {
		fw, r, job := newFixture(t, "job-cc-changed", ptr.To(true))
		job.Spec.ActionRequests = []kubeadpv1alpha1.JobActionRequest{{ID: "retry-first", Type: "retry", By: "alice"}}
		if _, err := r.reconcileJobActions(context.Background(), job); err != nil {
			t.Fatalf("reconcileJobActions (first): %v", err)
		}
		if got := fw.RetryCompact("job-cc-changed"); got == nil || !*got {
			t.Fatalf("first retry RetryCompact = %v, want true", got)
		}
		// The operator flips the spec on the finished Job, then retries again.
		job.Spec.Compaction.BeforeRetry = ptr.To(false)
		job.Spec.ActionRequests = []kubeadpv1alpha1.JobActionRequest{{ID: "retry-second", Type: "retry", By: "alice"}}
		if _, err := r.reconcileJobActions(context.Background(), job); err != nil {
			t.Fatalf("reconcileJobActions (second): %v", err)
		}
		if got := fw.RetryCompact("job-cc-changed"); got == nil || *got {
			t.Fatalf("second retry RetryCompact = %v, want false (the current spec value must be read at retry time)", got)
		}
	})
}
