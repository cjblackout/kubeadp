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

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
)

type retryFixture struct {
	r      *JobReconciler
	job    *kubeopenv1alpha1.Job
	mu     sync.Mutex
	bodies []string
	fail   bool
}

func newRetryFixture(t *testing.T) *retryFixture {
	t.Helper()
	f := &retryFixture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		var body map[string]any
		_ = json.NewDecoder(req.Body).Decode(&body)
		b, _ := json.Marshal(body)
		f.bodies = append(f.bodies, req.URL.Path+" "+string(b))
		w.Header().Set("Content-Type", "application/json")
		if f.fail {
			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": "job finished successfully; a follow-up prompt is required"})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
	}))
	t.Cleanup(srv.Close)

	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeopenv1alpha1.AddToScheme(scheme)
	agent := &kubeopenv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
		Status:     kubeopenv1alpha1.AgentStatus{URL: srv.URL},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("a"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("tok")},
	}
	now := metav1.Now()
	f.job = &kubeopenv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
		Spec:       kubeopenv1alpha1.JobSpec{AgentRef: &kubeopenv1alpha1.AgentReference{Name: "a"}},
		Status: kubeopenv1alpha1.JobExecutionStatus{
			Phase:          kubeopenv1alpha1.JobPhaseCompleted,
			JobID:          "w-1",
			CompletionTime: &now,
			Conditions: []metav1.Condition{{
				Type: kubeopenv1alpha1.ConditionTypeSucceeded, Status: metav1.ConditionTrue, Reason: "Completed", LastTransitionTime: now,
			}},
			Worker: &kubeopenv1alpha1.WorkerJobStatus{
				Status: "done", Result: "old result", Cost: "0.5", FinishedAt: &now,
				Usage: &kubeopenv1alpha1.TokenUsage{Input: 1},
			},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret, f.job).WithStatusSubresource(f.job).Build()
	f.r = &JobReconciler{Client: cl, Scheme: scheme}
	return f
}

func (f *retryFixture) annotate(t *testing.T, kv map[string]string) {
	t.Helper()
	cur := &kubeopenv1alpha1.Job{}
	if err := f.r.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "j"}, cur); err != nil {
		t.Fatal(err)
	}
	if cur.Annotations == nil {
		cur.Annotations = map[string]string{}
	}
	for k, v := range kv {
		cur.Annotations[k] = v
	}
	if err := f.r.Update(context.Background(), cur); err != nil {
		t.Fatal(err)
	}
	f.job = cur
}

func (f *retryFixture) finish(t *testing.T) {
	t.Helper()
	cur := &kubeopenv1alpha1.Job{}
	if err := f.r.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "j"}, cur); err != nil {
		t.Fatal(err)
	}
	cur.Status.Phase = kubeopenv1alpha1.JobPhaseCompleted
	cur.Status.Worker.Status = "done"
	cur.Status.Worker.Result = "second result"
	if err := f.r.Status().Update(context.Background(), cur); err != nil {
		t.Fatal(err)
	}
	f.job = cur
}

func TestRetryAnnotation_ResetsOldRunAndIsOneShot(t *testing.T) {
	f := newRetryFixture(t)
	f.annotate(t, map[string]string{
		kubeopenv1alpha1.AnnotationRetryNonce:  "true",
		kubeopenv1alpha1.AnnotationRetryPrompt: "now add tests",
	})
	changed, err := f.r.reconcileJobActions(context.Background(), f.job)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if len(f.bodies) != 1 || !strings.Contains(f.bodies[0], "now add tests") {
		t.Fatalf("worker retry not sent with the prompt: %v", f.bodies)
	}
	w := f.job.Status.Worker
	if f.job.Status.Phase != kubeopenv1alpha1.JobPhaseRunning || f.job.Status.CompletionTime != nil {
		t.Errorf("phase %s completion %v", f.job.Status.Phase, f.job.Status.CompletionTime)
	}
	if w.Status != "running" || w.Result != "" || w.Cost != "" || w.Usage != nil || w.FinishedAt != nil || w.StartedAt == nil {
		t.Errorf("old run not cleared: %+v", w)
	}
	if meta.FindStatusCondition(f.job.Status.Conditions, kubeopenv1alpha1.ConditionTypeSucceeded) != nil {
		t.Errorf("old Succeeded condition kept")
	}
	if _, ok := f.job.Annotations[kubeopenv1alpha1.AnnotationRetryNonce]; ok {
		t.Errorf("retry annotation not consumed")
	}
	if _, ok := f.job.Annotations[kubeopenv1alpha1.AnnotationRetryPrompt]; ok {
		t.Errorf("retry-prompt annotation not consumed")
	}

	// Nothing pending now.
	if changed, _ := f.r.reconcileJobActions(context.Background(), f.job); changed || len(f.bodies) != 1 {
		t.Fatalf("second pass ran again: changed=%v calls=%d", changed, len(f.bodies))
	}

	// The same value again retries again (it used to be ignored as a duplicate).
	f.finish(t)
	f.annotate(t, map[string]string{kubeopenv1alpha1.AnnotationRetryNonce: "true"})
	if changed, err := f.r.reconcileJobActions(context.Background(), f.job); err != nil || !changed {
		t.Fatalf("second retry=true ignored: changed=%v err=%v", changed, err)
	}
	if len(f.bodies) != 2 {
		t.Fatalf("worker calls = %d, want 2", len(f.bodies))
	}
	ids := map[string]bool{}
	for _, a := range f.job.Status.Actions {
		ids[a.ID] = true
	}
	if len(ids) != 2 {
		t.Errorf("action ids not unique: %v", f.job.Status.Actions)
	}
}

func TestRetryAnnotation_PromptAloneIsFollowUp(t *testing.T) {
	f := newRetryFixture(t)
	f.annotate(t, map[string]string{kubeopenv1alpha1.AnnotationRetryPrompt: "also fix the docs"})
	if changed, err := f.r.reconcileJobActions(context.Background(), f.job); err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if len(f.bodies) != 1 || !strings.Contains(f.bodies[0], "/retry") || !strings.Contains(f.bodies[0], "also fix the docs") {
		t.Fatalf("follow-up not sent: %v", f.bodies)
	}
	if f.job.Status.Phase != kubeopenv1alpha1.JobPhaseRunning {
		t.Errorf("phase %s", f.job.Status.Phase)
	}
}

func TestRetryAnnotation_RefusedRetryKeepsOldRunAndIsRecorded(t *testing.T) {
	f := newRetryFixture(t)
	f.fail = true
	f.annotate(t, map[string]string{kubeopenv1alpha1.AnnotationRetryNonce: "true"})
	if changed, err := f.r.reconcileJobActions(context.Background(), f.job); err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if got := f.job.Status.Actions; len(got) != 1 || !strings.Contains(got[0].Error, "follow-up prompt") {
		t.Fatalf("refusal not recorded: %+v", got)
	}
	if f.job.Status.Phase != kubeopenv1alpha1.JobPhaseCompleted || f.job.Status.Worker.Result != "old result" {
		t.Errorf("a refused retry must not reset the finished run: %s %+v", f.job.Status.Phase, f.job.Status.Worker)
	}
	if _, ok := f.job.Annotations[kubeopenv1alpha1.AnnotationRetryNonce]; ok {
		t.Errorf("annotation not consumed after a refusal")
	}
}
