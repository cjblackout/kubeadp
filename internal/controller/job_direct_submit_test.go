// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/log"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
)

func newDirectSubmitTestEnv(t *testing.T, handler http.HandlerFunc) (*JobReconciler, *kubeadpv1alpha1.Job, *kubeadpv1alpha1.Agent, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	scheme := runtime.NewScheme()
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add kubeadp scheme: %v", err)
	}
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add core scheme: %v", err)
	}

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "my-agent",
			Namespace: "default",
		},
		Spec: kubeadpv1alpha1.AgentSpec{
			WorkspaceDir: "/workspace",
			Projects:     []kubeadpv1alpha1.ProjectReference{{Name: "workspace"}},
		},
		Status: kubeadpv1alpha1.AgentStatus{
			URL:   srv.URL,
			Ready: true,
		},
	}
	project := &kubeadpv1alpha1.Project{
		ObjectMeta: metav1.ObjectMeta{Name: "workspace", Namespace: "default"},
		Spec: kubeadpv1alpha1.ProjectSpec{
			Repos: []kubeadpv1alpha1.ProjectRepo{{
				Name: "workspace",
				Git:  kubeadpv1alpha1.GitContext{Repository: "https://github.com/o/workspace.git"},
			}},
		},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      KubeadpSecretNameFor(agent),
			Namespace: "default",
		},
		Data: map[string][]byte{
			KubeadpAPITokenKey: []byte("test-token"),
		},
	}
	desc := "do work"
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-job",
			Namespace: "default",
			UID:       types.UID("uid-test-123"),
			Labels:    map[string]string{AgentLabelKey: agent.Name},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef:    &kubeadpv1alpha1.AgentReference{Name: agent.Name},
			Project:     "workspace",
			Description: &desc,
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:    kubeadpv1alpha1.JobPhasePending,
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: agent.Name},
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(agent, job).
		WithObjects(agent, secret, job, project).
		Build()

	r := &JobReconciler{
		Client: cl,
		Scheme: scheme,
	}
	return r, job, agent, srv
}

func TestSubmitJobToWorker_4xxRefusalFailsImmediatelyWithCondition(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		code   string
		msg    string
	}{
		{"400 invalid", http.StatusBadRequest, "worktree_wrong_repo", "wrong repo"},
		{"404 not found", http.StatusNotFound, "worktree_not_found", "External worktree path or job ID does not exist: deadbeef"},
		{"422 unprocessable", http.StatusUnprocessableEntity, "invalid_body", "project is required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			r, job, _, _ := newDirectSubmitTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_ = json.NewEncoder(w).Encode(map[string]string{
					"code":  tc.code,
					"error": tc.msg,
				})
			})
			res, err := r.submitJobToWorker(context.Background(), job, agentConfig{workspaceDir: "/workspace"})
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if res.RequeueAfter != 0 || res.Requeue {
				t.Fatalf("expected no requeue on 4xx refusal, got %+v", res)
			}
			if calls.Load() != 1 {
				t.Fatalf("expected 1 worker call, got %d", calls.Load())
			}
			got := &kubeadpv1alpha1.Job{}
			if err := r.Get(context.Background(), types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, got); err != nil {
				t.Fatalf("get job: %v", err)
			}
			if got.Status.Phase != kubeadpv1alpha1.JobPhaseFailed {
				t.Fatalf("expected Failed phase, got %s", got.Status.Phase)
			}
			if got.Status.StartTime != nil {
				t.Fatalf("expected nil StartTime for refused job, got %v", got.Status.StartTime)
			}
			if got.Status.CompletionTime == nil {
				t.Fatalf("expected non-nil CompletionTime")
			}
			c := meta.FindStatusCondition(got.Status.Conditions, kubeadpv1alpha1.ConditionTypeReady)
			if c == nil || c.Status != metav1.ConditionFalse || c.Reason != "SubmitRefused" {
				t.Fatalf("unexpected Ready condition: %+v", c)
			}
			if !strings.Contains(c.Message, tc.msg) {
				t.Fatalf("expected condition message to contain %q, got %q", tc.msg, c.Message)
			}
		})
	}
}

