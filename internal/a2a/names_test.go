// Copyright Contributors to the kubeadp project

package a2a

import (
	"strings"
	"testing"

	kvalidation "k8s.io/apimachinery/pkg/util/validation"
)

func TestPrincipalSANames_BoundedAndCollisionFree(t *testing.T) {
	if got := SessionSAName("alpha"); got != "kubeadp-session-alpha" {
		t.Fatalf("SessionSAName(alpha) = %q, want kubeadp-session-alpha", got)
	}
	if got := JobSAName("job-123"); got != "kubeadp-job-job-123" {
		t.Fatalf("JobSAName(job-123) = %q, want kubeadp-job-job-123", got)
	}
	if got := AgentSAName("worker-1"); got != "kubeadp-agent-worker-1" {
		t.Fatalf("AgentSAName(worker-1) = %q, want kubeadp-agent-worker-1", got)
	}

	longA := strings.Repeat("a", 60) + "1"
	longB := strings.Repeat("a", 60) + "2"
	nameA := SessionSAName(longA)
	nameB := SessionSAName(longB)
	if len(nameA) > 63 || len(nameB) > 63 {
		t.Fatalf("names exceed 63 chars: %d, %d", len(nameA), len(nameB))
	}
	if nameA == nameB {
		t.Fatalf("expected distinct names for distinct long inputs, got %q", nameA)
	}
}

// TestPrincipalSANames_63CharInputs: an object whose name is already 63
// characters must still yield valid service-account (and bound secret) names.
func TestPrincipalSANames_63CharInputs(t *testing.T) {
	long := strings.Repeat("a", 63)
	for _, name := range []string{AgentSAName(long), SessionSAName(long), JobSAName(long)} {
		if errs := kvalidation.IsDNS1123Label(name); len(errs) != 0 {
			t.Fatalf("name %q is not a valid DNS label: %v", name, errs)
		}
	}
	if SessionSAName(long) == SessionSAName(strings.Repeat("a", 62)+"b") {
		t.Fatal("distinct long inputs must not collide")
	}
}
