// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func newFinishedMemoryTestFixture(t *testing.T, handler http.HandlerFunc, job *kubeadpv1alpha1.Job) (*JobReconciler, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("add corev1 scheme: %v", err)
	}
	if err := kubeadpv1alpha1.AddToScheme(scheme); err != nil {
		t.Fatalf("add kubeadp scheme: %v", err)
	}

	agent := &kubeadpv1alpha1.Agent{
		ObjectMeta: metav1.ObjectMeta{Name: "agent-a", Namespace: "default"},
		Status: kubeadpv1alpha1.AgentStatus{
			URL: srv.URL,
			Conditions: []metav1.Condition{
				{
					Type:   kubeadpv1alpha1.ConditionTypeWorkerReachable,
					Status: metav1.ConditionTrue,
					Reason: "WorkerReachable",
				},
			},
		},
	}
	secret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretNameFor(agent), Namespace: "default"},
		Data:       map[string][]byte{KubeadpAPITokenKey: []byte("tok")},
	}

	cl := fake.NewClientBuilder().
		WithScheme(scheme).
		WithObjects(agent, secret, job).
		WithStatusSubresource(job, agent).
		Build()

	return &JobReconciler{
		Client: cl,
		Scheme: scheme,
	}, srv
}

func TestSyncFinishedJobMemory_SavedAfterEnd(t *testing.T) {
	var calls atomic.Int32
	now := time.Now().UTC()
	completion := metav1.NewTime(now.Add(-10 * time.Second))
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-1", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "agent-a"},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:          kubeadpv1alpha1.JobPhaseCompleted,
			JobID:          "abcd1234",
			CompletionTime: &completion,
			HindsightMemory: &kubeadpv1alpha1.HindsightMemoryStatus{
				Bank:         "proj-a",
				WaitingItems: 0,
			},
		},
	}

	savedAt := now.Format(time.RFC3339)
	r, _ := newFinishedMemoryTestFixture(t, func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"job_id": "abcd1234",
			"status": "done",
			"hindsight_memory": map[string]any{
				"bank":            "proj-a",
				"waiting":         0,
				"last_success_at": savedAt,
				"state":           "saved",
			},
		})
	}, job)

	res := r.syncFinishedJobMemory(context.Background(), job)
	if calls.Load() != 1 {
		t.Fatalf("expected 1 worker call, got %d", calls.Load())
	}
	if res.RequeueAfter != 0 {
		t.Fatalf("expected polling to stop once saved, got RequeueAfter=%v", res.RequeueAfter)
	}

	var got kubeadpv1alpha1.Job
	if err := r.Get(context.Background(), types.NamespacedName{Name: "job-1", Namespace: "default"}, &got); err != nil {
		t.Fatalf("get job: %v", err)
	}
	if got.Status.HindsightMemory == nil || got.Status.HindsightMemory.LastSuccessfulSave != savedAt {
		t.Fatalf("expected LastSuccessfulSave=%q, got %+v", savedAt, got.Status.HindsightMemory)
	}
	if got.Status.Phase != kubeadpv1alpha1.JobPhaseCompleted {
		t.Fatalf("expected phase unchanged, got %s", got.Status.Phase)
	}
}

func TestSyncFinishedJobMemory_WaitingThenDelivered(t *testing.T) {
	var calls atomic.Int32
	now := time.Now().UTC()
	completion := metav1.NewTime(now.Add(-15 * time.Second))
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-2", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "agent-a"},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:          kubeadpv1alpha1.JobPhaseCompleted,
			JobID:          "deadbeef",
			CompletionTime: &completion,
			HindsightMemory: &kubeadpv1alpha1.HindsightMemoryStatus{
				Bank:         "proj-a",
				WaitingItems: 1,
				LastError:    "HTTP 503",
			},
		},
	}

	savedAt := now.Format(time.RFC3339)
	r, _ := newFinishedMemoryTestFixture(t, func(w http.ResponseWriter, req *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"job_id": "deadbeef",
				"status": "done",
				"hindsight_memory": map[string]any{
					"bank":       "proj-a",
					"waiting":    1,
					"last_error": "HTTP 503",
					"state":      "waiting",
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"job_id": "deadbeef",
			"status": "done",
			"hindsight_memory": map[string]any{
				"bank":            "proj-a",
				"waiting":         0,
				"last_success_at": savedAt,
				"state":           "saved",
			},
		})
	}, job)

	// First sync: still waiting, keeps polling.
	res1 := r.syncFinishedJobMemory(context.Background(), job)
	if res1.RequeueAfter != 5*time.Second {
		t.Fatalf("expected 5s requeue while waiting, got %v", res1.RequeueAfter)
	}

	// Second sync: delivered, clears error & waiting, stops polling.
	res2 := r.syncFinishedJobMemory(context.Background(), job)
	if res2.RequeueAfter != 0 {
		t.Fatalf("expected no requeue once delivered, got %v", res2.RequeueAfter)
	}
	if job.Status.HindsightMemory == nil || job.Status.HindsightMemory.WaitingItems != 0 || job.Status.HindsightMemory.LastSuccessfulSave != savedAt || job.Status.HindsightMemory.LastError != "" {
		t.Fatalf("unexpected delivered status: %+v", job.Status.HindsightMemory)
	}
}