func TestSubmitJobToWorker_RetryableErrorsBackoffAndRecover(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    int
		wantDelay time.Duration
		wantCount bool
	}{
		{"408 Request Timeout", http.StatusRequestTimeout, directSubmitMaxBackoff, false},
		{"409 Conflict", http.StatusConflict, directSubmitMaxBackoff, false},
		{"429 Too Many Requests", http.StatusTooManyRequests, directSubmitMaxBackoff, false},
		{"502 Bad Gateway", http.StatusBadGateway, directSubmitMaxBackoff, false},
		{"503 Service Unavailable", http.StatusServiceUnavailable, directSubmitMaxBackoff, false},
		{"504 Gateway Timeout", http.StatusGatewayTimeout, directSubmitMaxBackoff, false},
		{"500 Internal Server Error", http.StatusInternalServerError, directSubmitBaseBackoff, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
			r, job, _, _ := newDirectSubmitTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				if n == 1 {
					w.WriteHeader(tc.status)
					_ = json.NewEncoder(w).Encode(map[string]string{"code": "transient", "error": "try again"})
					return
				}
				w.WriteHeader(http.StatusOK)
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"job_id": "abc12345"}})
			})
			fakeClock := &fakePassiveClock{now: now}
			r.Clock = fakeClock

			res, err := r.submitJobToWorker(context.Background(), job, agentConfig{workspaceDir: "/workspace"})
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if res.RequeueAfter != tc.wantDelay {
				t.Fatalf("expected backoff %s, got %s", tc.wantDelay, res.RequeueAfter)
			}
			got := &kubeadpv1alpha1.Job{}
			_ = r.Get(context.Background(), types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, got)
			if got.Status.Phase != kubeadpv1alpha1.JobPhasePending {
				t.Fatalf("expected Pending while retrying, got %s", got.Status.Phase)
			}
			if got.Status.StartTime != nil {
				t.Fatalf("expected StartTime nil while Pending")
			}
			c := meta.FindStatusCondition(got.Status.Conditions, kubeadpv1alpha1.ConditionTypeReady)
			if c == nil || c.Reason != "SubmitRetrying" || !strings.Contains(c.Message, "try again") {
				t.Fatalf("unexpected retrying condition: %+v", c)
			}
			_, hasAttempts := got.Annotations[directSubmitAttemptsAnnotation]
			if hasAttempts != tc.wantCount {
				t.Fatalf("expected hasAttempts=%v, got %v (annotations=%v)", tc.wantCount, hasAttempts, got.Annotations)
			}

			// Advance past backoff and verify recovery.
			fakeClock.Step(tc.wantDelay + time.Second)
			res, err = r.submitJobToWorker(context.Background(), got, agentConfig{workspaceDir: "/workspace"})
			if err != nil {
				t.Fatalf("unexpected err on retry: %v", err)
			}
			_ = r.Get(context.Background(), types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, got)
			if got.Status.Phase != kubeadpv1alpha1.JobPhaseRunning || got.Status.JobID != "abc12345" {
				t.Fatalf("expected Running with jobId abc12345, got phase=%s id=%s", got.Status.Phase, got.Status.JobID)
			}
			if got.Status.StartTime == nil {
				t.Fatalf("expected StartTime set after worker start")
			}
		})
	}
}

// A worker at its max-parallel limit answers start with HTTP 400 and code
// parallel_limit. That must NOT be treated as a final refusal (which would
// fail the Job) and must NOT count toward the attempt limit: the Job stays
// Pending with a condition that says the agent is busy, and starts once the
// worker reports a free slot.
func TestSubmitJobToWorker_ParallelLimitKeepsJobPendingUntilSlotFrees(t *testing.T) {
	const busyMsg = "Cannot start new job: 1 job(s) are already running, which reaches the max-parallel limit of 1."
	var calls atomic.Int32
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	r, job, _, _ := newDirectSubmitTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"code": "parallel_limit", "error": busyMsg})
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"job_id": "abc12345"}})
	})
	fakeClock := &fakePassiveClock{now: now}
	r.Clock = fakeClock

	// First submit: the worker is full. The Job must stay Pending (not Failed),
	// requeue, and be given a busy condition.
	res, err := r.submitJobToWorker(context.Background(), job, agentConfig{workspaceDir: "/workspace"})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if res.RequeueAfter != directSubmitMaxBackoff {
		t.Fatalf("expected requeue after %s, got %s", directSubmitMaxBackoff, res.RequeueAfter)
	}
	got := &kubeadpv1alpha1.Job{}
	_ = r.Get(context.Background(), types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, got)
	if got.Status.Phase != kubeadpv1alpha1.JobPhasePending {
		t.Fatalf("expected Pending while agent is busy, got %s", got.Status.Phase)
	}
	if got.Status.StartTime != nil {
		t.Fatalf("expected StartTime nil while Pending")
	}
	if got.Status.CompletionTime != nil {
		t.Fatalf("expected no CompletionTime for a busy (non-final) refusal")
	}
	if got.Status.JobID != "" {
		t.Fatalf("expected no JobID while still pending, got %s", got.Status.JobID)
	}
	c := meta.FindStatusCondition(got.Status.Conditions, kubeadpv1alpha1.ConditionTypeReady)
	if c == nil || c.Status != metav1.ConditionFalse || c.Reason != "SubmitRetrying" {
		t.Fatalf("expected SubmitRetrying condition, got %+v", c)
	}
	if !strings.Contains(c.Message, "parallel limit") {
		t.Fatalf("expected busy condition to mention the parallel limit, got %q", c.Message)
	}
	// A parallel-limit wait must not count as a failed attempt.
	if _, hasAttempts := got.Annotations[directSubmitAttemptsAnnotation]; hasAttempts {
		t.Fatalf("expected no attempt-counting for a parallel-limit wait, got annotations=%v", got.Annotations)
	}

	// Advance past the backoff; the worker now has a free slot.
	fakeClock.Step(directSubmitMaxBackoff + time.Second)
	res, err = r.submitJobToWorker(context.Background(), got, agentConfig{workspaceDir: "/workspace"})
	if err != nil {
		t.Fatalf("unexpected err on retry: %v", err)
	}
	_ = r.Get(context.Background(), types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, got)
	if got.Status.Phase != kubeadpv1alpha1.JobPhaseRunning || got.Status.JobID != "abc12345" {
		t.Fatalf("expected Running with jobId abc12345 once a slot freed, got phase=%s id=%s", got.Status.Phase, got.Status.JobID)
	}
	if got.Status.StartTime == nil {
		t.Fatalf("expected StartTime set after worker start")
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 2 worker calls, got %d", calls.Load())
	}
}

