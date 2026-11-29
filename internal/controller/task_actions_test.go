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

func TestReconcileTaskActions_AllTypesAndIdempotence(t *testing.T) {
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
	var reqs []kubeopenv1alpha1.TaskActionRequest
	for i, typ := range actionTypes {
		reqs = append(reqs, kubeopenv1alpha1.TaskActionRequest{
			ID:     "act-" + typ,
			Type:   typ,
			Prompt: "prompt-" + typ,
			By:     "alice",
		})
		_ = i
	}

	task := &kubeopenv1alpha1.Task{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-task",
			Namespace: "default",
			Annotations: map[string]string{
				kubeopenv1alpha1.AnnotationRetryNonce:  "nonce-1",
				kubeopenv1alpha1.AnnotationRetryPrompt: "try again",
			},
		},
		Spec: kubeopenv1alpha1.TaskSpec{
			AgentRef:       &kubeopenv1alpha1.AgentReference{Name: "test-agent"},
			ActionRequests: reqs,
		},
		Status: kubeopenv1alpha1.TaskExecutionStatus{
			Phase: kubeopenv1alpha1.TaskPhaseCompleted,
			Job: &kubeopenv1alpha1.JobStatus{
				ID:     "job-123",
				Status: "done",
			},
		},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, secret, task).
		WithStatusSubresource(task).
		Build()

	reconciler := &TaskReconciler{Client: cl, Scheme: scheme}

	// First pass: executes annotation retry + all 14 actionRequests
	changed, err := reconciler.reconcileTaskActions(context.Background(), task)
	if err != nil {
		t.Fatalf("reconcileTaskActions failed: %v", err)
	}
	if !changed {
		t.Fatalf("expected changed=true on first pass")
	}
	if len(task.Status.Actions) != len(actionTypes)+1 {
		t.Fatalf("expected %d recorded actions, got %d", len(actionTypes)+1, len(task.Status.Actions))
	}
	for _, a := range task.Status.Actions {
		if a.Error != "" {
			t.Errorf("action %s (%s) had unexpected error: %s", a.ID, a.Type, a.Error)
		}
	}
	if task.Status.Phase != kubeopenv1alpha1.TaskPhaseRunning {
		t.Errorf("expected retry on Completed task to move Phase to Running, got %s", task.Status.Phase)
	}

	// Second pass (simulating controller restart): must be idempotent, 0 new worker calls
	mu.Lock()
	beforeCount := len(called)
	mu.Unlock()

	changed2, err := reconciler.reconcileTaskActions(context.Background(), task)
	if err != nil {
		t.Fatalf("second reconcileTaskActions failed: %v", err)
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

func TestBuildTaskSubmitCommand_AllFieldsPassed(t *testing.T) {
	sandbox := true
	plan := true
	hsEnabled := true
	task := &kubeopenv1alpha1.Task{
		ObjectMeta: metav1.ObjectMeta{Name: "t1", Namespace: "default"},
		Spec: kubeopenv1alpha1.TaskSpec{
			Project:      "my-proj",
			GitRef:       "feature/x",
			Model:        "anthropic/claude-3-7",
			Effort:       "high",
			Sandbox:      &sandbox,
			AddDirs:      []string{"/extra1", "/extra2"},
			Plan:         &plan,
			PrintTimeout: &metav1.Duration{Duration: 30 * time.Second},
			Mode:         "auto",
			Proxy:        "http://proxy:8080",
			FromWorktree: "/wt/abc",
			FromPatch:    &kubeopenv1alpha1.FromPatchSource{Text: "diff --git a/x b/x"},
			MaxRuntime:   &metav1.Duration{Duration: 45 * time.Minute},
			Jobset:       "js-1",
			Hindsight: &kubeopenv1alpha1.TaskHindsight{
				Enabled: &hsEnabled,
				Bank:    "bank-1",
				Query:   "find context",
			},
		},
	}

	cmd := buildTaskSubmitCommand(task, agentConfig{workspaceDir: "/workspace"}, "http://worker:4096", "my-proj")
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
		"--mode auto",
		"--proxy http://proxy:8080",
		"--from-worktree /wt/abc",
		"--from-patch-content diff --git a/x b/x",
		"--timeout 2700s",
		"--jobset-id js-1",
		"--hindsight=true",
		"--hindsight-bank bank-1",
		"--hindsight-query find context",
	}
	for _, f := range expectedFlags {
		if !strings.Contains(joined, f) {
			t.Errorf("expected command %q to contain %q", joined, f)
		}
	}
}