func TestSyncFinishedJobMemory_MemoryOffNoWorkerCall(t *testing.T) {
	var calls atomic.Int32
	disabled := false
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-off", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef:  &kubeadpv1alpha1.AgentReference{Name: "agent-a"},
			Hindsight: &kubeadpv1alpha1.JobHindsight{Enabled: &disabled},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseCompleted,
			JobID: "11112222",
			HindsightMemory: &kubeadpv1alpha1.HindsightMemoryStatus{
				Bank: "proj-a",
			},
		},
	}

	r, _ := newFinishedMemoryTestFixture(t, func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}, job)

	if res := r.syncFinishedJobMemory(context.Background(), job); res.RequeueAfter != 0 {
		t.Fatalf("expected no requeue for memory-off job, got %v", res.RequeueAfter)
	}
	if calls.Load() != 0 {
		t.Fatalf("expected 0 worker calls when memory is off, got %d", calls.Load())
	}

	// Nil hindsightMemory (never reported / skipped) also causes no worker call.
	jobNil := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-nil", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "agent-a"},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseCompleted,
			JobID: "33334444",
		},
	}
	if res := r.syncFinishedJobMemory(context.Background(), jobNil); res.RequeueAfter != 0 {
		t.Fatalf("expected no requeue for nil hindsightMemory, got %v", res.RequeueAfter)
	}
	if calls.Load() != 0 {
		t.Fatalf("expected 0 worker calls when hindsightMemory is nil, got %d", calls.Load())
	}

	// Killed job also causes no worker call.
	jobKilled := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-killed", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "agent-a"},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:  kubeadpv1alpha1.JobPhaseFailed,
			JobID:  "55556666",
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "killed"},
			HindsightMemory: &kubeadpv1alpha1.HindsightMemoryStatus{
				Bank: "proj-a",
			},
		},
	}
	if res := r.syncFinishedJobMemory(context.Background(), jobKilled); res.RequeueAfter != 0 {
		t.Fatalf("expected no requeue for killed job, got %v", res.RequeueAfter)
	}
	if calls.Load() != 0 {
		t.Fatalf("expected 0 worker calls for killed job, got %d", calls.Load())
	}
}

func TestSyncFinishedJobMemory_TimeLimitStopsPolling(t *testing.T) {
	var calls atomic.Int32
	old := metav1.NewTime(time.Now().UTC().Add(-(finishedJobMemoryPollMaxAge + time.Minute)))
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: "job-old", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "agent-a"},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:          kubeadpv1alpha1.JobPhaseCompleted,
			JobID:          "99990000",
			CompletionTime: &old,
			HindsightMemory: &kubeadpv1alpha1.HindsightMemoryStatus{
				Bank:         "proj-a",
				WaitingItems: 1,
			},
		},
	}

	r, _ := newFinishedMemoryTestFixture(t, func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}, job)

	if res := r.syncFinishedJobMemory(context.Background(), job); res.RequeueAfter != 0 {
		t.Fatalf("expected polling to stop after time limit, got %v", res.RequeueAfter)
	}
	if calls.Load() != 0 {
		t.Fatalf("expected 0 worker calls after time limit, got %d", calls.Load())
	}
}

func TestEarlierRequeueKeepsTTLCleanup(t *testing.T) {
	ttl := ctrl.Result{RequeueAfter: 3 * time.Second}
	mem := ctrl.Result{RequeueAfter: 30 * time.Second}
	if got := earlierRequeue(ttl, mem); got.RequeueAfter != 3*time.Second {
		t.Fatalf("expected TTL 3s to win over memory 30s, got %v", got.RequeueAfter)
	}
	if got := earlierRequeue(ctrl.Result{RequeueAfter: 5 * time.Minute}, ctrl.Result{RequeueAfter: 5 * time.Second}); got.RequeueAfter != 5*time.Second {
		t.Fatalf("expected memory 5s to win over TTL 5m, got %v", got.RequeueAfter)
	}
	if got := earlierRequeue(ctrl.Result{}, mem); got.RequeueAfter != 30*time.Second {
		t.Fatalf("expected memory 30s when TTL is zero, got %v", got.RequeueAfter)
	}
	if got := earlierRequeue(ttl, ctrl.Result{}); got.RequeueAfter != 3*time.Second {
		t.Fatalf("expected TTL 3s when memory is zero, got %v", got.RequeueAfter)
	}
}
