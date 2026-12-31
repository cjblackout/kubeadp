// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"github.com/cjblackout/kubeadp/internal/kubeadp"
	fakeWorker "github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

func TestReopenFinishedJob(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	fw := fakeWorker.New("token")
	defer fw.Close()
	fw.AddJob(&kubeadp.Job{JobID: "runs", Status: "running", Live: &kubeadp.JobLiveness{PIDAlive: toBoolPtr(true)}})
	fw.AddJob(&kubeadp.Job{JobID: "dead", Status: "running", Live: &kubeadp.JobLiveness{PIDAlive: toBoolPtr(false)}})
	fw.AddJob(&kubeadp.Job{JobID: "done", Status: "done"})

	now := metav1.Now()
	old := metav1.NewTime(now.Add(-2 * reopenWindow))
	failedRetry := &kubeadpv1alpha1.JobAction{ID: "1", Type: "retry", Time: now, Error: "context deadline exceeded"}

	for _, tc := range []struct {
		name      string
		jobID     string
		worker    kubeadpv1alpha1.WorkerJobStatus
		completed metav1.Time
		want      bool
	}{
		{"lost, but it runs", "runs", kubeadpv1alpha1.WorkerJobStatus{Status: "lost"}, now, true},
		{"lost, but it finished", "done", kubeadpv1alpha1.WorkerJobStatus{Status: "lost"}, now, true},
		{"lost, and its process is dead", "dead", kubeadpv1alpha1.WorkerJobStatus{Status: "lost"}, now, false},
		{"lost, and unknown to the worker", "gone", kubeadpv1alpha1.WorkerJobStatus{Status: "lost"}, now, false},
		{"lost long ago", "runs", kubeadpv1alpha1.WorkerJobStatus{Status: "lost"}, old, false},
		{"failed retry, but it runs", "runs", kubeadpv1alpha1.WorkerJobStatus{Status: "failed", LastAction: failedRetry}, now, true},
		{"failed retry, and it does not run", "done", kubeadpv1alpha1.WorkerJobStatus{Status: "done", LastAction: failedRetry}, now, false},
		{"self-terminated after a restart, and the worker runs it again", "runs", kubeadpv1alpha1.WorkerJobStatus{Status: "self-terminated"}, now, true},
		{"self-terminated, and the worker does not run it", "done", kubeadpv1alpha1.WorkerJobStatus{Status: "self-terminated"}, now, false},
		{"self-terminated long ago", "runs", kubeadpv1alpha1.WorkerJobStatus{Status: "self-terminated"}, old, false},
		{"killed is never reopened", "runs", kubeadpv1alpha1.WorkerJobStatus{Status: "killed"}, now, false},
		{"finished", "runs", kubeadpv1alpha1.WorkerJobStatus{Status: "done"}, now, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
				Status: kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true}}
			secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("a"), Namespace: "default"},
				Data: map[string][]byte{KubeadpAPITokenKey: []byte("token")}}
			job := &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
				Spec: kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
				Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseFailed, JobID: tc.jobID,
					Worker: &tc.worker, CompletionTime: &tc.completed}}
			cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret, job).
				WithStatusSubresource(&kubeadpv1alpha1.Job{}).Build()
			r := &JobReconciler{Client: cl, Scheme: scheme}

			got, err := r.reopenFinishedJob(context.Background(), getTestJob(t, cl, "j"))
			if err != nil || got != tc.want {
				t.Fatalf("reopenFinishedJob = %v, %v; want %v", got, err, tc.want)
			}
			wantPhase := kubeadpv1alpha1.JobPhaseFailed
			if tc.want {
				wantPhase = kubeadpv1alpha1.JobPhaseRunning
			}
			if phase := getTestJob(t, cl, "j").Status.Phase; phase != wantPhase {
				t.Errorf("phase = %s, want %s", phase, wantPhase)
			}
			if mayRunAgain(job, now.Add(reopenWindow+time.Hour)) {
				t.Error("a Job is not checked for ever")
			}
		})
	}
}

