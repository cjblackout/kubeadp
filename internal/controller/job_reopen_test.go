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