func TestSubmitJobToWorker_UnreachableTenMinutesStartsOnce(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	var up atomic.Bool
	var started atomic.Int32
	var keys []string

	r, job, _, _ := newDirectSubmitTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if k, ok := body["idempotency_key"].(string); ok {
			keys = append(keys, k)
		}
		w.Header().Set("Content-Type", "application/json")
		if !up.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_ = json.NewEncoder(w).Encode(map[string]string{"code": "unavailable", "error": "restarting"})
			return
		}
		started.Add(1)
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"job_id": "recovered-1"}})
	})
	fakeClock := &fakePassiveClock{now: now}
	r.Clock = fakeClock

	var rvAfterFirst string
	// Simulate 10 minutes of outage (20 attempts at 30s capped backoff).
	for i := 0; i < 20; i++ {
		got := &kubeadpv1alpha1.Job{}
		if err := r.Get(context.Background(), types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, got); err != nil {
			t.Fatalf("get job: %v", err)
		}
		res, err := r.submitJobToWorker(context.Background(), got, agentConfig{workspaceDir: "/workspace"})
		if err != nil {
			t.Fatalf("attempt %d unexpected err: %v", i+1, err)
		}
		if res.RequeueAfter != directSubmitMaxBackoff {
			t.Fatalf("attempt %d expected capped backoff %s, got %s", i+1, directSubmitMaxBackoff, res.RequeueAfter)
		}
		_ = r.Get(context.Background(), types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, got)
		if got.Status.Phase != kubeadpv1alpha1.JobPhasePending {
			t.Fatalf("attempt %d expected Pending during outage, got %s", i+1, got.Status.Phase)
		}
		if _, exists := got.Annotations[directSubmitAttemptsAnnotation]; exists {
			t.Fatalf("attempt %d transient outage must not increment %s", i+1, directSubmitAttemptsAnnotation)
		}
		if i == 0 {
			rvAfterFirst = got.ResourceVersion
		} else if got.ResourceVersion != rvAfterFirst {
			t.Fatalf("attempt %d expected no status/annotation churn when unchanged (rv %s != %s)", i+1, got.ResourceVersion, rvAfterFirst)
		}
		fakeClock.Step(res.RequeueAfter)
	}

	// Worker comes back after 10 minutes.
	up.Store(true)
	got := &kubeadpv1alpha1.Job{}
	_ = r.Get(context.Background(), types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, got)
	if _, err := r.submitJobToWorker(context.Background(), got, agentConfig{workspaceDir: "/workspace"}); err != nil {
		t.Fatalf("recovery submit err: %v", err)
	}
	_ = r.Get(context.Background(), types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, got)
	if got.Status.Phase != kubeadpv1alpha1.JobPhaseRunning || got.Status.JobID != "recovered-1" {
		t.Fatalf("expected Running recovered-1, got phase=%s id=%s", got.Status.Phase, got.Status.JobID)
	}
	if started.Load() != 1 {
		t.Fatalf("expected worker job to start exactly once, got %d", started.Load())
	}
	for i, k := range keys {
		if k != string(job.UID) {
			t.Fatalf("request %d used wrong idempotency_key %q (want %q)", i, k, job.UID)
		}
	}
}

func TestSubmitJobToWorker_ClientTimeoutThenSuccessUsesSameKey(t *testing.T) {
	var calls atomic.Int32
	jobsByKey := map[string]string{}
	var created int

	r, job, _, _ := newDirectSubmitTestEnv(t, func(w http.ResponseWriter, req *http.Request) {
		n := calls.Add(1)
		var body map[string]any
		_ = json.NewDecoder(req.Body).Decode(&body)
		key, _ := body["idempotency_key"].(string)
		jobID, exists := jobsByKey[key]
		if !exists {
			created++
			jobID = "idem-job-1"
			jobsByKey[key] = jobID
		}
		if n == 1 {
			// Drop connection to trigger transport error / client timeout path.
			hj, ok := w.(http.Hijacker)
			if ok {
				if conn, _, err := hj.Hijack(); err == nil {
					_ = conn.Close()
					return
				}
			}
			w.WriteHeader(http.StatusGatewayTimeout)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"job_id": jobID}})
	})

	res, err := r.submitJobToWorker(context.Background(), job, agentConfig{workspaceDir: "/workspace"})
	if err != nil {
		t.Fatalf("first submit unexpected err: %v", err)
	}
	if res.RequeueAfter != directSubmitMaxBackoff {
		t.Fatalf("expected capped backoff %s after timeout/disconnect, got %s", directSubmitMaxBackoff, res.RequeueAfter)
	}
	got := &kubeadpv1alpha1.Job{}
	_ = r.Get(context.Background(), types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, got)
	if got.Status.Phase != kubeadpv1alpha1.JobPhasePending {
		t.Fatalf("expected Pending after timeout, got %s", got.Status.Phase)
	}
	if _, exists := got.Annotations[directSubmitAttemptsAnnotation]; exists {
		t.Fatalf("transport/timeout error must not count toward attempt limit")
	}

	if _, err := r.submitJobToWorker(context.Background(), got, agentConfig{workspaceDir: "/workspace"}); err != nil {
		t.Fatalf("second submit unexpected err: %v", err)
	}
	_ = r.Get(context.Background(), types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, got)
	if got.Status.Phase != kubeadpv1alpha1.JobPhaseRunning || got.Status.JobID != "idem-job-1" {
		t.Fatalf("expected Running idem-job-1, got phase=%s id=%s", got.Status.Phase, got.Status.JobID)
	}
	if created != 1 {
		t.Fatalf("expected exactly 1 worker job created for idempotent retry, got %d", created)
	}
}

