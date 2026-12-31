// Copyright Contributors to the kubeadp project

package kubeadp_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/cjblackout/kubeadp/internal/kubeadp"
	"github.com/cjblackout/kubeadp/internal/kubeadp/fake"
)

// TestDiffLimitedServesUpToTheLimit verifies DiffLimited returns the diff up
// to the limit and fails with DiffTooLargeError beyond it, in both answer
// shapes (plain diff and JSON envelope).
func TestDiffLimitedServesUpToTheLimit(t *testing.T) {
	fw := fake.New("token-123")
	defer fw.Close()
	fw.AddJob(&kubeadp.Job{JobID: "job-1", Status: "running", Engine: "opencode"})

	c, err := kubeadp.New(fw.URL(), "token-123")
	if err != nil {
		t.Fatalf("New() failed: %v", err)
	}
	ctx := context.Background()

	// Under the limit: the diff is returned, plain and as JSON envelope.
	fw.SetDiff("job-1", "plain diff")
	for _, stat := range []bool{false, true} {
		diff, err := c.DiffLimited(ctx, "job-1", stat, 1024)
		if err != nil {
			t.Fatalf("DiffLimited(stat=%v) under the limit: %v", stat, err)
		}
		if diff != "plain diff" {
			t.Errorf("DiffLimited(stat=%v) = %q, want %q", stat, diff, "plain diff")
		}
	}

	// Over the limit: DiffTooLargeError carrying the limit, not the content.
	fw.SetDiff("job-1", strings.Repeat("x", 2048))
	_, err = c.DiffLimited(ctx, "job-1", false, 1024)
	if err == nil {
		t.Fatal("DiffLimited over the limit: no error, want DiffTooLargeError")
	}
	var tooLarge *kubeadp.DiffTooLargeError
	if !errors.As(err, &tooLarge) {
		t.Fatalf("DiffLimited over the limit: error %v, want *DiffTooLargeError", err)
	}
	if tooLarge.Limit != 1024 {
		t.Errorf("DiffTooLargeError.Limit = %d, want 1024", tooLarge.Limit)
	}

	// At the limit: still served.
	fw.SetDiff("job-1", strings.Repeat("x", 1024))
	diff, err := c.DiffLimited(ctx, "job-1", false, 1024)
	if err != nil {
		t.Fatalf("DiffLimited at the limit: %v", err)
	}
	if len(diff) != 1024 {
		t.Errorf("DiffLimited at the limit: %d bytes, want 1024", len(diff))
	}
}
