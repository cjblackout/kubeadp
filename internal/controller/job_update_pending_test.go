// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"context"
	"testing"
	"time"

	apimeta "k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
) // seedUpdatePendingAgent marks the queue-test Agent as holding a pod-template
// update (UpdatePending True).
func seedUpdatePendingAgent(t *testing.T, r *JobReconciler) {
	t.Helper()
	ctx := context.Background()
	agent := &kubeadpv1alpha1.Agent{}
	agent.Namespace = "default"
	agent.Name = "cap-agent"
	if err := r.Get(ctx, types.NamespacedName{Name: agent.Name, Namespace: agent.Namespace}, agent); err != nil {
		t.Fatalf("get agent: %v", err)
	}
	apimeta.SetStatusCondition(&agent.Status.Conditions, metav1.Condition{
		Type:               AgentConditionUpdatePending,
		Status:             metav1.ConditionTrue,
		Reason:             "JobsRunning",
		Message:            "Holding pod-template update while 1 job(s) run (max wait 1h0m0s)",
		LastTransitionTime: metav1.NewTime(time.Now().Add(-time.Minute).Truncate(time.Second)),
	})
	if err := r.Status().Update(ctx, agent); err != nil {
		t.Fatalf("seed UpdatePending condition: %v", err)
	}
}

// TestInitializeJob_QueuesWhileAgentUpdatePending covers the new-jobs gate: a
// fresh Job stays queued with reason UpdatePending while the Agent holds a
// pod-template update, and never reaches the worker.
func TestInitializeJob_QueuesWhileAgentUpdatePending(t *testing.T) {
	ctx := context.Background()
	fw, r := newQueueTestReconciler(t)
	seedUpdatePendingAgent(t, r)

	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "sys-update-wait",
			Namespace: "default",
			Labels:    map[string]string{AgentLabelKey: "cap-agent"},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "cap-agent"},
		},
	}
	if err := r.Create(ctx, job); err != nil {
		t.Fatalf("create job: %v", err)
	}
	if err := r.Get(ctx, types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}

	if _, err := r.initializeJob(ctx, job); err != nil {
		t.Fatalf("initializeJob failed: %v", err)
	}

	if job.Status.Phase != kubeadpv1alpha1.JobPhaseQueued {
		t.Fatalf("expected phase Queued, got %s", job.Status.Phase)
	}
	c := apimeta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeQueued)
	if c == nil || c.Status != metav1.ConditionTrue {
		t.Fatalf("expected Queued condition True, got %+v", c)
	}
	if c.Reason != kubeadpv1alpha1.ReasonUpdatePending {
		t.Fatalf("expected reason UpdatePending, got %q", c.Reason)
	}
	if len(fw.Requests()) != 0 {
		t.Fatalf("job must not reach the worker while the update is pending")
	}
}

// TestHandleQueuedJob_WaitsWhileAgentUpdatePending covers the queue loop: a Job
// already queued before the update started keeps waiting with the refreshed
// reason and a stable lastTransitionTime.
func TestHandleQueuedJob_WaitsWhileAgentUpdatePending(t *testing.T) {
	ctx := context.Background()
	_, r := newQueueTestReconciler(t)
	seedUpdatePendingAgent(t, r)

	queuedAt := metav1.NewTime(metav1.Now().Add(-time.Minute).Truncate(time.Second))
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "sys-update-queued",
			Namespace: "default",
			Labels:    map[string]string{AgentLabelKey: "cap-agent"},
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef: &kubeadpv1alpha1.AgentReference{Name: "cap-agent"},
		},
		Status: kubeadpv1alpha1.JobExecutionStatus{
			Phase:    kubeadpv1alpha1.JobPhaseQueued,
			QueuedAt: &queuedAt,
		},
	}
	if err := r.Create(ctx, job); err != nil {
		t.Fatalf("create job: %v", err)
	}
	apimeta.SetStatusCondition(&job.Status.Conditions, metav1.Condition{
		Type:               kubeadpv1alpha1.ConditionTypeQueued,
		Status:             metav1.ConditionTrue,
		Reason:             kubeadpv1alpha1.ReasonAgentAtCapacity,
		Message:            "Agent \"cap-agent\" is at capacity",
		LastTransitionTime: queuedAt,
	})
	if err := r.Status().Update(ctx, job); err != nil {
		t.Fatalf("seed queued condition: %v", err)
	}
	if err := r.Get(ctx, types.NamespacedName{Name: job.Name, Namespace: job.Namespace}, job); err != nil {
		t.Fatalf("get job: %v", err)
	}

	res, err := r.handleQueuedJob(ctx, job)
	if err != nil {
		t.Fatalf("handleQueuedJob failed: %v", err)
	}
	if res.RequeueAfter == 0 {
		t.Fatalf("expected a requeue while the update is pending, got %+v", res)
	}
	c := apimeta.FindStatusCondition(job.Status.Conditions, kubeadpv1alpha1.ConditionTypeQueued)
	if c == nil || c.Status != metav1.ConditionTrue {
		t.Fatalf("expected Queued condition True, got %+v", c)
	}
	if c.Reason != kubeadpv1alpha1.ReasonUpdatePending {
		t.Fatalf("expected reason UpdatePending, got %q", c.Reason)
	}
	if !c.LastTransitionTime.Equal(&queuedAt) {
		t.Fatalf("lastTransitionTime must stay stable: got %v want %v", c.LastTransitionTime, queuedAt)
	}
}