func TestSubmitJobToWorker_AgentWorkerUnreachableConditionSkipsProbe(t *testing.T) {
	var calls atomic.Int32
	r, job, agent, _ := newDirectSubmitTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	})
	meta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
		Type:    kubeadpv1alpha1.ConditionTypeWorkerReachable,
		Status:  metav1.ConditionFalse,
		Reason:  "WorkerUnreachable",
		Message: "connection refused",
	})
	if err := r.Status().Update(context.Background(), agent); err != nil {
		t.Fatalf("update agent status: %v", err)
	}

	res, err := r.submitJobToWorker(context.Background(), job, agentConfig{workspaceDir: "/workspace"})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if calls.Load() != 0 {
		t.Fatalf("expected 0 worker HTTP calls while WorkerReachable=False, got %d", calls.Load())
	}
	if res.RequeueAfter != directSubmitMaxBackoff {
		t.Fatalf("expected capped backoff %s, got %s", directSubmitMaxBackoff, res.RequeueAfter)
	}
	got := &kubeadpv1alpha1.Job{}
	_ = r.Get(context.Background(), types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, got)
	if got.Status.Phase != kubeadpv1alpha1.JobPhasePending {
		t.Fatalf("expected Pending while agent reports worker unreachable, got %s", got.Status.Phase)
	}
	c := meta.FindStatusCondition(got.Status.Conditions, kubeadpv1alpha1.ConditionTypeReady)
	if c == nil || c.Status != metav1.ConditionFalse || c.Reason != "SubmitRetrying" {
		t.Fatalf("expected Ready=False SubmitRetrying, got %+v", c)
	}
}

func TestSubmitJobToWorker_RetryLimitFailsJob(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	r, job, _, _ := newDirectSubmitTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"code": "internal", "error": "boom"})
	})
	fakeClock := &fakePassiveClock{now: now}
	r.Clock = fakeClock

	var prevDelay time.Duration
	for attempt := 1; attempt <= directSubmitMaxAttempts; attempt++ {
		got := &kubeadpv1alpha1.Job{}
		if err := r.Get(context.Background(), types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, got); err != nil {
			t.Fatalf("get job: %v", err)
		}
		res, err := r.submitJobToWorker(context.Background(), got, agentConfig{workspaceDir: "/workspace"})
		if err != nil {
			t.Fatalf("attempt %d unexpected err: %v", attempt, err)
		}
		if attempt < directSubmitMaxAttempts {
			if res.RequeueAfter <= 0 || (prevDelay > 0 && res.RequeueAfter < prevDelay) {
				t.Fatalf("attempt %d expected exponential backoff >= %s, got %s", attempt, prevDelay, res.RequeueAfter)
			}
			prevDelay = res.RequeueAfter
			fakeClock.Step(res.RequeueAfter + time.Second)
		} else {
			if res.RequeueAfter != 0 {
				t.Fatalf("expected no requeue after max attempts, got %s", res.RequeueAfter)
			}
		}
	}

	got := &kubeadpv1alpha1.Job{}
	_ = r.Get(context.Background(), types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, got)
	if got.Status.Phase != kubeadpv1alpha1.JobPhaseFailed {
		t.Fatalf("expected Failed after retry limit, got %s", got.Status.Phase)
	}
	c := meta.FindStatusCondition(got.Status.Conditions, kubeadpv1alpha1.ConditionTypeReady)
	if c == nil || c.Reason != "SubmitFailed" || !strings.Contains(c.Message, "boom") {
		t.Fatalf("unexpected failed condition: %+v", c)
	}
}

