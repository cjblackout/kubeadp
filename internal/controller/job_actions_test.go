// Copyright Contributors to the KubeOpenCode project

package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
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
	_ = kubeopenv1alpha1.AddToScheme(scheme)

	agent := &kubeopenv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Status:     kubeopenv1alpha1.AgentStatus{URL: srv.URL},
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
	var reqs []kubeopenv1alpha1.JobActionRequest
	for i, typ := range actionTypes {
		reqs = append(reqs, kubeopenv1alpha1.JobActionRequest{
			ID:     "act-" + typ,
			Type:   typ,
			Prompt: "prompt-" + typ,
			By:     "alice",
		})
		_ = i
	}

	job := &kubeopenv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-job",
			Namespace: "default",
			Annotations: map[string]string{
				kubeopenv1alpha1.AnnotationRetryNonce:  "nonce-1",
				kubeopenv1alpha1.AnnotationRetryPrompt: "try again",
			},
		},
		Spec: kubeopenv1alpha1.JobSpec{
			AgentRef:       &kubeopenv1alpha1.AgentReference{Name: "test-agent"},
			ActionRequests: reqs,
		},
		Status: kubeopenv1alpha1.JobExecutionStatus{
			Phase: kubeopenv1alpha1.JobPhaseCompleted,
			JobID: "job-123",
			Worker: &kubeopenv1alpha1.WorkerJobStatus{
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
	if job.Status.Phase != kubeopenv1alpha1.JobPhaseRunning {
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

func TestBuildJobSubmitCommand_AllFieldsPassed(t *testing.T) {
	sandbox := true
	plan := true
	hsEnabled := true
	job := &kubeopenv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "t1", Namespace: "default"},
		Spec: kubeopenv1alpha1.JobSpec{
			Project:      "my-proj",
			GitRef:       "feature/x",
			Model:        "anthropic/claude-3-7",
			Effort:       "high",
			Sandbox:      &sandbox,
			AddDirs:      []string{"/extra1", "/extra2"},
			Plan:         &plan,
			PrintTimeout: &metav1.Duration{Duration: 30 * time.Second},
			Proxy:        "http://proxy:8080",
			FromWorktree: "/wt/abc",
			FromPatch:    &kubeopenv1alpha1.FromPatchSource{Text: "diff --git a/x b/x"},
			MaxRuntime:   &metav1.Duration{Duration: 45 * time.Minute},
			Jobset:       "js-1",
			Hindsight: &kubeopenv1alpha1.JobHindsight{
				Enabled: &hsEnabled,
				Bank:    "bank-1",
				Query:   "find context",
			},
		},
	}

	cmd := buildJobSubmitCommand(job, agentConfig{workspaceDir: "/workspace"}, "http://worker:4096", "my-proj")
	joined := strings.Join(cmd, " ")

	expectedFlags := []string{
		"--project my-proj",
		"--git-ref feature/x",
		"--model anthropic/claude-3-7",
		"--effort high",
		"--sandbox=true",
		"--add-dir /extra1",
		"--add-dir /extra2",
		"--plan=true",
		"--print-timeout 30s",
		"--proxy http://proxy:8080",
		"--from-worktree /wt/abc",
		"--from-patch-content diff --git a/x b/x",
		"--timeout 2700s",
		"--jobset-id js-1",
		"--hindsight=on",
		"--hindsight-bank bank-1",
		"--hindsight-query find context",
	}
	for _, f := range expectedFlags {
		if !strings.Contains(joined, f) {
			t.Errorf("expected command %q to contain %q", joined, f)
		}
	}
}

func TestForkOfEngineSessionCreatesNoJob(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeopenv1alpha1.AddToScheme(scheme)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/fork") {
			_, _ = w.Write([]byte(`{"run_id":"child-fork-12345"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	agent := &kubeopenv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Status:     kubeopenv1alpha1.AgentStatus{URL: srv.URL},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "kubeadp-default-test-agent", Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("token")},
	}
	job := &kubeopenv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "parent-job", Namespace: "default"},
		Spec: kubeopenv1alpha1.JobSpec{
			AgentRef: &kubeopenv1alpha1.AgentReference{Name: "test-agent"},
			ActionRequests: []kubeopenv1alpha1.JobActionRequest{
				{ID: "fork-1", Type: "fork"},
			},
		},
		Status: kubeopenv1alpha1.JobExecutionStatus{
			Phase: kubeopenv1alpha1.JobPhaseRunning,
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
	childList := &kubeopenv1alpha1.JobList{}
	if err := cl.List(context.Background(), childList); err != nil {
		t.Fatalf("List jobs failed: %v", err)
	}
	for _, j := range childList.Items {
		if j.Labels[kubeopenv1alpha1.LabelForkedFrom] != "" {
			t.Fatalf("a Job was created for a fork that is no worker job: %s", j.Name)
		}
	}
	if got := job.Status.Actions[len(job.Status.Actions)-1].Result; !strings.Contains(got, "child-fork-12345") || !strings.Contains(got, "no Job created") {
		t.Fatalf("fork result = %q", got)
	}
}

func TestActionErrorHasEmptyResult(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeopenv1alpha1.AddToScheme(scheme)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"code":"bad_request","message":"invalid file"}`))
	}))
	defer srv.Close()

	agent := &kubeopenv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "test-agent", Namespace: "default"},
		Status:     kubeopenv1alpha1.AgentStatus{URL: srv.URL},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "kubeadp-default-test-agent", Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("token")},
	}
	job := &kubeopenv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "err-job", Namespace: "default"},
		Spec: kubeopenv1alpha1.JobSpec{
			AgentRef: &kubeopenv1alpha1.AgentReference{Name: "test-agent"},
			ActionRequests: []kubeopenv1alpha1.JobActionRequest{
				{ID: "discard-1", Type: "discard", Files: []string{"bad"}},
			},
		},
		Status: kubeopenv1alpha1.JobExecutionStatus{
			Phase: kubeopenv1alpha1.JobPhaseRunning,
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
