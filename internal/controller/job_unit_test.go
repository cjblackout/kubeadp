// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestIsJobFinished(t *testing.T) {
	tests := []struct {
		name     string
		phase    kubeadpv1alpha1.JobPhase
		expected bool
	}{
		{"empty phase", "", false},
		{"pending", kubeadpv1alpha1.JobPhasePending, false},
		{"running", kubeadpv1alpha1.JobPhaseRunning, false},
		{"queued", kubeadpv1alpha1.JobPhaseQueued, false},
		{"completed", kubeadpv1alpha1.JobPhaseCompleted, true},
		{"failed", kubeadpv1alpha1.JobPhaseFailed, true},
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
		job := &kubeadpv1alpha1.Job{}
		if isJobStoppedByUser(job) {
			t.Error("expected false when annotations are nil")
		}
	})

	t.Run("no stop annotation", func(t *testing.T) {
		job := &kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{"other": "value"},
			},
		}
		if isJobStoppedByUser(job) {
			t.Error("expected false when stop annotation is missing")
		}
	})

	t.Run("stop annotation set to true", func(t *testing.T) {
		job := &kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{AnnotationStop: "true"},
			},
		}
		if !isJobStoppedByUser(job) {
			t.Error("expected true when stop annotation is 'true'")
		}
	})

	t.Run("stop annotation set to false", func(t *testing.T) {
		job := &kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{
				Annotations: map[string]string{AnnotationStop: "false"},
			},
		}
		if isJobStoppedByUser(job) {
			t.Error("expected false when stop annotation is 'false'")
		}
	})

	t.Run("stop annotation empty", func(t *testing.T) {
		job := &kubeadpv1alpha1.Job{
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
		job := &kubeadpv1alpha1.Job{
			Status: kubeadpv1alpha1.JobExecutionStatus{
				StartTime: &metav1.Time{Time: time.Now().Add(-1 * time.Hour)},
			},
		}
		if isJobTimedOut(job) {
			t.Error("expected false when no timeout is configured")
		}
	})

	t.Run("no start time", func(t *testing.T) {
		job := &kubeadpv1alpha1.Job{
			Spec: kubeadpv1alpha1.JobSpec{
				Timeout: &metav1.Duration{Duration: 30 * time.Minute},
			},
		}
		if isJobTimedOut(job) {
			t.Error("expected false when start time is not set (job still in queue)")
		}
	})

	t.Run("both nil", func(t *testing.T) {
		job := &kubeadpv1alpha1.Job{}
		if isJobTimedOut(job) {
			t.Error("expected false when both timeout and start time are nil")
		}
	})

	t.Run("within timeout window", func(t *testing.T) {
		job := &kubeadpv1alpha1.Job{
			Spec: kubeadpv1alpha1.JobSpec{
				Timeout: &metav1.Duration{Duration: 30 * time.Minute},
			},
			Status: kubeadpv1alpha1.JobExecutionStatus{
				StartTime: &metav1.Time{Time: time.Now().Add(-10 * time.Minute)},
			},
		}
		if isJobTimedOut(job) {
			t.Error("expected false when elapsed (10m) < timeout (30m)")
		}
	})

	t.Run("exactly at timeout boundary", func(t *testing.T) {
		job := &kubeadpv1alpha1.Job{
			Spec: kubeadpv1alpha1.JobSpec{
				Timeout: &metav1.Duration{Duration: 30 * time.Minute},
			},
			Status: kubeadpv1alpha1.JobExecutionStatus{
				// Start time is exactly 30 minutes ago; elapsed >= timeout → timed out
				StartTime: &metav1.Time{Time: time.Now().Add(-30 * time.Minute)},
			},
		}
		if !isJobTimedOut(job) {
			t.Error("expected true when elapsed exactly equals timeout")
		}
	})

	t.Run("exceeded timeout", func(t *testing.T) {
		job := &kubeadpv1alpha1.Job{
			Spec: kubeadpv1alpha1.JobSpec{
				Timeout: &metav1.Duration{Duration: 30 * time.Minute},
			},
			Status: kubeadpv1alpha1.JobExecutionStatus{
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
		job := &kubeadpv1alpha1.Job{
			ObjectMeta: metav1.ObjectMeta{
				CreationTimestamp: metav1.NewTime(time.Now().Add(-2 * time.Hour)),
			},
			Spec: kubeadpv1alpha1.JobSpec{
				Timeout: &metav1.Duration{Duration: 30 * time.Minute},
			},
			Status: kubeadpv1alpha1.JobExecutionStatus{
				StartTime: &metav1.Time{Time: time.Now().Add(-10 * time.Minute)},
			},
		}
		if isJobTimedOut(job) {
			t.Error("expected false: timeout should be measured from startTime (10m ago), not creation time (2h ago)")
		}
	})

	t.Run("very short timeout", func(t *testing.T) {
		job := &kubeadpv1alpha1.Job{
			Spec: kubeadpv1alpha1.JobSpec{
				Timeout: &metav1.Duration{Duration: 1 * time.Second},
			},
			Status: kubeadpv1alpha1.JobExecutionStatus{
				StartTime: &metav1.Time{Time: time.Now().Add(-2 * time.Second)},
			},
		}
		if !isJobTimedOut(job) {
			t.Error("expected true for 1-second timeout with 2-second elapsed")
		}
	})

	t.Run("zero timeout immediately expires", func(t *testing.T) {
		job := &kubeadpv1alpha1.Job{
			Spec: kubeadpv1alpha1.JobSpec{
				Timeout: &metav1.Duration{Duration: 0},
			},
			Status: kubeadpv1alpha1.JobExecutionStatus{
				StartTime: &metav1.Time{Time: time.Now()},
			},
		}
		if !isJobTimedOut(job) {
			t.Error("expected true when timeout is zero (immediately expires)")
		}
	})
}
