// Copyright Contributors to the kubeadp project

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

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

type retryFixture struct {
	r      *JobReconciler
	job    *kubeadpv1alpha1.Job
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
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
		Status:     kubeadpv1alpha1.AgentStatus{URL: srv.URL, Ready: true},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("a"), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("tok")},
	}
	now := metav1.Now()
	f.job = &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:          kubeadpv1alpha1.JobPhaseCompleted,
			JobID:          "w-1",
			CompletionTime: &now,
			Conditions: []metav1.Condition{{
				Type: kubeadpv1alpha1.ConditionTypeSucceeded, Status: metav1.ConditionTrue, Reason: "Completed", LastTransitionTime: now,
			}},
			Worker: &kubeadpv1alpha1.WorkerJobStatus{
				Status: "done", Result: "old result", Cost: "0.5", FinishedAt: &now,
				Usage: &kubeadpv1alpha1.TokenUsage{Input: 1},
			},
		},
	}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret, f.job).WithStatusSubresource(f.job).Build()
	f.r = &JobReconciler{Client: cl, Scheme: scheme}
	return f
}

func (f *retryFixture) annotate(t *testing.T, kv map[string]string) {
	t.Helper()
	cur := &kubeadpv1alpha1.Job{}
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
	cur := &kubeadpv1alpha1.Job{}
	if err := f.r.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "j"}, cur); err != nil {
		t.Fatal(err)
	}
	cur.Status.Phase = kubeadpv1alpha1.JobPhaseCompleted
	cur.Status.Worker.Status = "done"
	cur.Status.Worker.Result = "second result"
	if err := f.r.Status().Update(context.Background(), cur); err != nil {
		t.Fatal(err)
	}
	f.job = cur
}

func TestRetryAnnotation_ResetsOldRunAndRunsOncePerNonce(t *testing.T) {
	f := newRetryFixture(t)
	f.annotate(t, map[string]string{
		kubeadpv1alpha1.AnnotationRetryNonce:  "n1",
		kubeadpv1alpha1.AnnotationRetryPrompt: "now add tests",
	})
	changed, err := f.r.reconcileJobActions(context.Background(), f.job)
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if len(f.bodies) != 1 || !strings.Contains(f.bodies[0], "now add tests") {
		t.Fatalf("worker retry not sent with the prompt: %v", f.bodies)
	}
	w := f.job.Status.Worker
	if f.job.Status.Phase != kubeadpv1alpha1.JobPhaseRunning || f.job.Status.CompletionTime != nil {
		t.Errorf("phase %s completion %v", f.job.Status.Phase, f.job.Status.CompletionTime)
	}
	if w.Status != "running" || w.Result != "" || w.Cost != "" || w.Usage != nil || w.FinishedAt != nil || w.StartedAt == nil {
		t.Errorf("old run not cleared: %+v", w)
	}
	if meta.FindStatusCondition(f.job.Status.Conditions, kubeadpv1alpha1.ConditionTypeSucceeded) != nil {
		t.Errorf("old Succeeded condition kept")
	}

	// The same nonce is not executed again (idempotent); a new nonce is.
	f.finish(t)
	if changed, _ := f.r.reconcileJobActions(context.Background(), f.job); changed || len(f.bodies) != 1 {
		t.Fatalf("same nonce ran again: changed=%v calls=%d", changed, len(f.bodies))
	}
	f.annotate(t, map[string]string{kubeadpv1alpha1.AnnotationRetryNonce: "n2"})
	if changed, err := f.r.reconcileJobActions(context.Background(), f.job); err != nil || !changed || len(f.bodies) != 2 {
		t.Fatalf("new nonce not executed: changed=%v err=%v calls=%d", changed, err, len(f.bodies))
	}
}

func TestRetryAnnotation_RefusedRetryKeepsOldRunAndIsRecorded(t *testing.T) {
	f := newRetryFixture(t)
	f.fail = true
	f.annotate(t, map[string]string{kubeadpv1alpha1.AnnotationRetryNonce: "true"})
	if changed, err := f.r.reconcileJobActions(context.Background(), f.job); err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	if got := f.job.Status.Actions; len(got) != 1 || !strings.Contains(got[0].Error, "follow-up prompt") {
		t.Fatalf("refusal not recorded: %+v", got)
	}
	if f.job.Status.Phase != kubeadpv1alpha1.JobPhaseCompleted || f.job.Status.Worker.Result != "old result" {
		t.Errorf("a refused retry must not reset the finished run: %s %+v", f.job.Status.Phase, f.job.Status.Worker)
	}
}

func TestRetryAnnotation_CompactTrueAndFalseFlowToWorker(t *testing.T) {
	for _, tc := range []struct {
		name  string
		val   string
		want  any // *bool value as any: true, false, or nil
		hasIt bool
		sent  bool // a worker retry request is expected at all
	}{
		{name: "true", val: "true", want: true, hasIt: true, sent: true},
		{name: "false", val: "false", want: false, hasIt: true, sent: true},
		// No annotation -> no compact key in the retry body.
		{name: "unset", val: "", want: nil, hasIt: false, sent: true},
		// An invalid value starts nothing: no worker request, nothing recorded.
		{name: "invalid", val: "banana", sent: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRetryFixture(t)
			annotations := map[string]string{kubeadpv1alpha1.AnnotationRetryNonce: "n1"}
			if tc.val != "" {
				annotations[kubeadpv1alpha1.AnnotationRetryCompact] = tc.val
			}
			f.annotate(t, annotations)
			changed, err := f.r.reconcileJobActions(context.Background(), f.job)
			if err != nil {
				t.Fatalf("err=%v", err)
			}
			if !tc.sent {
				if changed {
					t.Fatalf("an invalid %s must not change the job: changed=%v", kubeadpv1alpha1.AnnotationRetryCompact, changed)
				}
				if len(f.bodies) != 0 {
					t.Fatalf("a worker request was sent although the annotation is invalid: %v", f.bodies)
				}
				if len(f.job.Status.Actions) != 0 {
					t.Fatalf("no action may be recorded for an invalid annotation: %+v", f.job.Status.Actions)
				}
				return
			}
			if !changed {
				t.Fatalf("changed=%v", changed)
			}
			if len(f.bodies) == 0 {
				t.Fatal("no worker request recorded")
			}
			last := f.bodies[len(f.bodies)-1]
			bodyJSON := last[strings.Index(last, " ")+1:]
			var body map[string]any
			if err := json.Unmarshal([]byte(bodyJSON), &body); err != nil {
				t.Fatalf("bad body %q: %v", bodyJSON, err)
			}
			v, ok := body["compact"]
			if ok != tc.hasIt {
				t.Fatalf("compact present=%v want %v; body=%s", ok, tc.hasIt, bodyJSON)
			}
			if tc.hasIt && v != tc.want {
				t.Errorf("compact=%v want %v; body=%s", v, tc.want, bodyJSON)
			}
		})
	}
}
