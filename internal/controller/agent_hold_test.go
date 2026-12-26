// Copyright Contributors to the kubeadp project

package controller

import (
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"

	kubeadpv1alpha1 "github.com/cjblackout/kubeadp/api/v1alpha1"
)

func TestSandboxConditionHoldsJobs(t *testing.T) {
	r := &AgentReconciler{}
	agent := &kubeadpv1alpha1.Agent{}
	agent.Name = "worker"

	for _, step := range []struct {
		name    string
		sandbox map[string]any
		reason  string
	}{
		{"the sandbox cannot start", map[string]any{"error": "user namespace unsupported"}, kubeadpv1alpha1.ReasonAgentSandboxNotReady},
		{"the sandbox starts", map[string]any{"error": nil}, ""},
		{"it fails again", map[string]any{"error": "user namespace unsupported"}, kubeadpv1alpha1.ReasonAgentSandboxNotReady},
		{"the worker does not report it", map[string]any{"runtime": "gvisor"}, ""},
	} {
		syncSandboxCondition(r, agent, step.sandbox)
		reason, message := agentHold(agent)
		if reason != step.reason {
			t.Errorf("%s: agentHold = %q (%s), want %q", step.name, reason, message, step.reason)
		}
		cond := meta.FindStatusCondition(agent.Status.Conditions, kubeadpv1alpha1.ConditionTypeSandboxReady)
		if step.reason != "" && !strings.Contains(cond.Message, "user namespace unsupported") {
			t.Errorf("%s: message %q does not name the cause", step.name, cond.Message)
		}
	}
}
