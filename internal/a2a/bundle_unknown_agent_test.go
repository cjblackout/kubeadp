// Copyright Contributors to the kubeadp project

package a2a

import (
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// jobOfDeletedAgent builds a Job whose AgentRef names an Agent that is not in
// the bundle input, in the given execution phase.
func jobOfDeletedAgent(ns, name string, phase kubeadpv1alpha1.JobPhase) kubeadpv1alpha1.Job {
	return kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: ns},
		Spec:       kubeadpv1alpha1.JobSpec{AgentRef: &kubeadpv1alpha1.AgentReference{Name: "gone"}},
		Status:     kubeadpv1alpha1.JobExecutionStatus{Phase: phase},
	}
}

// TestCompileBundle_FinishedJobOfDeletedAgentIsNotAProblem verifies a Job that
// already finished (Completed or Failed) is left out of the bundle without a
// problem when its Agent is gone: it is history, not a defect.
func TestCompileBundle_FinishedJobOfDeletedAgentIsNotAProblem(t *testing.T) {
	for _, phase := range []kubeadpv1alpha1.JobPhase{
		kubeadpv1alpha1.JobPhaseCompleted,
		kubeadpv1alpha1.JobPhaseFailed,
	} {
		job := jobOfDeletedAgent("ns", "done", phase)
		_, problems := CompileBundle(
			nil,
			nil,
			[]kubeadpv1alpha1.Job{job},
			nil,
			nil,
			BundleCompileOptions{IssuedAt: time.Unix(1_700_000_000, 0)},
		)
		if len(problems) != 0 {
			t.Fatalf("finished job (%s) of a deleted agent must be left out without a problem, got %v", phase, problems)
		}
	}
}

// TestCompileBundle_UndoneJobOfDeletedAgentIsAProblem verifies a Job that is
// not finished and whose Agent is gone is reported: it still names an Agent
// that does not exist.
func TestCompileBundle_UndoneJobOfDeletedAgentIsAProblem(t *testing.T) {
	for _, phase := range []kubeadpv1alpha1.JobPhase{
		kubeadpv1alpha1.JobPhasePending,
		kubeadpv1alpha1.JobPhaseQueued,
		kubeadpv1alpha1.JobPhaseRunning,
		"",
	} {
		job := jobOfDeletedAgent("ns", "live", phase)
		_, problems := CompileBundle(
			nil,
			nil,
			[]kubeadpv1alpha1.Job{job},
			nil,
			nil,
			BundleCompileOptions{IssuedAt: time.Unix(1_700_000_000, 0)},
		)
		if len(problems) != 1 || !strings.Contains(problems[0], `job ns/live references unknown agent "gone"`) {
			t.Fatalf("unfinished job (phase %q) of a deleted agent must be reported once, got %v", phase, problems)
		}
	}
}