// The worker accepted the job, but the write of its id failed: the Job keeps its
// slot and binds to the same worker job, also when the Agent is full by now.
func TestInitializeJob_AdmittedJobIsNotQueuedAgain(t *testing.T) {
	r, job, agent, _ := newDirectSubmitTestEnv(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"job_id": "worker-1"}})
	})
	r.Recorder = events.NewFakeRecorder(10)
	ctx := context.Background()
	limit := int32(1)
	agent.Spec.MaxConcurrentJobs = &limit
	if err := r.Update(ctx, agent); err != nil {
		t.Fatalf("limit agent: %v", err)
	}
	other := job.DeepCopy()
	other.ObjectMeta = metav1.ObjectMeta{Name: "other", Namespace: job.Namespace, Labels: job.Labels}
	other.Status = kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning, JobID: "worker-0"}
	if err := r.Create(ctx, other); err != nil {
		t.Fatalf("create running job: %v", err)
	}
	if err := r.Status().Update(ctx, other); err != nil {
		t.Fatalf("set running status: %v", err)
	}

	got := &kubeadpv1alpha1.Job{}
	key := types.NamespacedName{Name: job.Name, Namespace: job.Namespace}
	if err := r.Get(ctx, key, got); err != nil {
		t.Fatalf("get job: %v", err)
	}
	if _, err := r.initializeJob(ctx, got); err != nil {
		t.Fatalf("initializeJob: %v", err)
	}
	if err := r.Get(ctx, key, got); err != nil {
		t.Fatalf("get job: %v", err)
	}
	if got.Status.Phase != kubeadpv1alpha1.JobPhaseRunning || got.Status.JobID != "worker-1" {
		t.Fatalf("got phase %s, job id %q; want Running, worker-1", got.Status.Phase, got.Status.JobID)
	}
}

func TestAgentLoad_CountsPendingDirectSubmitJob(t *testing.T) {
	r, _, agent, _ := newDirectSubmitTestEnv(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	running, ahead, err := r.agentLoad(context.Background(), agent.Namespace, agent.Name, "other-job", time.Now(), time.Now())
	if err != nil {
		t.Fatalf("agentLoad err: %v", err)
	}
	if running != 1 || ahead != 0 {
		t.Fatalf("expected pending direct-submit job to occupy 1 slot (running=1, ahead=0), got running=%d ahead=%d", running, ahead)
	}
}

func TestBuildStartRequest_IncludesIdempotencyKeyAndOptions(t *testing.T) {
	sandbox := true
	plan := false
	hsEnabled := true
	engine := kubeadpv1alpha1.AgentEngineOpenCode
	desc := "fix the bug"
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-job",
			Namespace: "default",
			UID:       types.UID("uid-1234-5678"),
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef:     &kubeadpv1alpha1.AgentReference{Name: "my-agent"},
			Project:      "my-project",
			Description:  &desc,
			GitRef:       "main",
			Model:        "claude-sonnet",
			Effort:       "high",
			Sandbox:      &sandbox,
			Plan:         &plan,
			AddDirs:      []string{"/extra"},
			Proxy:        "http://proxy:8080",
			FromWorktree: "/wt",
			FromPatch:    &kubeadpv1alpha1.FromPatchSource{Text: "diff --git"},
			Hindsight: &kubeadpv1alpha1.JobHindsight{
				Enabled: &hsEnabled,
				Query:   "recent",
			},
			Compaction: &kubeadpv1alpha1.JobCompaction{
				BeforeRetry: boolPtr(false),
			},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			HindsightBank: "kubeadp",
		},
	}

	cfg := agentConfig{
		engine: &engine,
	}

	req := buildStartRequest(job, cfg, "my-project")
	if req.IdempotencyKey != "uid-1234-5678" {
		t.Fatalf("expected IdempotencyKey uid-1234-5678, got %q", req.IdempotencyKey)
	}
	if req.Project != "my-project" || req.Prompt != "fix the bug" {
		t.Fatalf("unexpected project/prompt: %+v", req)
	}
	if req.Engine != "opencode" || req.Model != "claude-sonnet" || req.Effort != "high" {
		t.Fatalf("unexpected engine/model/effort: %+v", req)
	}
	if !req.Sandbox || req.Plan {
		t.Fatalf("unexpected sandbox/plan: %+v", req)
	}
	if req.Hindsight != "on" || req.HindsightBank != "kubeadp" || req.HindsightQuery != "recent" {
		t.Fatalf("unexpected hindsight: %+v", req)
	}
	if req.CompactBeforeRetry == nil || *req.CompactBeforeRetry != false {
		t.Fatalf("expected CompactBeforeRetry false, got %+v", req.CompactBeforeRetry)
	}
}

func TestBuildStartRequest_ReviewJobSetsReviewOfAndPlan(t *testing.T) {
	plan := true
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "parent-review-1",
			Namespace: "default",
			UID:       types.UID("review-uid-1"),
			Labels:    map[string]string{kubeadpv1alpha1.LabelReviewedFrom: "parent"},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef:     &kubeadpv1alpha1.AgentReference{Name: "my-agent"},
			Project:      "my-project",
			FromWorktree: "parent-worker-1",
			Plan:         &plan,
		},
	}
	req := buildStartRequest(job, agentConfig{}, "my-project")
	if req.IdempotencyKey != "review-uid-1" {
		t.Fatalf("IdempotencyKey = %q, want review-uid-1", req.IdempotencyKey)
	}
	if req.ReviewOf != "parent-worker-1" {
		t.Fatalf("ReviewOf = %q, want parent-worker-1", req.ReviewOf)
	}
	if !req.Plan {
		t.Fatalf("expected Plan=true for review job")
	}
}

