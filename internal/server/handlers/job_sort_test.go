// Copyright Contributors to the kubeadp project

package handlers

import (
	"slices"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestSortJobs(t *testing.T) {
	now := time.Now()
	job := func(name, display, agent, cost string, phase kubeadpv1alpha1.JobPhase, age time.Duration) kubeadpv1alpha1.Job {
		j := kubeadpv1alpha1.Job{ObjectMeta: metav1.ObjectMeta{Name: name, CreationTimestamp: metav1.NewTime(now.Add(-age))}}
		j.Spec.DisplayName = display
		j.Spec.AgentRef = &kubeadpv1alpha1.AgentReference{Name: agent}
		j.Status.Phase = phase
		if cost != "" {
			j.Status.Session = &kubeadpv1alpha1.SessionInfo{Summary: &kubeadpv1alpha1.SessionSummary{Cost: cost}}
		}
		return j
	}
	jobs := []kubeadpv1alpha1.Job{
		job("job-10", "", "b", "9.5", "Running", 3*time.Hour),
		job("job-2", "", "a", "10.25", "Completed", 2*time.Hour),
		job("x", "Alpha", "b", "", "Failed", time.Hour),
	}
	for _, tc := range []struct {
		by, order string
		want      []string
	}{
		{"", "desc", []string{"x", "job-2", "job-10"}},
		{"created", "asc", []string{"job-10", "job-2", "x"}},
		{"name", "asc", []string{"x", "job-2", "job-10"}},
		{"name", "desc", []string{"job-10", "job-2", "x"}},
		{"cost", "desc", []string{"job-2", "job-10", "x"}},
		{"agent", "asc", []string{"job-2", "x", "job-10"}},
		{"state", "asc", []string{"job-2", "x", "job-10"}},
	} {
		got := slices.Clone(jobs)
		if err := sortJobs(got, tc.by, tc.order); err != nil {
			t.Fatal(err)
		}
		names := make([]string, len(got))
		for i := range got {
			names[i] = got[i].Name
		}
		if !slices.Equal(names, tc.want) {
			t.Errorf("sortBy=%q %s: got %v, want %v", tc.by, tc.order, names, tc.want)
		}
	}
	if sortJobs(slices.Clone(jobs), "unknown", "asc") == nil {
		t.Error("an unknown sort key must be refused")
	}
}
