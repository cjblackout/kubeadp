// Copyright Contributors to the kubeadp project

package controller

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/event"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestPeriodicReenqueuer_ReenqueueAllNonTerminal(t *testing.T) {
	scheme := runtime.NewScheme()
	_ = corev1.AddToScheme(scheme)
	_ = kubeadpv1alpha1.AddToScheme(scheme)

	j1 := &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "j1", Namespace: "default"}, Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseRunning}}
	j2 := &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "j2", Namespace: "default"}, Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseQueued}}
	j3 := &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: "j3", Namespace: "default"}, Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseCompleted}}
	s1 := &kubeadpv1alpha1.AgentSession{ObjectMeta: metav1.ObjectMeta{Name: "s1", Namespace: "default"}}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(j1, j2, j3, s1).Build()
	jobCh := make(chan event.GenericEvent, 10)
	sessCh := make(chan event.GenericEvent, 10)

	r := &PeriodicReenqueuer{
		Client:        c,
		JobEvents:     jobCh,
		SessionEvents: sessCh,
	}

	got := r.ReenqueueAllNonTerminal(context.Background())
	if got != 3 {
		t.Fatalf("ReenqueueAllNonTerminal = %d, want 3 (2 non-terminal jobs + 1 session)", got)
	}
	if len(jobCh) != 2 {
		t.Fatalf("len(jobCh) = %d, want 2", len(jobCh))
	}
	if len(sessCh) != 1 {
		t.Fatalf("len(sessCh) = %d, want 1", len(sessCh))
	}
}