func TestApplyJobDefaults(t *testing.T) {
	on, off := true, false
	defaults := &kubeadpv1alpha1.JobDefaultsConfig{
		Effort:    "high",
		Sandbox:   &on,
		Proxy:     "http://proxy:3128",
		Hindsight: &kubeadpv1alpha1.JobHindsight{Enabled: &off, Query: "q"},
	}

	var req kubeadp.StartRequest
	applyJobDefaults(&req, &kubeadpv1alpha1.Job{}, agentConfig{}, defaults)
	if req.Effort != "high" || !req.Sandbox || req.Proxy != "http://proxy:3128" || req.Hindsight != "off" || req.HindsightQuery != "q" {
		t.Fatalf("defaults not applied: %+v", req)
	}

	// The Job and then its Agent win over the defaults.
	job := &kubeadpv1alpha1.Job{Spec: kubeadpv1alpha1.JobSpec{Sandbox: &off}}
	agent := agentConfig{worker: &kubeadpv1alpha1.WorkerConfig{
		DefaultEffort: "low",
		Hindsight:     &kubeadpv1alpha1.WorkerHindsightConfig{Enabled: &on},
	}}
	req = kubeadp.StartRequest{Proxy: "http://own:3128"}
	applyJobDefaults(&req, job, agent, defaults)
	if req.Effort != "" || req.Sandbox || req.Proxy != "http://own:3128" || req.Hindsight != "" {
		t.Fatalf("defaults replaced own settings: %+v", req)
	}
}

// A Job deleted while the worker starts it must stay until its worker job is
// stopped; without the finalizer the object would be gone and the job run on.
func TestSubmitJobToWorker_DeletedDuringTheStartIsKeptForItsCleanup(t *testing.T) {
	var r *JobReconciler
	var job *kubeadpv1alpha1.Job
	r, job, _, _ = newDirectSubmitTestEnv(t, func(w http.ResponseWriter, _ *http.Request) {
		if err := r.Delete(context.Background(), job.DeepCopy()); err != nil {
			t.Errorf("delete during the start: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"job_id": "w-1"}})
	})
	if _, err := r.submitJobToWorker(context.Background(), job, agentConfig{workspaceDir: "/workspace"}); err != nil {
		t.Fatal(err)
	}
	got := &kubeadpv1alpha1.Job{}
	if err := r.Get(context.Background(), types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, got); err != nil {
		t.Fatalf("the Job must stay until its worker job is cleaned up: %v", err)
	}
	if got.DeletionTimestamp.IsZero() || !controllerutil.ContainsFinalizer(got, kubeadpv1alpha1.WorkerJobFinalizer) {
		t.Fatalf("want a deleted Job held by the worker-job finalizer, got %+v", got.ObjectMeta)
	}
}

// A Job deleted before its start, still known to the caller, starts nothing.
func TestSubmitJobToWorker_DeletedBeforeTheStartStartsNothing(t *testing.T) {
	var calls atomic.Int32
	r, job, _, _ := newDirectSubmitTestEnv(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	})
	if err := r.Delete(context.Background(), job.DeepCopy()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.submitJobToWorker(context.Background(), job, agentConfig{workspaceDir: "/workspace"}); err != nil {
		t.Fatal(err)
	}
	if n := calls.Load(); n != 0 {
		t.Fatalf("a deleted Job was sent to the agent %d times", n)
	}
}

// The requeue delay depends on what the start attempt found: while the agent
// prepares the job (submit context expired, or 409 start_in_progress) the Job
// requeues quickly, because the repeated request with the same idempotency key
// binds it as soon as the agent answers. Every other transient error keeps the
// 30-second backoff, and a permanent server error counts toward the attempt
// limit.
func TestSubmitJobToWorker_RequeueTimePerError(t *testing.T) {
	transientBody := func(code string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"code": code, "error": "try again"})
		}
	}
	for _, tc := range []struct {
		name          string
		handler       http.HandlerFunc
		shrinkTimeout bool
		wantDelay     time.Duration
		wantReason    string
		wantAttempts  bool
	}{
		{
			name: "submit context expired",
			handler: func(w http.ResponseWriter, r *http.Request) {
				// Block until the request context is done, with a bound: an
				// HTTP/1 server does not notice a client abort while the
				// handler does no connection I/O, so the context may stay open
				// after the client gave up. The bound keeps the test (and the
				// server shutdown) finite; the client's 100 ms deadline fires
				// first either way.
				select {
				case <-r.Context().Done():
				case <-time.After(500 * time.Millisecond):
				}
				w.WriteHeader(http.StatusGatewayTimeout)
			},
			shrinkTimeout: true,
			wantDelay:     directSubmitPreparingRequeue,
			wantReason:    "AgentPreparing",
		},
		{
			name:       "409 start_in_progress",
			handler:    transientBody(codeStartInProgress),
			wantDelay:  directSubmitPreparingRequeue,
			wantReason: "AgentPreparing",
		},
		{
			name:       "409 other code",
			handler:    transientBody("transient"),
			wantDelay:  directSubmitMaxBackoff,
			wantReason: "SubmitRetrying",
		},
		{
			name: "429 Too Many Requests",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusTooManyRequests)
				_ = json.NewEncoder(w).Encode(map[string]string{"code": "slow_down", "error": "try again"})
			},
			wantDelay:  directSubmitMaxBackoff,
			wantReason: "SubmitRetrying",
		},
		{
			name: "503 Service Unavailable",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusServiceUnavailable)
				_ = json.NewEncoder(w).Encode(map[string]string{"code": "unavailable", "error": "restarting"})
			},
			wantDelay:  directSubmitMaxBackoff,
			wantReason: "SubmitRetrying",
		},
		{
			name: "connection dropped",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				// Drop the connection without answering: the client sees a
				// transport error (like a refused connection), not an HTTP
				// response. A closed random port is not usable here, because
				// the port may be taken by another process before the dial.
				if h, ok := w.(http.Hijacker); ok {
					if conn, _, err := h.Hijack(); err == nil {
						_ = conn.Close()
					}
				}
			},
			wantDelay:  directSubmitMaxBackoff,
			wantReason: "SubmitRetrying",
		},
		{
			name: "500 Internal Server Error",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]string{"code": "internal", "error": "boom"})
			},
			wantDelay:    directSubmitBaseBackoff,
			wantReason:   "SubmitRetrying",
			wantAttempts: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.shrinkTimeout {
				orig := directSubmitTimeout
				directSubmitTimeout = 100 * time.Millisecond
				t.Cleanup(func() { directSubmitTimeout = orig })
			}
			handler := tc.handler
			if handler == nil {
				handler = func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusInternalServerError)
				}
			}
			r, job, _, _ := newDirectSubmitTestEnv(t, handler)
			r.Clock = &fakePassiveClock{now: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)}

			res, err := r.submitJobToWorker(context.Background(), job, agentConfig{workspaceDir: "/workspace"})
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if res.RequeueAfter != tc.wantDelay {
				t.Fatalf("expected requeue after %s, got %s", tc.wantDelay, res.RequeueAfter)
			}
			got := &kubeadpv1alpha1.Job{}
			_ = r.Get(context.Background(), types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, got)
			if got.Status.Phase != kubeadpv1alpha1.JobPhasePending {
				t.Fatalf("expected Pending, got %s", got.Status.Phase)
			}
			c := meta.FindStatusCondition(got.Status.Conditions, kubeadpv1alpha1.ConditionTypeReady)
			if c == nil || c.Reason != tc.wantReason {
				t.Fatalf("expected Ready reason %s, got %+v", tc.wantReason, c)
			}
			if _, hasAttempts := got.Annotations[directSubmitAttemptsAnnotation]; hasAttempts != tc.wantAttempts {
				t.Fatalf("expected hasAttempts=%v, got %v (annotations=%v)", tc.wantAttempts, hasAttempts, got.Annotations)
			}
		})
	}
}

