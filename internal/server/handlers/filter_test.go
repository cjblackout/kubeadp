// Copyright Contributors to the kubeadp project

package handlers

import (
	"net/http"
	"net/url"
	"testing"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestParseFilterOptions(t *testing.T) {
	t.Run("defaults", func(t *testing.T) {
		r := &http.Request{URL: &url.URL{RawQuery: ""}}
		opts, err := ParseFilterOptions(r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if opts.Limit != 20 {
			t.Errorf("default limit = %d, want 20", opts.Limit)
		}
		if opts.Offset != 0 {
			t.Errorf("default offset = %d, want 0", opts.Offset)
		}
		if opts.SortOrder != "desc" {
			t.Errorf("default sortOrder = %q, want desc", opts.SortOrder)
		}
		if opts.Name != "" {
			t.Errorf("default name = %q, want empty", opts.Name)
		}
		if opts.Phase != "" {
			t.Errorf("default phase = %q, want empty", opts.Phase)
		}
	})

	t.Run("all params", func(t *testing.T) {
		r := &http.Request{URL: &url.URL{
			RawQuery: "name=foo&phase=Running&limit=50&offset=10&sortOrder=asc",
		}}
		opts, err := ParseFilterOptions(r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if opts.Name != "foo" {
			t.Errorf("name = %q, want foo", opts.Name)
		}
		if opts.Phase != "Running" {
			t.Errorf("phase = %q, want Running", opts.Phase)
		}
		if opts.Limit != 50 {
			t.Errorf("limit = %d, want 50", opts.Limit)
		}
		if opts.Offset != 10 {
			t.Errorf("offset = %d, want 10", opts.Offset)
		}
		if opts.SortOrder != "asc" {
			t.Errorf("sortOrder = %q, want asc", opts.SortOrder)
		}
	})

	t.Run("limit capped at 100", func(t *testing.T) {
		r := &http.Request{URL: &url.URL{RawQuery: "limit=500"}}
		opts, err := ParseFilterOptions(r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if opts.Limit != 100 {
			t.Errorf("limit = %d, want 100 (capped)", opts.Limit)
		}
	})

	t.Run("invalid limit returns error", func(t *testing.T) {
		r := &http.Request{URL: &url.URL{RawQuery: "limit=abc"}}
		_, err := ParseFilterOptions(r)
		if err == nil {
			t.Fatal("expected error for non-integer limit")
		}
	})

	t.Run("invalid offset returns error", func(t *testing.T) {
		r := &http.Request{URL: &url.URL{RawQuery: "offset=abc"}}
		_, err := ParseFilterOptions(r)
		if err == nil {
			t.Fatal("expected error for non-integer offset")
		}
	})

	t.Run("negative limit uses default", func(t *testing.T) {
		r := &http.Request{URL: &url.URL{RawQuery: "limit=-5"}}
		opts, err := ParseFilterOptions(r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if opts.Limit != 20 {
			t.Errorf("limit = %d, want 20 (default for negative)", opts.Limit)
		}
	})

	t.Run("negative offset uses default", func(t *testing.T) {
		r := &http.Request{URL: &url.URL{RawQuery: "offset=-1"}}
		opts, err := ParseFilterOptions(r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if opts.Offset != 0 {
			t.Errorf("offset = %d, want 0 (default for negative)", opts.Offset)
		}
	})

	t.Run("invalid sortOrder uses default", func(t *testing.T) {
		r := &http.Request{URL: &url.URL{RawQuery: "sortOrder=invalid"}}
		opts, err := ParseFilterOptions(r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if opts.SortOrder != "desc" {
			t.Errorf("sortOrder = %q, want desc (default for invalid)", opts.SortOrder)
		}
	})

	t.Run("valid labelSelector", func(t *testing.T) {
		r := &http.Request{URL: &url.URL{RawQuery: "labelSelector=app%3Dtest"}}
		opts, err := ParseFilterOptions(r)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if opts.LabelSelector == nil {
			t.Fatal("expected non-nil LabelSelector")
		}
	})

	t.Run("invalid labelSelector returns error", func(t *testing.T) {
		r := &http.Request{URL: &url.URL{RawQuery: "labelSelector=%21%21invalid"}}
		_, err := ParseFilterOptions(r)
		if err == nil {
			t.Fatal("expected error for invalid labelSelector")
		}
	})
}

func TestBuildListOptions(t *testing.T) {
	t.Run("with namespace", func(t *testing.T) {
		listOpts := BuildListOptions("my-ns", nil)
		if len(listOpts) != 1 {
			t.Errorf("expected 1 list option, got %d", len(listOpts))
		}
	})

	t.Run("empty namespace", func(t *testing.T) {
		listOpts := BuildListOptions("", nil)
		if len(listOpts) != 0 {
			t.Errorf("expected 0 list options for empty namespace, got %d", len(listOpts))
		}
	})

	t.Run("with namespace and label selector", func(t *testing.T) {
		r := &http.Request{URL: &url.URL{RawQuery: "labelSelector=app%3Dtest"}}
		opts, _ := ParseFilterOptions(r)
		listOpts := BuildListOptions("my-ns", opts)
		if len(listOpts) != 2 {
			t.Errorf("expected 2 list options (namespace + labels), got %d", len(listOpts))
		}
	})

	t.Run("nil opts with namespace", func(t *testing.T) {
		listOpts := BuildListOptions("ns", nil)
		if len(listOpts) != 1 {
			t.Errorf("expected 1 list option, got %d", len(listOpts))
		}
	})
}

func TestMatchesNameFilter(t *testing.T) {
	tests := []struct {
		name   string
		filter string
		want   bool
	}{
		{"test-agent", "", true},      // empty filter matches all
		{"test-agent", "test", true},  // substring match
		{"test-agent", "AGENT", true}, // case insensitive
		{"test-agent", "prod", false}, // no match
		{"my-job-123", "job", true},   // middle substring
		{"UPPERCASE", "upper", true},  // case insensitive both ways
		{"", "anything", false},       // empty name
		{"", "", true},                // both empty
	}

	for _, tt := range tests {
		t.Run(tt.name+"_"+tt.filter, func(t *testing.T) {
			got := MatchesNameFilter(tt.name, tt.filter)
			if got != tt.want {
				t.Errorf("MatchesNameFilter(%q, %q) = %v, want %v", tt.name, tt.filter, got, tt.want)
			}
		})
	}
}

func TestMatchesPhaseFilter(t *testing.T) {
	tests := []struct {
		phase  string
		filter string
		want   bool
	}{
		{"Running", "", true},                  // empty filter matches all
		{"Running", "Running", true},           // exact match
		{"running", "Running", true},           // case insensitive
		{"Running", "running", true},           // case insensitive other way
		{"Running", "Failed", false},           // no match
		{"Running", "Running,Failed", true},    // comma-separated first
		{"Failed", "Running,Failed", true},     // comma-separated second
		{"Completed", "Running,Failed", false}, // comma-separated no match
		{"Running", " Running ", true},         // trimmed whitespace
		{"Failed", "Running, Failed", true},    // comma with space
	}

	for _, tt := range tests {
		t.Run(tt.phase+"_"+tt.filter, func(t *testing.T) {
			got := MatchesPhaseFilter(tt.phase, tt.filter)
			if got != tt.want {
				t.Errorf("MatchesPhaseFilter(%q, %q) = %v, want %v", tt.phase, tt.filter, got, tt.want)
			}
		})
	}
}

func TestJobState(t *testing.T) {
	tests := []struct {
		phase  kubeadpv1alpha1.JobPhase
		status string
		want   string
	}{
		{kubeadpv1alpha1.JobPhaseRunning, "running", "Running"},
		{kubeadpv1alpha1.JobPhaseCompleted, "done", "Completed"},
		{kubeadpv1alpha1.JobPhaseCompleted, "failed", "Failed"},
		{kubeadpv1alpha1.JobPhaseCompleted, "incomplete", "Failed"},
		{kubeadpv1alpha1.JobPhaseCompleted, "self-terminated", "Failed"},
		{kubeadpv1alpha1.JobPhaseCompleted, "quota-exhausted", "Failed"},
		{kubeadpv1alpha1.JobPhaseCompleted, "killed", "Killed"},
		{kubeadpv1alpha1.JobPhaseFailed, "lost", "Failed"},
		// A retried job runs again although its last run failed.
		{kubeadpv1alpha1.JobPhaseRunning, "failed", "Running"},
	}
	for _, tt := range tests {
		job := &kubeadpv1alpha1.Job{}
		job.Status.Phase = tt.phase
		job.Status.Worker = &kubeadpv1alpha1.WorkerJobStatus{Status: tt.status}
		if got := jobState(job); got != tt.want {
			t.Errorf("jobState(%s, %s) = %s, want %s", tt.phase, tt.status, got, tt.want)
		}
	}
	if got := jobState(&kubeadpv1alpha1.Job{}); got != "" {
		t.Errorf("jobState of a new job = %q, want empty", got)
	}
}

func TestMatchesStateFilter(t *testing.T) {
	tests := []struct {
		phase  kubeadpv1alpha1.JobPhase
		status string
		filter string
		want   bool
	}{
		{kubeadpv1alpha1.JobPhaseFailed, "lost", "Lost", true},
		{kubeadpv1alpha1.JobPhaseFailed, "lost", "Failed", true},
		{kubeadpv1alpha1.JobPhaseCompleted, "failed", "Lost", false},
		{kubeadpv1alpha1.JobPhaseRunning, "paused", "Paused,Queued", true},
		{kubeadpv1alpha1.JobPhaseRunning, "paused", "Running", true},
		{kubeadpv1alpha1.JobPhaseRunning, "running", "Paused", false},
		{kubeadpv1alpha1.JobPhaseRunning, "failed", "Failed", false},
	}
	for _, tt := range tests {
		job := &kubeadpv1alpha1.Job{}
		job.Status.Phase = tt.phase
		job.Status.Worker = &kubeadpv1alpha1.WorkerJobStatus{Status: tt.status}
		if got := matchesStateFilter(job, tt.filter); got != tt.want {
			t.Errorf("matchesStateFilter(%s, %s, %s) = %v, want %v", tt.phase, tt.status, tt.filter, got, tt.want)
		}
	}
	if matchesStateFilter(&kubeadpv1alpha1.Job{}, "Lost") {
		t.Error("a new job matches Lost")
	}
}
