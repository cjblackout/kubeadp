// Copyright Contributors to the KubeOpenCode project

//go:build !integration

package controller

import (
	"regexp"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
)

func TestIsJobFinished(t *testing.T) {
	tests := []struct {
		name     string
		phase    kubeopenv1alpha1.JobPhase
		expected bool
	}{
		{"empty phase", "", false},
		{"pending", kubeopenv1alpha1.JobPhasePending, false},
		{"running", kubeopenv1alpha1.JobPhaseRunning, false},
		{"queued", kubeopenv1alpha1.JobPhaseQueued, false},
		{"completed", kubeopenv1alpha1.JobPhaseCompleted, true},
		{"failed", kubeopenv1alpha1.JobPhaseFailed, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isJobFinished(tt.phase); got != tt.expected {
				t.Errorf("isJobFinished(%q) = %v, want %v", tt.phase, got, tt.expected)
			}
		})
	}
}

func TestIsJobStoppedByUser(t *testing.T) {
	t.Run("nil annotations", func(t *testing.T) {
		job := &kubeopenv1alpha1.Job{}
		if isJobStoppedByUser(job) {
			t.Error("expected false when annotations are nil")
		}
	})

	t.Run("no stop annotation", func(t *testing.T) {
		job := &kubeopenv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{"other": "value"},
			},
		}
		if isJobStoppedByUser(job) {
			t.Error("expected false when stop annotation is missing")
		}
	})

	t.Run("stop annotation set to true", func(t *testing.T) {
		job := &kubeopenv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{AnnotationStop: "true"},
			},
		}
		if !isJobStoppedByUser(job) {
			t.Error("expected true when stop annotation is 'true'")
		}
	})

	t.Run("stop annotation set to false", func(t *testing.T) {
		job := &kubeopenv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{AnnotationStop: "false"},
			},
		}
		if isJobStoppedByUser(job) {
			t.Error("expected false when stop annotation is 'false'")
		}
	})

	t.Run("stop annotation empty", func(t *testing.T) {
		job := &kubeopenv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{AnnotationStop: ""},
			},
		}
		if isJobStoppedByUser(job) {
			t.Error("expected false when stop annotation is empty")
		}
	})
}