// A start the agent answers 409 start_in_progress for keeps the Job pending
// with a quick requeue and the preparing condition; when the start finally
// answers with the job, the Job binds exactly once and is not submitted again.
func TestSubmitJobToWorker_409TwiceThenStartBindsOnce(t *testing.T) {
	const workerJobID = "agent-prepared-1"
	var calls atomic.Int32
	var mu sync.Mutex
	var keys []string

	r, job, _, _ := newDirectSubmitTestEnv(t, func(w http.ResponseWriter, req *http.Request) {
		n := calls.Add(1)
		var body map[string]any
		_ = json.NewDecoder(req.Body).Decode(&body)
		if k, ok := body["idempotency_key"].(string); ok {
			mu.Lock()
			keys = append(keys, k)
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		if n <= 2 {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"code": "start_in_progress", "error": "a start with this idempotency key is already in progress"})
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"job_id": workerJobID}})
	})
	r.Clock = &fakePassiveClock{now: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)}
	cfg := agentConfig{workspaceDir: "/workspace"}

	// First 409: quick requeue, preparing condition, still Pending.
	res, err := r.submitJobToWorker(context.Background(), job, cfg)
	if err != nil {
		t.Fatalf("first submit unexpected err: %v", err)
	}
	if res.RequeueAfter != directSubmitPreparingRequeue {
		t.Fatalf("expected requeue after %s, got %s", directSubmitPreparingRequeue, res.RequeueAfter)
	}
	got := &kubeadpv1alpha1.Job{}
	_ = r.Get(context.Background(), types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, got)
	if got.Status.Phase != kubeadpv1alpha1.JobPhasePending || got.Status.JobID != "" {
		t.Fatalf("expected Pending without JobID after 409, got phase=%s id=%q", got.Status.Phase, got.Status.JobID)
	}
	c := meta.FindStatusCondition(got.Status.Conditions, kubeadpv1alpha1.ConditionTypeReady)
	if c == nil || c.Reason != "AgentPreparing" {
		t.Fatalf("expected AgentPreparing condition, got %+v", c)
	}
	if strings.Contains(c.Message, "kubeadp api error") || strings.Contains(c.Message, "context deadline") {
		t.Fatalf("condition message must not carry the raw Go error text: %q", c.Message)
	}
	rvAfterFirst := got.ResourceVersion

	// Second 409: same requeue, and nothing changed, so no status write.
	res, err = r.submitJobToWorker(context.Background(), got, cfg)
	if err != nil {
		t.Fatalf("second submit unexpected err: %v", err)
	}
	if res.RequeueAfter != directSubmitPreparingRequeue {
		t.Fatalf("expected requeue after %s, got %s", directSubmitPreparingRequeue, res.RequeueAfter)
	}
	_ = r.Get(context.Background(), types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, got)
	if got.ResourceVersion != rvAfterFirst {
		t.Fatalf("expected no status churn while the condition is unchanged (rv %s != %s)", rvAfterFirst, got.ResourceVersion)
	}
	c = meta.FindStatusCondition(got.Status.Conditions, kubeadpv1alpha1.ConditionTypeReady)
	if c == nil || c.Reason != "AgentPreparing" {
		t.Fatalf("expected AgentPreparing condition to persist, got %+v", c)
	}

	// The start answers with the job: the Job binds.
	res, err = r.submitJobToWorker(context.Background(), got, cfg)
	if err != nil {
		t.Fatalf("third submit unexpected err: %v", err)
	}
	_ = r.Get(context.Background(), types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, got)
	if got.Status.Phase != kubeadpv1alpha1.JobPhaseRunning || got.Status.JobID != workerJobID {
		t.Fatalf("expected Running %s, got phase=%s id=%q", workerJobID, got.Status.Phase, got.Status.JobID)
	}
	if got.Status.StartTime == nil {
		t.Fatalf("expected StartTime set after the bind")
	}
	c = meta.FindStatusCondition(got.Status.Conditions, kubeadpv1alpha1.ConditionTypeReady)
	if c == nil || c.Status != metav1.ConditionTrue || c.Reason != "WorkerJobStarted" {
		t.Fatalf("expected WorkerJobStarted condition, got %+v", c)
	}

	// Already bound: a further reconcile submits nothing.
	if _, err := r.submitJobToWorker(context.Background(), got, cfg); err != nil {
		t.Fatalf("fourth submit unexpected err: %v", err)
	}
	if n := calls.Load(); n != 3 {
		t.Fatalf("expected 3 worker calls (two 409s, one bind), got %d", n)
	}
	for i, k := range keys {
		if k != string(job.UID) {
			t.Fatalf("request %d used wrong idempotency_key %q (want %q)", i+1, k, job.UID)
		}
	}
}

