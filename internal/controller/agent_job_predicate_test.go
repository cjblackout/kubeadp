// Copyright Contributors to the kubeadp project

package controller

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/event"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestAgentJobChangedPredicate(t *testing.T) {
	newJob := func(agent string, phase kubeadpv1alpha1.JobPhase, actionQueued bool) *kubeadpv1alpha1.Job {
		j := &kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: "ns",
				Name:      "job",
				Labels:    map[string]string{AgentLabelKey: agent},
			},
			Status: kubeadpv1alpha1.JobExecutionStatus{Phase: phase},
		}
		if actionQueued {
			j.Status.Conditions = []metav1.Condition{{Type: kubeadpv1alpha1.ConditionTypeActionQueued, Status: metav1.ConditionTrue}}
		}
		return j
	}

	update := func(old, new *kubeadpv1alpha1.Job) bool {
		return agentJobChangedPredicate().Update(event.UpdateEvent{ObjectOld: old, ObjectNew: new})
	}

	cases := []struct {
		name string
		old  *kubeadpv1alpha1.Job
		new  *kubeadpv1alpha1.Job
		want bool
	}{
		{
			name: "unchanged does not reconcile",
			old:  newJob("agent", kubeadpv1alpha1.JobPhaseQueued, false),
			new:  newJob("agent", kubeadpv1alpha1.JobPhaseQueued, false),
			want: false,
		},
		{
			name: "worker mirror write does not reconcile",
			old:  &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "job", Labels: map[string]string{AgentLabelKey: "agent"}}, Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseQueued, Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "live"}}},
			new:  &kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Namespace: "ns", Name: "job", Labels: map[string]string{AgentLabelKey: "agent"}}, Status: kubeadpv1alpha1.JobExecutionStatus{Phase: kubeadpv1alpha1.JobPhaseQueued, Worker: &kubeadpv1alpha1.WorkerJobStatus{Status: "live"}}},
			want: false,
		},
		{
			name: "phase change reconciles",
			old:  newJob("agent", kubeadpv1alpha1.JobPhaseQueued, false),
			new:  newJob("agent", kubeadpv1alpha1.JobPhaseRunning, false),
			want: true,
		},
		{
			name: "agent reference change reconciles",
			old:  newJob("agent-a", kubeadpv1alpha1.JobPhaseQueued, false),
			new:  newJob("agent-b", kubeadpv1alpha1.JobPhaseQueued, false),
			want: true,
		},
		{
			name: "action-queued condition appearing reconciles",
			old:  newJob("agent", kubeadpv1alpha1.JobPhaseCompleted, false),
			new:  newJob("agent", kubeadpv1alpha1.JobPhaseCompleted, true),
			want: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := update(tc.old, tc.new); got != tc.want {
				t.Errorf("agentJobChangedPredicate().Update = %v, want %v", got, tc.want)
			}
		})
	}

	// Create and delete always reconcile: adding or removing a Job changes
	// every count the Agent reads.
	if !agentJobChangedPredicate().Create(event.CreateEvent{Object: newJob("agent", kubeadpv1alpha1.JobPhasePending, false)}) {
		t.Error("create should reconcile the Agent")
	}
	if !agentJobChangedPredicate().Delete(event.DeleteEvent{Object: newJob("agent", kubeadpv1alpha1.JobPhaseRunning, false)}) {
		t.Error("delete should reconcile the Agent")
	}
}