func TestIsJobTimedOut(t *testing.T) {
	t.Run("no timeout configured", func(t *testing.T) {
		job := &kubeopenv1alpha1.Job{
			Status: kubeopenv1alpha1.JobExecutionStatus{
				StartTime: &metav1.Time{Time: time.Now().Add(-1 * time.Hour)},
			},
		}
		if isJobTimedOut(job) {
			t.Error("expected false when no timeout is configured")
		}
	})

	t.Run("no start time", func(t *testing.T) {
		job := &kubeopenv1alpha1.Job{
			Spec: kubeopenv1alpha1.JobSpec{
				Timeout: &metav1.Duration{Duration: 30 * time.Minute},
			},
		}
		if isJobTimedOut(job) {
			t.Error("expected false when start time is not set (job still in queue)")
		}
	})

	t.Run("both nil", func(t *testing.T) {
		job := &kubeopenv1alpha1.Job{}
		if isJobTimedOut(job) {
			t.Error("expected false when both timeout and start time are nil")
		}
	})

	t.Run("within timeout window", func(t *testing.T) {
		job := &kubeopenv1alpha1.Job{
			Spec: kubeopenv1alpha1.JobSpec{
				Timeout: &metav1.Duration{Duration: 30 * time.Minute},
			},
			Status: kubeopenv1alpha1.JobExecutionStatus{
				StartTime: &metav1.Time{Time: time.Now().Add(-10 * time.Minute)},
			},
		}
		if isJobTimedOut(job) {
			t.Error("expected false when elapsed (10m) < timeout (30m)")
		}
	})

	t.Run("exactly at timeout boundary", func(t *testing.T) {
		job := &kubeopenv1alpha1.Job{
			Spec: kubeopenv1alpha1.JobSpec{
				Timeout: &metav1.Duration{Duration: 30 * time.Minute},
			},
			Status: kubeopenv1alpha1.JobExecutionStatus{
				// Start time is exactly 30 minutes ago; elapsed >= timeout → timed out
				StartTime: &metav1.Time{Time: time.Now().Add(-30 * time.Minute)},
			},
		}
		if !isJobTimedOut(job) {
			t.Error("expected true when elapsed exactly equals timeout")
		}
	})

	t.Run("exceeded timeout", func(t *testing.T) {
		job := &kubeopenv1alpha1.Job{
			Spec: kubeopenv1alpha1.JobSpec{
				Timeout: &metav1.Duration{Duration: 30 * time.Minute},
			},
			Status: kubeopenv1alpha1.JobExecutionStatus{
				StartTime: &metav1.Time{Time: time.Now().Add(-1 * time.Hour)},
			},
		}
		if !isJobTimedOut(job) {
			t.Error("expected true when elapsed (1h) > timeout (30m)")
		}
	})

	t.Run("queue time excluded", func(t *testing.T) {
		// Job was created 2 hours ago but started 10 minutes ago.
		// Timeout is 30 minutes. Should NOT be timed out because
		// timeout is measured from startTime, not creation time.
		job := &kubeopenv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{
				CreationTimestamp: metav1.NewTime(time.Now().Add(-2 * time.Hour)),
			},
			Spec: kubeopenv1alpha1.JobSpec{
				Timeout: &metav1.Duration{Duration: 30 * time.Minute},
			},
			Status: kubeopenv1alpha1.JobExecutionStatus{
				StartTime: &metav1.Time{Time: time.Now().Add(-10 * time.Minute)},
			},
		}
		if isJobTimedOut(job) {
			t.Error("expected false: timeout should be measured from startTime (10m ago), not creation time (2h ago)")
		}
	})

	t.Run("very short timeout", func(t *testing.T) {
		job := &kubeopenv1alpha1.Job{
			Spec: kubeopenv1alpha1.JobSpec{
				Timeout: &metav1.Duration{Duration: 1 * time.Second},
			},
			Status: kubeopenv1alpha1.JobExecutionStatus{
				StartTime: &metav1.Time{Time: time.Now().Add(-2 * time.Second)},
			},
		}
		if !isJobTimedOut(job) {
			t.Error("expected true for 1-second timeout with 2-second elapsed")
		}
	})

	t.Run("zero timeout immediately expires", func(t *testing.T) {
		job := &kubeopenv1alpha1.Job{
			Spec: kubeopenv1alpha1.JobSpec{
				Timeout: &metav1.Duration{Duration: 0},
			},
			Status: kubeopenv1alpha1.JobExecutionStatus{
				StartTime: &metav1.Time{Time: time.Now()},
			},
		}
		if !isJobTimedOut(job) {
			t.Error("expected true when timeout is zero (immediately expires)")
		}
	})
}

func TestGetPodFailureDetail(t *testing.T) {

	t.Run("empty when all containers succeeded", func(t *testing.T) {
		pod := &corev1.Pod{
			Status: corev1.PodStatus{
				ContainerStatuses: []corev1.ContainerStatus{
					{
						Name: "agent",
						State: corev1.ContainerState{
							Terminated: &corev1.ContainerStateTerminated{
								ExitCode: 0,
								Reason:   "Completed",
							},
						},
					},
				},
			},
		}
		detail := getPodFailureDetail(pod)
		if detail != "" {
			t.Errorf("expected empty detail, got %q", detail)
		}
	})

	t.Run("returns detail for main container failure", func(t *testing.T) {
		pod := &corev1.Pod{
			Status: corev1.PodStatus{
				ContainerStatuses: []corev1.ContainerStatus{
					{
						Name: "agent",
						State: corev1.ContainerState{
							Terminated: &corev1.ContainerStateTerminated{
								ExitCode: 1,
								Reason:   "Error",
								Message:  "Model not found",
							},
						},
					},
				},
			},
		}
		detail := getPodFailureDetail(pod)
		if detail == "" {
			t.Error("expected non-empty detail")
		}
		if detail != "container agent: exit code 1 (Error: Model not found)" {
			t.Errorf("unexpected detail: %q", detail)
		}
	})

	t.Run("returns detail for init container failure", func(t *testing.T) {
		pod := &corev1.Pod{
			Status: corev1.PodStatus{
				InitContainerStatuses: []corev1.ContainerStatus{
					{
						Name: "git-init-0",
						State: corev1.ContainerState{
							Terminated: &corev1.ContainerStateTerminated{
								ExitCode: 128,
								Reason:   "Error",
							},
						},
					},
				},
			},
		}
		detail := getPodFailureDetail(pod)
		if detail == "" {
			t.Error("expected non-empty detail")
		}
		if detail != "container git-init-0: exit code 128 (Error)" {
			t.Errorf("unexpected detail: %q", detail)
		}
	})

	t.Run("returns OOMKilled detail", func(t *testing.T) {
		pod := &corev1.Pod{
			Status: corev1.PodStatus{
				ContainerStatuses: []corev1.ContainerStatus{
					{
						Name: "agent",
						State: corev1.ContainerState{
							Terminated: &corev1.ContainerStateTerminated{
								ExitCode: 137,
								Reason:   "OOMKilled",
							},
						},
					},
				},
			},
		}
		detail := getPodFailureDetail(pod)
		if detail != "container agent: OOMKilled" {
			t.Errorf("unexpected detail: %q", detail)
		}
	})

	t.Run("prioritizes init container failure over main container", func(t *testing.T) {
		pod := &corev1.Pod{
			Status: corev1.PodStatus{
				InitContainerStatuses: []corev1.ContainerStatus{
					{
						Name: "git-init-0",
						State: corev1.ContainerState{
							Terminated: &corev1.ContainerStateTerminated{
								ExitCode: 1,
								Reason:   "Error",
							},
						},
					},
				},
				ContainerStatuses: []corev1.ContainerStatus{
					{
						Name: "agent",
						State: corev1.ContainerState{
							Terminated: &corev1.ContainerStateTerminated{
								ExitCode: 1,
								Reason:   "Error",
							},
						},
					},
				},
			},
		}
		detail := getPodFailureDetail(pod)
		if detail != "container git-init-0: exit code 1 (Error)" {
			t.Errorf("unexpected detail: %q", detail)
		}
	})
}