// A Job the user stopped is never reopened, no matter what the worker reports.
func TestReopenFinishedJobStoppedByUserIsNeverReopened(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	fw := fakeWorker.New("token")
	defer fw.Close()
	fw.AddJob(&kubeadp.Job{JobID: "runs", Status: "running", Live: &kubeadp.JobLiveness{PIDAlive: toBoolPtr(true)}})

	now := metav1.Now()
	job := &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{
		Name: "j", Namespace: "default",
		Annotations: map[string]string{AnnotationStop: "true"},
	},
		Spec: kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseCompleted, JobID: "runs",
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "self-terminated"}, CompletionTime: &now}}
	agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
		Status: kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true}}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("a"), Namespace: "default"},
		Data: map[string][]byte{KubeadpAPITokenKey: []byte("token")}}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret, job).
		WithStatusSubresource(&kubeadpv1alpha1.Job{}).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}

	got, err := r.reopenFinishedJob(context.Background(), getTestJob(t, cl, "j"))
	if err != nil || got {
		t.Fatalf("a stopped Job must never be reopened: got %v, %v", got, err)
	}
}

// Resuming a self-terminated Job keeps the first startTime (timeout and stall
// clocks go on from where they were), removes completion, and names the reason.
func TestReopenFinishedJobResumeKeepsFirstStart(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)
	fw := fakeWorker.New("token")
	defer fw.Close()
	fw.AddJob(&kubeadp.Job{JobID: "runs", Status: "running", Live: &kubeadp.JobLiveness{PIDAlive: toBoolPtr(true)}})

	now := metav1.Now()
	// Second precision: the client round-trips times at second granularity,
	// and the first start must survive the reopen exactly.
	started := metav1.NewTime(now.Add(-2 * time.Hour).Truncate(time.Second))
	completed := metav1.NewTime(now.Add(-time.Hour))
	job := &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "j", Namespace: "default"},
		Spec: kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "a"}},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase: kubeadpv1alpha1.JobPhaseCompleted, JobID: "runs",
			StartTime: &started, CompletionTime: &completed,
			Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "self-terminated", Reason: "self-terminated"},
			Stall:  &kubeadpv1alpha1.JobStallStatus{Phase: "Waiting", Attempt: 1},
		},
	}
	agent := &kubeadpv1alpha1.Agent{ObjectMeta: metav1.ObjectMeta{Name: "a", Namespace: "default"},
		Status: kubeadpv1alpha1.AgentStatus{URL: fw.URL(), Ready: true}}
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: KubeadpSecretName("a"), Namespace: "default"},
		Data: map[string][]byte{KubeadpAPITokenKey: []byte("token")}}
	cl := fake.NewClientBuilder().WithScheme(scheme).WithObjects(agent, secret, job).
		WithStatusSubresource(&kubeadpv1alpha1.Job{}).Build()
	r := &JobReconciler{Client: cl, Scheme: scheme}

	got, err := r.reopenFinishedJob(context.Background(), getTestJob(t, cl, "j"))
	if err != nil || !got {
		t.Fatalf("reopenFinishedJob = %v, %v; want true", got, err)
	}
	g := getTestJob(t, cl, "j")
	if g.Status.Phase != kubeadpv1alpha1.JobPhaseRunning {
		t.Errorf("phase = %s, want Running", g.Status.Phase)
	}
	if g.Status.CompletionTime != nil {
		t.Error("completionTime must be removed on resume")
	}
	if g.Status.StartTime == nil || !g.Status.StartTime.Time.Equal(started.Time) {
		t.Errorf("startTime = %v, want the first start %v", g.Status.StartTime, started)
	}
	if g.Status.Stall == nil || g.Status.Stall.Attempt != 1 {
		t.Errorf("stall state must survive the resume: %+v", g.Status.Stall)
	}
	if w := g.Status.Worker; w == nil || w.Status != "running" || w.StartedAt == nil {
		t.Errorf("worker status not resumed: %+v", w)
	}
	ready := findCondition(g.Status.Conditions, kubeadpv1alpha1.ConditionTypeReady)
	if ready == nil || ready.Reason != kubeadpv1alpha1.ReasonJobResumed {
		t.Errorf("Ready condition = %+v, want reason %q", ready, kubeadpv1alpha1.ReasonJobResumed)
	}
	if findCondition(g.Status.Conditions, kubeadpv1alpha1.ConditionTypeStopped) != nil {
		t.Error("the Stopped condition must be removed on resume")
	}
}