// A wait in the preparing state that spans many reconciles produces one begin
// line and one end line, not one line per reconcile.
func TestSubmitJobToWorker_AgentPreparingLogsOneLinePerEpisode(t *testing.T) {
	var mu sync.Mutex
	var lines []string
	capture := funcr.New(func(prefix, args string) {
		mu.Lock()
		lines = append(lines, prefix+args)
		mu.Unlock()
	}, funcr.Options{Verbosity: 1})

	var calls atomic.Int32
	r, job, _, _ := newDirectSubmitTestEnv(t, func(w http.ResponseWriter, _ *http.Request) {
		n := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n <= 2 {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]string{"code": "start_in_progress", "error": "in progress"})
			return
		}
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]string{"job_id": "log-job-1"}})
	})
	// A unique name keeps this test independent of the process-wide logging
	// state map.
	logJob := job.DeepCopy()
	logJob.Name = "preparing-log-job"
	logJob.ResourceVersion = ""
	if err := r.Client.Create(context.Background(), logJob); err != nil {
		t.Fatalf("create log job: %v", err)
	}
	r.Clock = &fakePassiveClock{now: time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)}
	ctx := log.IntoContext(context.Background(), capture)
	cfg := agentConfig{workspaceDir: "/workspace"}

	// Two 409s (the agent keeps preparing), then the start answers.
	var current *kubeadpv1alpha1.Job
	for i := 0; i < 3; i++ {
		if i == 0 {
			current = logJob
		} else {
			current = &kubeadpv1alpha1.Job{}
			if err := r.Get(ctx, types.NamespacedName{Name: logJob.Name, Namespace: logJob.Namespace}, current); err != nil {
				t.Fatalf("get job: %v", err)
			}
		}
		if _, err := r.submitJobToWorker(ctx, current, cfg); err != nil {
			t.Fatalf("submit %d: %v", i+1, err)
		}
	}

	// funcr renders each pair with the key and the string value quoted:
	// "state"="begun".
	begun, ended := 0, 0
	mu.Lock()
	for _, line := range lines {
		if strings.Contains(line, `"state"="begun"`) {
			begun++
		}
		if strings.Contains(line, `"state"="ended"`) {
			ended++
		}
	}
	mu.Unlock()
	if begun != 1 {
		t.Fatalf("expected exactly one begin line for the preparing state, got %d (lines: %v)", begun, lines)
	}
	if ended != 1 {
		t.Fatalf("expected exactly one end line for the preparing state, got %d (lines: %v)", ended, lines)
	}
}
