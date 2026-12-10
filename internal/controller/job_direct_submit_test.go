// Copyright Contributors to the kubeadp project

package controller

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestBuildStartRequest_IncludesIdempotencyKeyAndOptions(t *testing.T) {
	sandbox := true
	plan := false
	hsEnabled := true
	engine := kubeadpv1alpha1.AgentEngineOpenCode
	desc := "fix the bug"
	job := &kubeadpv1alpha1.Job{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "test-job",
			Namespace: "default",
			UID:       types.UID("uid-1234-5678"),
		},
		Spec: kubeadpv1alpha1.JobSpec{
			AgentRef:     &kubeadpv1alpha1.AgentReference{Name: "my-agent"},
			Project:      "my-project",
			Description:  &desc,
			GitRef:       "main",
			Model:        "claude-sonnet",
			Effort:       "high",
			Sandbox:      &sandbox,
			Plan:         &plan,
			AddDirs:      []string{"/extra"},
			Proxy:        "http://proxy:8080",
			Jobset:       "js-1",
			FromWorktree: "/wt",
			FromPatch:    &kubeadpv1alpha1.FromPatchSource{Text: "diff --git"},
			Hindsight: &kubeadpv1alpha1.JobHindsight{
				Enabled: &hsEnabled,
				Bank:    "kubeadp",
				Query:   "recent",
			},
		},
	}

	cfg := agentConfig{
		engine: &engine,
	}

	req := buildStartRequest(job, cfg)
	if req.IdempotencyKey != "uid-1234-5678" {
		t.Fatalf("expected IdempotencyKey uid-1234-5678, got %q", req.IdempotencyKey)
	}
	if req.Project != "my-project" || req.Prompt != "fix the bug" {
		t.Fatalf("unexpected project/prompt: %+v", req)
	}
	if req.Engine != "opencode" || req.Model != "claude-sonnet" || req.Effort != "high" {
		t.Fatalf("unexpected engine/model/effort: %+v", req)
	}
	if !req.Sandbox || req.Plan {
		t.Fatalf("unexpected sandbox/plan: %+v", req)
	}
	if req.Hindsight != "on" || req.HindsightBank != "kubeadp" || req.HindsightQuery != "recent" {
		t.Fatalf("unexpected hindsight: %+v", req)
	}
}
