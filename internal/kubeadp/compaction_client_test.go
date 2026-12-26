// Copyright Contributors to the kubeadp project

package kubeadp_test

import (
	"context"
	"testing"

	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

func boolPtr(v bool) *bool { return &v }

func TestStartCarriesCompactBeforeRetry(t *testing.T) {
	fw := fake.New("")
	defer fw.Close()

	c, err := kubeadp.New(fw.URL(), "")
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}

	on := true
	job, err := c.Start(context.Background(), kubeadp.StartRequest{
		Project:            "proj",
		Prompt:             "do it",
		CompactBeforeRetry: &on,
	})
	if err != nil {
		t.Fatalf("Start() failed: %v", err)
	}

	got := fw.StartCompactBeforeRetry(job.JobID)
	if got == nil || *got != true {
		t.Fatalf("StartCompactBeforeRetry = %v, want true", got)
	}

	// A start without the field must not set it.
	job2, err := c.Start(context.Background(), kubeadp.StartRequest{Project: "proj", Prompt: "no override"})
	if err != nil {
		t.Fatalf("Start() failed: %v", err)
	}
	if got := fw.StartCompactBeforeRetry(job2.JobID); got != nil {
		t.Fatalf("StartCompactBeforeRetry = %v, want nil when unset", got)
	}
}

func TestRetryCarriesCompact(t *testing.T) {
	fw := fake.New("")
	defer fw.Close()

	c, err := kubeadp.New(fw.URL(), "")
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}

	job, err := c.Start(context.Background(), kubeadp.StartRequest{Project: "proj", Prompt: "do it"})
	if err != nil {
		t.Fatalf("Start() failed: %v", err)
	}

	// With compact set.
	off := false
	if err := c.RetryWithOptions(context.Background(), job.JobID, "again", kubeadp.RetryOptions{Compact: &off}); err != nil {
		t.Fatalf("RetryWithOptions() failed: %v", err)
	}
	if got := fw.RetryCompact(job.JobID); got == nil || *got != false {
		t.Fatalf("RetryCompact = %v, want false", got)
	}

	// Without compact set.
	if err := c.Retry(context.Background(), job.JobID, "no override"); err != nil {
		t.Fatalf("Retry() failed: %v", err)
	}
	if got := fw.RetryCompact(job.JobID); got != nil {
		t.Fatalf("RetryCompact = %v, want nil when unset (inherited)", got)
	}
}
