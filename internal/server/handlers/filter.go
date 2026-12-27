// Copyright Contributors to the kubeadp project

package handlers

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

// FilterOptions holds parsed filter parameters from HTTP request
type FilterOptions struct {
	Name          string
	Phase         string
	State         string
	LabelSelector labels.Selector
	Limit         int
	Offset        int
	SortBy        string
	SortOrder     string
}

// ParseFilterOptions extracts filter options from query params
func ParseFilterOptions(r *http.Request) (*FilterOptions, error) {
	opts := &FilterOptions{
		Limit:     20,
		Offset:    0,
		SortOrder: "desc",
	}

	// Parse name filter
	opts.Name = r.URL.Query().Get("name")

	// Parse phase filter
	opts.Phase = r.URL.Query().Get("phase")
	opts.State = r.URL.Query().Get("state")

	// Parse label selector (format: key1=value1,key2=value2)
	if labelStr := r.URL.Query().Get("labelSelector"); labelStr != "" {
		selector, err := labels.Parse(labelStr)
		if err != nil {
			return nil, err
		}
		opts.LabelSelector = selector
	}

	// Parse pagination
	if l := r.URL.Query().Get("limit"); l != "" {
		parsed, err := strconv.Atoi(l)
		if err != nil {
			return nil, fmt.Errorf("invalid limit %q", l)
		}
		if parsed > 0 {
			opts.Limit = min(parsed, 100)
		}
	}

	if o := r.URL.Query().Get("offset"); o != "" {
		parsed, err := strconv.Atoi(o)
		if err != nil {
			return nil, fmt.Errorf("invalid offset %q", o)
		}
		if parsed >= 0 {
			opts.Offset = parsed
		}
	}

	opts.SortBy = r.URL.Query().Get("sortBy")
	if so := r.URL.Query().Get("sortOrder"); so == "asc" || so == "desc" {
		opts.SortOrder = so
	}

	return opts, nil
}

// BuildListOptions converts FilterOptions to Kubernetes client.ListOption slice
func BuildListOptions(namespace string, opts *FilterOptions) []client.ListOption {
	listOpts := []client.ListOption{}

	if namespace != "" {
		listOpts = append(listOpts, client.InNamespace(namespace))
	}

	if opts != nil && opts.LabelSelector != nil && !opts.LabelSelector.Empty() {
		listOpts = append(listOpts, client.MatchingLabelsSelector{
			Selector: opts.LabelSelector,
		})
	}

	return listOpts
}

// MatchesNameFilter checks if a resource name matches the name filter (case-insensitive substring)
func MatchesNameFilter(name, filter string) bool {
	if filter == "" {
		return true
	}
	return strings.Contains(strings.ToLower(name), strings.ToLower(filter))
}

// MatchesResourceNameFilter checks if a resource matches the name filter
// against either its object name or its display name (case-insensitive
// substring). The display name is matched too so a user who remembers a
// session or Job by its human readable name can find it by typing it.
func MatchesResourceNameFilter(name, displayName, filter string) bool {
	if MatchesNameFilter(name, filter) {
		return true
	}
	return displayName != "" && MatchesNameFilter(displayName, filter)
}

// jobState is the state of a job as the dashboard counts and filters it. The
// phase Completed only says that the run has ended; its result decides whether
// it completed, failed or was killed.
func jobState(job *kubeadpv1alpha1.Job) string {
	phase := string(job.Status.Phase)
	if job.Status.Worker == nil {
		return phase
	}
	switch job.Status.Worker.Status {
	case "killed":
		return "Killed"
	case "failed", "incomplete", "self-terminated", "quota-exhausted", "lost":
		if job.Status.Phase == kubeadpv1alpha1.JobPhaseCompleted {
			return string(kubeadpv1alpha1.JobPhaseFailed)
		}
	}
	return phase
}

// matchesStateFilter also finds the states the console shows by the result of
// the run although they count as another one: Lost counts as Failed, Paused as
// Running.
func matchesStateFilter(job *kubeadpv1alpha1.Job, filter string) bool {
	if MatchesPhaseFilter(jobState(job), filter) {
		return true
	}
	if job.Status.Worker == nil {
		return false
	}
	switch job.Status.Worker.Status {
	case "lost", "paused":
		return MatchesPhaseFilter(job.Status.Worker.Status, filter)
	}
	return false
}

// MatchesPhaseFilter checks if a phase matches the filter, supporting comma-separated values (e.g. "Running,Failed")
func MatchesPhaseFilter(phase, filter string) bool {
	if filter == "" {
		return true
	}
	for _, f := range strings.Split(filter, ",") {
		if strings.EqualFold(phase, strings.TrimSpace(f)) {
			return true
		}
	}
	return false
}
