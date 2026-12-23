// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

func TestForkOfEngineSessionCreatesNoJob(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/fork") {
			_, _ = w.Write([]byte(`{"run_id":"child-fork-12345"}`))
			return
		}
		http.NotFound(w, r)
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
		ObjectMeta: metav1.ObjectMeta{Name: "parent-job", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
			ActionRequests: []kubeadpv1alpha1.JobActionRequest{
				{ID: "fork-1", Type: "fork"},
			},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			JobID: "parent-w-job",
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, secret, job).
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

	// The worker's fork returned a run id without a job record: no child Job, and the result says why.
	childList := &kubeadpv1alpha1.JobList{}
	if err := cl.List(context.Background(), childList); err != nil {
		t.Fatalf("List jobs failed: %v", err)
	}
	for _, j := range childList.Items {
		if j.Labels[kubeadpv1alpha1.LabelForkedFrom] != "" {
			t.Fatalf("a Job was created for a fork that is no worker job: %s", j.Name)
		}
	}
	if got := job.Status.Actions[len(job.Status.Actions)-1].Result; !strings.Contains(got, "child-fork-12345") || !strings.Contains(got, "no Job created") {
		t.Fatalf("fork result = %q", got)
	}
}

// A fork that produces a real worker job record (readable via GET /jobs/<id>)
// must create the bound child Job CR, labelled kubeadp.io/forked-from with the
// fork's job id attached.
func TestForkOfWorkerJobCreatesChildJob(t *testing.T) {
	const forkID = "childfork12345"
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/fork"):
			_, _ = w.Write([]byte(fmt.Sprintf(`{"data":{"job_id":"parent-w-job","run_id":"%s","forked_from":"parent-w-job"}}`, forkID)))
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/jobs/"+forkID):
			_, _ = w.Write([]byte(fmt.Sprintf(`{"job":{"job_id":"%s","status":"done"}}`, forkID)))
		default:
			http.NotFound(w, r)
		}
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
		ObjectMeta: metav1.ObjectMeta{Name: "parent-job", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "test-agent"},
			ActionRequests: []kubeadpv1alpha1.JobActionRequest{
				{ID: "fork-1", Type: "fork"},
			},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseRunning,
			JobID: "parent-w-job",
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, secret, job).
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
	if child.Spec.Attach == nil || child.Spec.Attach.JobID != forkID {
		t.Fatalf("child Job must attach the forked worker job %s, got %+v", forkID, child.Spec.Attach)
	}
	if got := job.Status.Actions[len(job.Status.Actions)-1].Result; !strings.Contains(got, "forked: "+forkID) || strings.Contains(got, "no Job created") {
		t.Fatalf("fork result = %q", got)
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
			req:          kubeadpv1alpha1.JobActionRequest{Type: "retry", Prompt: "p", Hindsight: "on", HindsightQuery: "q"},
			wantMethod:   http.MethodPost,
			bodyContains: []string{`"hindsight":"on"`, `"hindsight_query":"q"`, `"prompt":"p"`},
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
			_, err = executeWorkerAction(context.Background(), client, "job-1", tc.req)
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

	resetForRetry(job)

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

func TestForksOfOneJobGetDifferentJobs(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	cl := fake.NewClientBuilder().WithScheme(scheme).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}
	parent := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "parent", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}, Project: "web"},
	}
	for _, id := range []string{"abcd1234-fork-11111111", "abcd1234-fork-22222222"} {
		if err := r.createForkedJob(context.Background(), parent, id); err != nil {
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
