// Copyright Contributors to the kubeadp project

//go:build !integration

package controller

import (
	"os"
	"strings"
	"testing"
)

// TestQuotaOverrideRightPolicyHasNoAgentParameter checks that the
// quota-override-right policy takes no Agent parameter: the right on
// jobs/quota-override does not depend on the Agent of the Job, so the policy
// must not declare a paramKind, compare the parameter with the job's
// agentRef, or bind a parameter reference.
func TestQuotaOverrideRightPolicyHasNoAgentParameter(t *testing.T) {
	b, err := os.ReadFile("../../charts/kubeadp/templates/rbac/quota-override-vap.yaml")
	if err != nil {
		t.Fatalf("read template: %v", err)
	}
	s := string(b)

	for _, gone := range []string{"paramKind", "paramRef", "params."} {
		if strings.Contains(s, gone) {
			t.Errorf("the quota-override-right policy must not use an Agent parameter, found %q", gone)
		}
	}
	// The right check itself must stay, for Jobs and CronJob templates.
	for _, want := range []string{`subresource("quota-override")`, `check("update")`} {
		if !strings.Contains(s, want) {
			t.Errorf("the rights check must stay, missing %q", want)
		}
	}
}
