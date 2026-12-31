// Copyright Contributors to the kubeadp project

package handlers

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"

	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

// jobSortText returns the text a job is sorted by; nil for a key that is not a text.
var jobSortText = map[string]func(*kubeadpv1alpha1.Job) string{
	"name": func(j *kubeadpv1alpha1.Job) string {
		return cmp.Or(j.Spec.DisplayName, j.Name)
	},
	"namespace": func(j *kubeadpv1alpha1.Job) string { return j.Namespace },
	"project":   func(j *kubeadpv1alpha1.Job) string { return j.Spec.Project },
	"agent": func(j *kubeadpv1alpha1.Job) string {
		if j.Status.AgentRef != nil {
			return j.Status.AgentRef.Name
		}
		if j.Spec.AgentRef != nil {
			return j.Spec.AgentRef.Name
		}
		return ""
	},
	"state": func(j *kubeadpv1alpha1.Job) string {
		// The console shows these two by the result of the run.
		if w := j.Status.Worker; w != nil && (w.Status == "lost" || w.Status == "paused") {
			return w.Status
		}
		return jobState(j)
	},
}

func jobCost(j *kubeadpv1alpha1.Job) float64 {
	if j.Status.Session == nil || j.Status.Session.Summary == nil {
		return 0
	}
	cost, err := strconv.ParseFloat(j.Status.Session.Summary.Cost, 64)
	if err != nil {
		return 0
	}
	return cost
}

// sortJobs sorts all jobs of a list before a page is cut from it. Jobs with the
// same value are sorted by age, newest first. Numbers in names sort by value.
func sortJobs(jobs []kubeadpv1alpha1.Job, by, order string) error {
	newest := func(a, b *kubeadpv1alpha1.Job) int {
		return b.CreationTimestamp.Compare(a.CreationTimestamp.Time)
	}
	var compare func(a, b *kubeadpv1alpha1.Job) int
	switch text := jobSortText[by]; {
	case text != nil:
		c := collate.New(language.English, collate.Numeric, collate.IgnoreCase)
		compare = func(a, b *kubeadpv1alpha1.Job) int { return c.CompareString(text(a), text(b)) }
	case by == "cost":
		compare = func(a, b *kubeadpv1alpha1.Job) int { return cmp.Compare(jobCost(a), jobCost(b)) }
	case by == "" || by == "created":
		compare = func(a, b *kubeadpv1alpha1.Job) int { return newest(b, a) }
	default:
		return fmt.Errorf("invalid sortBy %q", by)
	}
	slices.SortStableFunc(jobs, func(a, b kubeadpv1alpha1.Job) int {
		c := compare(&a, &b)
		if order != "asc" {
			c = -c
		}
		return cmp.Or(c, newest(&a, &b))
	})
	return nil
}