// A Pod that has not started must show on the Job why, instead of the Job sitting Running with no hint.
func TestPodPendingConditionTellsWhy(t *testing.T) {
	reasonRE := regexp.MustCompile(`^[A-Za-z]([A-Za-z0-9_,:]*[A-Za-z0-9_])?$`)
	job := &kubeopenv1alpha1.Job{}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "j-pod"}, Status: corev1.PodStatus{Phase: corev1.PodPending}}

	// nothing known yet
	if !syncPodPendingCondition(job, pod) {
		t.Fatal("a Pending pod must set the condition")
	}
	c := meta.FindStatusCondition(job.Status.Conditions, kubeopenv1alpha1.ConditionTypePodPending)
	if c == nil || c.Status != metav1.ConditionTrue || c.Reason != "Pending" {
		t.Fatalf("condition = %+v", c)
	}
	if syncPodPendingCondition(job, pod) {
		t.Fatal("an unchanged condition must not trigger another status write")
	}

	// not schedulable
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: "Unschedulable", Message: "0/6 nodes are available: 1 Insufficient memory"}}
	syncPodPendingCondition(job, pod)
	c = meta.FindStatusCondition(job.Status.Conditions, kubeopenv1alpha1.ConditionTypePodPending)
	if c.Reason != "Unschedulable" || !strings.Contains(c.Message, "Insufficient memory") {
		t.Fatalf("unschedulable: %+v", c)
	}

	// image cannot be pulled (wins over the scheduling condition)
	pod.Status.InitContainerStatuses = []corev1.ContainerStatus{{Name: "kubeadp-init", State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff", Message: "back-off pulling image x"}}}}
	syncPodPendingCondition(job, pod)
	c = meta.FindStatusCondition(job.Status.Conditions, kubeopenv1alpha1.ConditionTypePodPending)
	if c.Reason != "ImagePullBackOff" || !strings.Contains(c.Message, "kubeadp-init") || !reasonRE.MatchString(c.Reason) {
		t.Fatalf("image pull: %+v", c)
	}

	// the pod starts: the condition turns False; a Job that never had it gets nothing
	pod.Status.Phase = corev1.PodRunning
	if !syncPodPendingCondition(job, pod) {
		t.Fatal("a started pod must clear the condition")
	}
	c = meta.FindStatusCondition(job.Status.Conditions, kubeopenv1alpha1.ConditionTypePodPending)
	if c.Status != metav1.ConditionFalse || c.Reason != "PodStarted" {
		t.Fatalf("cleared condition = %+v", c)
	}
	if syncPodPendingCondition(&kubeopenv1alpha1.Job{}, pod) {
		t.Fatal("no condition to clear")
	}
}
